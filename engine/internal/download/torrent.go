package download

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/anacrolix/torrent"
	"guiliu/engine/internal/config"
)

// Torrent tasks differ from HTTP ones in almost every detail: there is no
// probe, no segment table and no single output file. They share the Job record
// so the list, queue, pause/resume and details view stay uniform, and delegate
// the transfer itself to the shared bittorrent client.

const torrentMetaType = "application/x-bittorrent"
const publicTrackerGrace = 8 * time.Second
const maxBootstrapTrackers = 24

// Fallbacks for explicitly enabled public discovery when the user has not
// configured a tracker list. UDP and HTTP(S) cover different networks.
var publicFallbackTrackers = []string{
	"udp://tracker.opentrackr.org:1337/announce",
	"udp://open.stealth.si:80/announce",
	"udp://tracker.torrent.eu.org:451/announce",
	"http://tracker.dler.com:6969/announce",
	"https://tracker.aburaya.live:443/announce",
}

// openTorrent hands the job to the torrent client and returns its handle. The
// handle survives a pause so resuming does not re-announce or re-verify.
func (j *Job) openTorrent() (*torrent.Torrent, error) {
	j.mu.RLock()
	existing := j.torrent
	seedPath := j.seedPath
	magnet := j.magnet
	peerAddrs := append([]string(nil), j.peerAddrs...)
	j.mu.RUnlock()
	if existing != nil {
		return existing, nil
	}

	var (
		t   *torrent.Torrent
		err error
	)
	if seedPath != "" {
		t, err = j.mgr.torrents.AddSeedFile(seedPath)
	} else if magnet != "" {
		t, err = j.mgr.torrents.AddMagnet(magnet)
	} else {
		return nil, errors.New("torrent task has neither a magnet link nor a seed file")
	}
	if err != nil {
		return nil, err
	}

	meta := t.Metainfo()
	j.mu.Lock()
	j.torrent = t
	j.infoHash = t.InfoHash().HexString()
	j.bt.TrackerCount = countTrackerURLs(meta.UpvertedAnnounceList())
	j.updatedAt = time.Now()
	j.mu.Unlock()
	j.mgr.torrents.AddPeers(t, peerAddrs)
	return t, nil
}

// executeTorrent waits for metadata, then polls the client until the payload is
// complete. Anacrolix owns the retry logic, so there is no attempt loop here.
func (j *Job) executeTorrent() {

	t, err := j.openTorrent()
	if err != nil {
		if j.ctx.Err() != nil {
			return
		}
		j.fail(err)
		return
	}

	j.setStatus(StatusDownloading)
	j.persistTorrentInfo(t, false)

	if !j.waitForMetadata(t) {
		return
	}
	t, err = j.restorePrivateSwarm(t)
	if err != nil {
		j.fail(err)
		return
	}
	j.mu.Lock()
	j.bt.MetadataReady = true
	j.applyTrackersLocked(false)
	j.mu.Unlock()
	j.persistTorrentInfo(t, true)

	if j.ctx.Err() != nil {
		return
	}
	files := t.Files()
	selection, waiting, err := j.prepareTorrentSelection(files)
	if err != nil {
		j.fail(err)
		return
	}
	if waiting {
		j.saveState()
		j.mgr.notify()
		return
	}
	var selected []*torrent.File
	total := t.Length()
	// Uploading a limited amount during an active transfer lets peers exchange
	// pieces with us. Continued seeding is still explicitly enabled by the user.
	t.AllowDataUpload()
	uploadActive := true
	defer func() {
		if uploadActive {
			t.DisallowDataUpload()
		}
	}()
	t.AllowDataDownload()
	if selection == nil {
		t.DownloadAll()
	} else {
		t.CancelPieces(0, t.NumPieces())
		total = 0
		for _, i := range selection {
			file := files[i]
			file.Download()
			selected = append(selected, file)
			total += file.Length()
		}
		j.mu.Lock()
		j.totalSize = total
		if len(selected) == 1 {
			j.path = filepath.Join(j.dir, filepath.FromSlash(selected[0].Path()))
		}
		j.mu.Unlock()
		j.saveState()
	}

	ticker := time.NewTicker(500 * time.Millisecond)
	defer ticker.Stop()
	lastProgress, nextDiscovery := int64(-1), time.Now().Add(30*time.Second)
	for {
		select {
		case <-j.ctx.Done():
			return
		case <-ticker.C:
			done, complete := t.BytesCompleted(), t.Complete().Bool()
			if selected != nil {
				done, complete = torrentSelectionProgress(selected)
			}
			j.publishTorrentProgress(t, done)
			if complete {
				t.DisallowDataUpload()
				uploadActive = false
				j.finishTorrent(total)
				return
			}
			if done != lastProgress {
				lastProgress, nextDiscovery = done, time.Now().Add(30*time.Second)
			} else if time.Now().After(nextDiscovery) {
				nextDiscovery = time.Now().Add(90 * time.Second)
				if !privateTorrent(t) {
					j.mu.Lock()
					j.applyTrackersLocked(true)
					j.mu.Unlock()
					j.mgr.torrents.RefreshDHT(j.ctx, t)
				}
			}
		}
	}
}

func (j *Job) waitForMetadata(t *torrent.Torrent) bool {
	started := time.Now()
	nextDiscovery := started.Add(30 * time.Second)
	ticker := time.NewTicker(500 * time.Millisecond)
	defer ticker.Stop()
	j.mu.Lock()
	j.applyTrackersLocked(false)
	j.mu.Unlock()
	for {
		select {
		case <-t.GotInfo():
			return true
		case <-j.ctx.Done():
			j.mu.Lock()
			if j.bt.BootstrapActive {
				j.replaceTrackerTiersLocked(j.baseTrackers, false)
			}
			j.mu.Unlock()
			return false
		case <-ticker.C:
			j.publishTorrentPeers(t)
			j.mu.Lock()
			j.applyTrackersLocked(time.Since(started) >= publicTrackerGrace)
			j.mu.Unlock()
			if time.Now().After(nextDiscovery) {
				nextDiscovery = time.Now().Add(90 * time.Second)
				if !privateTorrent(t) {
					j.mgr.torrents.RefreshDHT(j.ctx, t)
				}
			}
		}
	}
}

func privateTorrent(t *torrent.Torrent) bool {
	info := t.Info()
	return info != nil && info.Private != nil && *info.Private
}

// A magnet only reveals its private flag after retrieving metadata. If the user
// enabled public discovery on one that turns out private, discard the entire
// bootstrap swarm, including peers learned from supplemental trackers.
func (j *Job) restorePrivateSwarm(t *torrent.Torrent) (*torrent.Torrent, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	if !j.bootstrapUsed || !privateTorrent(t) {
		return t, nil
	}
	meta := t.Metainfo()
	meta.Announce = ""
	meta.AnnounceList = j.baseTrackers
	t.Drop()
	j.torrent = nil
	j.trackersApplied = false
	j.bootstrapUsed = false
	j.currentTrackers = nil
	j.bt = TorrentDiagnostics{TrackerCount: countTrackerURLs(j.baseTrackers)}
	j.peers = 0
	clean, err := j.mgr.torrents.AddMetainfo(&meta)
	j.torrent = clean
	return clean, err
}

func countTrackerURLs(tiers [][]string) int {
	seen := make(map[string]bool)
	for _, tier := range tiers {
		for _, tracker := range tier {
			seen[tracker] = true
		}
	}
	return len(seen)
}

func (j *Job) applyTrackersLocked(allowAutomatic bool) {
	if j.torrent == nil {
		return
	}
	info := j.torrent.Info()
	if info != nil && info.Private != nil && *info.Private {
		return
	}
	settings := j.mgr.settings.Get()
	pending := info == nil
	publicDiscovery := j.publicMagnet || (settings.BTNetwork.BootstrapTrackers && (!pending || allowAutomatic))
	// A per-task tracker was supplied explicitly and can discover metadata
	// immediately. The global list requires public-discovery opt-in until the
	// private flag is known.
	var global []string
	if !pending || publicDiscovery {
		global = settings.TorrentTrackers
		if len(global) == 0 && len(j.trackers) == 0 && publicDiscovery {
			global = publicFallbackTrackers
		}
	}
	if !j.trackersApplied {
		if len(j.trackers) == 0 && len(global) == 0 {
			return
		}
		meta := j.torrent.Metainfo()
		j.baseTrackers = meta.UpvertedAnnounceList()
		j.currentTrackers = j.baseTrackers
		j.trackersApplied = true
	}
	tiers := slices.Clone(j.baseTrackers)
	seen := make(map[string]bool)
	for _, tier := range tiers {
		for _, tracker := range tier {
			seen[tracker] = true
		}
	}
	added := 0
	for _, list := range [][]string{j.trackers, global} {
		for _, tracker := range list {
			if pending && added >= maxBootstrapTrackers {
				break
			}
			if !seen[tracker] {
				seen[tracker] = true
				tiers = append(tiers, []string{tracker})
				added++
			}
		}
	}
	j.replaceTrackerTiersLocked(tiers, pending && added > 0)
}

func (j *Job) replaceTrackerTiersLocked(tiers [][]string, bootstrapping bool) {
	if !slices.EqualFunc(tiers, j.currentTrackers, slices.Equal[[]string]) {
		j.torrent.ModifyTrackers(tiers)
		j.currentTrackers = tiers
	}
	j.bt.TrackerCount = countTrackerURLs(tiers)
	j.bt.BootstrapActive = bootstrapping
	j.bootstrapUsed = j.bootstrapUsed || bootstrapping
}

func (m *Manager) SetTorrentTrackers(id string, values []string, publicMagnet *bool) (JobView, error) {
	trackers, err := config.Trackers(values)
	if err != nil {
		return JobView{}, err
	}
	j, ok := m.job(id)
	if !ok {
		return JobView{}, errors.New("任务不存在")
	}
	j.mu.Lock()
	if j.kind != KindTorrent || j.status == StatusCompleted || j.status == StatusCanceled {
		j.mu.Unlock()
		return JobView{}, errors.New("仅可编辑未结束的 BT 任务")
	}
	j.trackers = trackers
	if publicMagnet != nil && j.magnet != "" {
		j.publicMagnet = *publicMagnet
	}
	j.updatedAt = time.Now()
	if j.status == StatusDownloading && !j.bt.MetadataReady {
		j.applyTrackersLocked(j.bt.BootstrapActive)
	} else if j.torrent != nil && j.torrent.Info() != nil {
		j.applyTrackersLocked(false)
	}
	j.mu.Unlock()
	j.saveState()
	m.notify()
	return j.view(), nil
}

func (j *Job) publishTorrentPeers(t *torrent.Torrent) {
	stats := t.Stats()
	j.mu.Lock()
	j.peers = stats.ActivePeers
	j.bt.KnownPeers = stats.TotalPeers
	j.bt.Seeders = stats.ConnectedSeeders
	j.mu.Unlock()
}

// persistTorrentInfo fills in name, size and directory once the client knows
// them. flushMeta decides whether the state file should be rewritten now.
func (j *Job) persistTorrentInfo(t *torrent.Torrent, flushMeta bool) {
	name := t.Name()
	length := t.Length()
	dir := j.mgr.torrents.DataDir()

	j.mu.Lock()
	if name != "" {
		j.fileName = sanitizeFileName(name)
	}
	if length > 0 {
		j.totalSize = length
	}
	j.dir = dir
	j.path = filepath.Join(dir, j.fileName)
	j.contentType = torrentMetaType
	j.supportsRange = false
	j.updatedAt = time.Now()
	j.mu.Unlock()

	if flushMeta {
		j.flush()
	}
}

// publishTorrentProgress copies the client counters into the job so the SSE
// stream and the details view see live numbers.
func (j *Job) publishTorrentProgress(t *torrent.Torrent, done int64) {
	j.publishTorrentPeers(t)

	j.mu.Lock()
	j.torrentDone = done
	j.updatedAt = time.Now()
	j.mu.Unlock()

	if j.speed != nil {
		j.speed.observe(done, time.Now())
	}
}

// finishTorrent marks the task complete. The payload is already on disk; only
// bookkeeping and the optional reveal remain.
func (j *Job) finishTorrent(total int64) {
	j.mu.Lock()
	j.torrentDone = total
	j.totalSize = total
	now := time.Now()
	j.status = StatusCompleted
	j.completedAt = &now
	j.errMsg = ""
	j.updatedAt = now
	path := j.path
	j.mu.Unlock()

	j.saveState()
	j.mgr.notify()
	if j.mgr.settings.Get().AutoOpenFolder {
		revealFile(path)
	}
	j.mgr.checkAllDone()
}

// torrentFiles lists the payload paths, guarding against a name that escapes
// the download directory.
func (j *Job) torrentFiles(t *torrent.Torrent) []string {
	root := j.mgr.torrents.DataDir()
	var out []string
	for _, f := range t.Files() {
		p := f.Path()
		if strings.Contains(p, "..") {
			continue
		}
		out = append(out, filepath.Join(root, t.Name(), filepath.FromSlash(p)))
	}
	return out
}

// removeTorrentPayload deletes the downloaded files of a cancelled task. It
// refuses to touch anything outside the download directory.
func (j *Job) removeTorrentPayload() {
	j.mu.RLock()
	t := j.torrent
	j.mu.RUnlock()
	if t == nil {
		return
	}
	root := filepath.Clean(j.mgr.torrents.DataDir())
	for _, p := range j.torrentFiles(t) {
		clean := filepath.Clean(p)
		if !strings.HasPrefix(clean, root+string(os.PathSeparator)) {
			continue
		}
		_ = os.Remove(clean)
	}
	// Drop directories that are now empty, deepest first.
	name := t.Name()
	if name == "" || strings.Contains(name, "..") {
		return
	}
	dir := filepath.Join(root, name)
	if !strings.HasPrefix(filepath.Clean(dir), root+string(os.PathSeparator)) {
		return
	}
	_ = os.Remove(dir) // succeeds only when empty
}
