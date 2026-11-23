package download

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/anacrolix/torrent"
)

// Torrent tasks differ from HTTP ones in almost every detail: there is no
// probe, no segment table and no single output file. They share the Job record
// so the list, queue, pause/resume and details view stay uniform, and delegate
// the transfer itself to the shared bittorrent client.

const torrentMetaType = "application/x-bittorrent"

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

	j.mu.Lock()
	j.torrent = t
	j.infoHash = t.InfoHash().HexString()
	j.updatedAt = time.Now()
	j.mu.Unlock()
	j.mgr.torrents.AddPeers(t, peerAddrs)
	return t, nil
}

// executeTorrent waits for metadata, then polls the client until the payload is
// complete. Anacrolix owns the retry logic, so there is no attempt loop here.
func (j *Job) executeTorrent() {
	defer j.closeDone()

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

	// Metadata arrives seconds after the magnet is announced; until then the
	// size and file name are unknown.
	select {
	case <-t.GotInfo():
	case <-j.ctx.Done():
		return
	}
	j.persistTorrentInfo(t, true)

	if j.ctx.Err() != nil {
		return
	}
	t.AllowDataDownload()
	t.DownloadAll()

	ticker := time.NewTicker(500 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-j.ctx.Done():
			return
		case <-ticker.C:
			j.publishTorrentProgress(t)
			if t.BytesMissing() <= 0 {
				j.finishTorrent(t)
				return
			}
		}
	}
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
func (j *Job) publishTorrentProgress(t *torrent.Torrent) {
	done := t.BytesCompleted()
	length := t.Length()

	j.mu.Lock()
	j.torrentDone = done
	if length > 0 {
		j.totalSize = length
	}
	j.peers = len(t.PeerConns())
	j.updatedAt = time.Now()
	j.mu.Unlock()

	if j.speed != nil {
		j.speed.observe(done, time.Now())
	}
}

// finishTorrent marks the task complete. The payload is already on disk; only
// bookkeeping and the optional reveal remain.
func (j *Job) finishTorrent(t *torrent.Torrent) {
	done := t.BytesCompleted()
	length := t.Length()

	j.mu.Lock()
	j.torrentDone = done
	if length > 0 {
		j.totalSize = length
	}
	now := time.Now()
	j.status = StatusCompleted
	j.completedAt = &now
	j.errMsg = ""
	j.updatedAt = now
	path := j.path
	j.mu.Unlock()

	j.removeState()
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
