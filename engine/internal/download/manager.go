package download

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/netip"
	neturl "net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"guiliu/engine/internal/bittorrent"
	"guiliu/engine/internal/config"
	"guiliu/engine/internal/ratelimit"
)

// Manager owns the job table, the scheduler, the bandwidth budget and the
// shared HTTP client.
type Manager struct {
	mu       sync.RWMutex
	jobs     map[string]*Job
	order    []string
	sched    *scheduler
	limiter  *ratelimit.Limiter
	client   *http.Client
	// torrents is the lazily started bittorrent client shared by every magnet or
	// seed task; an install that only uses HTTP never creates it.
	torrents *bittorrent.Client
	settings *config.Store
	stateDir string

	subsMu sync.Mutex
	subs   map[chan struct{}]struct{}

	// queueSeq hands out monotonically increasing queue positions.
	queueSeq atomic.Int64

	// siteLimiters caches one limiter per configured host.
	siteMu       sync.Mutex
	siteLimiters map[string]*ratelimit.Limiter

	// power holds the pending shutdown/sleep after the last task finishes.
	powerMu     sync.Mutex
	powerTimer  *time.Timer
	powerAction string
	powerAt     time.Time

	stopOnce sync.Once
	stopCh   chan struct{}
}

// NewManager builds the manager, loads persisted jobs and starts the progress ticker.
func NewManager(settings *config.Store, dataDir string) (*Manager, error) {
	stateDir := filepath.Join(dataDir, "jobs")
	if err := os.MkdirAll(stateDir, 0o755); err != nil {
		return nil, err
	}
	m := &Manager{
		jobs:         make(map[string]*Job),
		sched:        newScheduler(settings.Get().MaxConcurrent),
		limiter:      ratelimit.New(),
		siteLimiters: make(map[string]*ratelimit.Limiter),
		settings:     settings,
		stateDir:     stateDir,
		subs:         make(map[chan struct{}]struct{}),
		stopCh:       make(chan struct{}),
	}
	m.client = m.newClient()
	m.torrents = bittorrent.New(func() string {
		dir, err := m.settings.DownloadDir()
		if err != nil {
			return ""
		}
		return dir
	}, filepath.Join(dataDir, "torrents"))
	m.ApplySettings()
	if err := m.load(); err != nil {
		log.Printf("guiliu: loading saved jobs: %v", err)
	}
	go m.loop()
	return m, nil
}

// ApplySettings pushes the parts of settings that affect live transfers (the
// concurrency cap and the bandwidth ceiling) into the runtime.
func (m *Manager) ApplySettings() {
	s := m.settings.Get()
	m.sched.setLimit(s.MaxConcurrent)
	m.limiter.SetBytesPerSec(int64(s.SpeedLimitKBps) * 1024)
	m.rebuildSiteLimiters(s.SiteLimits)
	if s.AfterAllDone == "" {
		m.CancelPower()
	}
}

// rebuildSiteLimiters replaces the per-host buckets. Only hosts with a positive
// ceiling get one; everything else stays under the global bucket alone.
func (m *Manager) rebuildSiteLimiters(limits []config.SiteLimit) {
	next := make(map[string]*ratelimit.Limiter, len(limits))
	for _, l := range limits {
		if l.KBps <= 0 {
			continue
		}
		lim := ratelimit.New()
		lim.SetBytesPerSec(int64(l.KBps) * 1024)
		next[l.Host] = lim
	}
	m.siteMu.Lock()
	m.siteLimiters = next
	m.siteMu.Unlock()
}

// siteLimiter returns the bucket for the URL's host, or nil when the host has
// no ceiling of its own. A configured "example.com" also covers subdomains.
func (m *Manager) siteLimiter(rawURL string) *ratelimit.Limiter {
	u, err := neturl.Parse(rawURL)
	if err != nil {
		return nil
	}
	host := strings.ToLower(u.Hostname())
	if host == "" {
		return nil
	}
	m.siteMu.Lock()
	defer m.siteMu.Unlock()
	if lim, ok := m.siteLimiters[host]; ok {
		return lim
	}
	for pattern, lim := range m.siteLimiters {
		if strings.HasSuffix(host, "."+pattern) {
			return lim
		}
	}
	return nil
}

// nextQueueSeq returns the next position in the queue.
func (m *Manager) nextQueueSeq() int64 {
	return m.queueSeq.Add(1)
}

// samePath reports whether two directory strings name the same place.
func samePath(a, b string) bool {
	return filepath.Clean(a) == filepath.Clean(b)
}

// normalizePriority accepts the three known labels and falls back to normal.
func normalizePriority(p string) string {
	switch strings.ToLower(strings.TrimSpace(p)) {
	case PriorityHigh:
		return PriorityHigh
	case PriorityLow:
		return PriorityLow
	default:
		return PriorityNormal
	}
}

func (m *Manager) newClient() *http.Client {
	proxy := http.ProxyFromEnvironment
	if p := strings.TrimSpace(m.settings.Get().Proxy); p != "" {
		if u, err := neturl.Parse(p); err == nil && u.Host != "" {
			proxy = http.ProxyURL(u)
		}
	}
	tr := &http.Transport{
		Proxy:                 proxy,
		DialContext:           (&net.Dialer{Timeout: 15 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
		MaxIdleConns:          64,
		MaxIdleConnsPerHost:   32,
		MaxConnsPerHost:       32,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   15 * time.Second,
		ResponseHeaderTimeout: 30 * time.Second,
		ExpectContinueTimeout: 1 * time.Second,
		ForceAttemptHTTP2:     true,
		DisableCompression:    true,
	}
	return &http.Client{Transport: tr}
}

// defaultConnections is the per-job connection count from settings.
func (m *Manager) defaultConnections() int {
	n := m.settings.Get().Connections
	if n < 1 {
		n = 1
	}
	if n > 32 {
		n = 32
	}
	return n
}

// Create validates a URL, registers a job and starts it.
// Create builds an HTTP job, files it, and lets the scheduler start it.
func (m *Manager) Create(rawURL, dir, fileName string, connections int, priority string) (JobView, error) {
	rawURL = strings.TrimSpace(rawURL)
	if rawURL == "" {
		return JobView{}, errors.New("URL is required")
	}
	if !strings.Contains(rawURL, "://") {
		rawURL = "https://" + rawURL
	}
	u, err := neturl.Parse(rawURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return JobView{}, errors.New("only http(s) URLs are supported")
	}
	if connections <= 0 {
		connections = m.defaultConnections()
	}
	if connections > 32 {
		connections = 32
	}
	// A caller echoing the default folder still means "use the default rules",
	// so category subfolders keep applying; any other explicit dir wins.
	explicitDir := strings.TrimSpace(dir) != ""
	if !explicitDir {
		d, derr := m.settings.DownloadDir()
		if derr != nil {
			return JobView{}, derr
		}
		dir = d
	} else {
		if d, derr := m.settings.DownloadDir(); derr == nil && samePath(dir, d) {
			explicitDir = false
			dir = d
		}
	}
	j := newJob(m, rawURL, dir, strings.TrimSpace(fileName), connections)
	j.dirAuto = !explicitDir
	j.priority = normalizePriority(priority)
	j.queueSeq.Store(m.nextQueueSeq())

	m.mu.Lock()
	m.jobs[j.ID] = j
	m.order = append([]string{j.ID}, m.order...)
	m.mu.Unlock()

	j.saveState()
	j.start()
	return j.view(), nil
}

// CreateTorrent enqueues a magnet link or an uploaded .torrent file. Torrent
// payload always lands under the configured download folder: one shared client
// owns a single data directory, so a per-task folder is not offered.
func (m *Manager) CreateTorrent(magnet string, seedData []byte, seedName, priority string, peers []string) (JobView, error) {
	magnet = strings.TrimSpace(magnet)
	seedName = strings.TrimSpace(seedName)
	if magnet == "" && len(seedData) == 0 {
		return JobView{}, errors.New("a magnet link or a .torrent file is required")
	}
	if magnet != "" && !strings.HasPrefix(magnet, "magnet:?") {
		return JobView{}, errors.New("magnet links must start with magnet:?")
	}

	seedPath := ""
	source := magnet
	if len(seedData) > 0 {
		path, err := m.torrents.StoreSeed(seedName, seedData)
		if err != nil {
			return JobView{}, err
		}
		seedPath = path
		if source == "" {
			source = "torrent:" + seedName
		}
	}

	dir, err := m.settings.DownloadDir()
	if err != nil {
		return JobView{}, err
	}
	j := newJob(m, source, dir, "", 0)
	j.kind = KindTorrent
	j.magnet = magnet
	j.seedPath = seedPath
	j.peerAddrs = normalizePeers(peers)
	j.dirAuto = false
	j.priority = normalizePriority(priority)
	j.queueSeq.Store(m.nextQueueSeq())

	m.mu.Lock()
	m.jobs[j.ID] = j
	m.order = append([]string{j.ID}, m.order...)
	m.mu.Unlock()

	j.saveState()
	j.start()
	return j.view(), nil
}

// normalizePeers trims and de-duplicates manual peer endpoints, dropping
// anything that is not host:port. Manual peers are a debugging aid for swarms
// whose tracker and DHT are unreachable.
func normalizePeers(peers []string) []string {
	if len(peers) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(peers))
	out := make([]string, 0, len(peers))
	for _, raw := range peers {
		addr := strings.TrimSpace(raw)
		if addr == "" {
			continue
		}
		if _, err := netip.ParseAddrPort(addr); err != nil {
			continue
		}
		if _, dup := seen[addr]; dup {
			continue
		}
		seen[addr] = struct{}{}
		out = append(out, addr)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// List returns jobs newest-first.
func (m *Manager) List() []JobView {
	m.mu.RLock()
	ids := make([]string, len(m.order))
	copy(ids, m.order)
	jobs := make([]*Job, 0, len(ids))
	for _, id := range ids {
		if j, ok := m.jobs[id]; ok {
			jobs = append(jobs, j)
		}
	}
	m.mu.RUnlock()

	out := make([]JobView, 0, len(jobs))
	for _, j := range jobs {
		out = append(out, j.view())
	}
	// The list mirrors the queue itself, so a manual reorder is visible.
	sort.SliceStable(out, func(i, k int) bool { return out[i].QueueSeq < out[k].QueueSeq })
	return out
}

// Get returns one job view.
func (m *Manager) Get(id string) (JobView, bool) {
	m.mu.RLock()
	j, ok := m.jobs[id]
	m.mu.RUnlock()
	if !ok {
		return JobView{}, false
	}
	return j.view(), true
}

func (m *Manager) job(id string) (*Job, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	j, ok := m.jobs[id]
	return j, ok
}

// Pause pauses a running job.
func (m *Manager) Pause(id string) error {
	j, ok := m.job(id)
	if !ok {
		return errors.New("job not found")
	}
	return j.pause()
}

// SetPriority relabels a job. A job still waiting for a slot picks the new
// ordering up on the next dispatch; a running job keeps its slot.
func (m *Manager) SetPriority(id, priority string) (JobView, error) {
	j, ok := m.job(id)
	if !ok {
		return JobView{}, errors.New("job not found")
	}
	j.mu.Lock()
	j.priority = normalizePriority(priority)
	j.updatedAt = time.Now()
	j.mu.Unlock()
	j.saveState()
	m.notify()
	return j.view(), nil
}

// Resume restarts a paused or failed job.
func (m *Manager) Resume(id string) error {
	j, ok := m.job(id)
	if !ok {
		return errors.New("job not found")
	}
	return j.resume()
}

// SetOrder rewrites queue positions from a user-supplied id order. Ids that are
// unknown are ignored; jobs missing from the list keep their relative spots
// after the listed ones.
func (m *Manager) SetOrder(ids []string) error {
	m.mu.RLock()
	existing := make(map[string]*Job, len(m.jobs))
	for id, j := range m.jobs {
		existing[id] = j
	}
	m.mu.RUnlock()

	seen := make(map[string]bool, len(ids))
	seq := int64(0)
	for _, id := range ids {
		j, ok := existing[id]
		if !ok || seen[id] {
			continue
		}
		seen[id] = true
		seq++
		j.queueSeq.Store(seq)
	}
	for id, j := range existing {
		if seen[id] {
			continue
		}
		seq++
		j.queueSeq.Store(seq)
		j.saveState()
	}
	for _, id := range ids {
		if j, ok := existing[id]; ok && seen[id] {
			j.saveState()
		}
	}
	m.queueSeq.Store(seq)
	m.sched.kick()
	m.notify()
	return nil
}

// Cancel stops a job and removes its partial file.
func (m *Manager) Cancel(id string) error {
	j, ok := m.job(id)
	if !ok {
		return errors.New("job not found")
	}
	return j.cancelJob()
}

// Remove drops a job from the list. Finished files are left on disk.
func (m *Manager) Remove(id string) error {
	m.mu.Lock()
	j, ok := m.jobs[id]
	if !ok {
		m.mu.Unlock()
		return errors.New("job not found")
	}
	delete(m.jobs, id)
	next := m.order[:0]
	for _, x := range m.order {
		if x != id {
			next = append(next, x)
		}
	}
	m.order = next
	m.mu.Unlock()

	j.mu.Lock()
	st := j.status
	cancel, done := j.cancel, j.done
	j.mu.Unlock()
	if (st == StatusDownloading || st == StatusQueued) && cancel != nil {
		cancel()
		if done != nil {
			select {
			case <-done:
			case <-time.After(15 * time.Second):
			}
		}
	}
	j.removeState()
	m.notify()
	return nil
}

// Subscribe returns a signal channel and an unsubscribe function for SSE.
func (m *Manager) Subscribe() (chan struct{}, func()) {
	ch := make(chan struct{}, 1)
	m.subsMu.Lock()
	m.subs[ch] = struct{}{}
	m.subsMu.Unlock()
	return ch, func() {
		m.subsMu.Lock()
		delete(m.subs, ch)
		m.subsMu.Unlock()
	}
}

// notify wakes every SSE subscriber without blocking.
func (m *Manager) notify() {
	m.subsMu.Lock()
	for ch := range m.subs {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
	m.subsMu.Unlock()
}

// loop observes speeds every 500 ms and pushes a snapshot while work is active.
func (m *Manager) loop() {
	t := time.NewTicker(500 * time.Millisecond)
	defer t.Stop()
	for {
		select {
		case <-t.C:
			m.tick()
		case <-m.stopCh:
			return
		}
	}
}

func (m *Manager) tick() {
	now := time.Now()
	active := false
	m.mu.RLock()
	jobs := make([]*Job, 0, len(m.jobs))
	for _, j := range m.jobs {
		jobs = append(jobs, j)
	}
	m.mu.RUnlock()

	for _, j := range jobs {
		j.mu.RLock()
		running := j.status == StatusDownloading
		spd := j.speed
		j.mu.RUnlock()
		if !running || spd == nil {
			continue
		}
		spd.observe(j.downloaded(), now)
		active = true
	}
	if active {
		m.notify()
	}
}

// PauseAll flushes every running job; used on application shutdown.
func (m *Manager) PauseAll() {
	m.mu.RLock()
	jobs := make([]*Job, 0, len(m.jobs))
	for _, j := range m.jobs {
		jobs = append(jobs, j)
	}
	m.mu.RUnlock()
	var wg sync.WaitGroup
	for _, j := range jobs {
		j.mu.RLock()
		st := j.status
		j.mu.RUnlock()
		if st != StatusDownloading && st != StatusQueued {
			continue
		}
		wg.Add(1)
		go func(j *Job) {
			defer wg.Done()
			_ = j.pause()
		}(j)
	}
	wg.Wait()
}

// Close stops the ticker and flushes jobs.
func (m *Manager) Close() {
	m.stopOnce.Do(func() { close(m.stopCh) })
	m.PauseAll()
	m.torrents.Close()
}

// load restores jobs from the state directory.
func (m *Manager) load() error {
	entries, err := os.ReadDir(m.stateDir)
	if err != nil {
		return err
	}
	type loaded struct {
		j *Job
		t time.Time
	}
	var all []loaded
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		p, err := loadPersisted(filepath.Join(m.stateDir, e.Name()))
		if err != nil {
			continue
		}
		j := jobFromPersisted(m, p)
		all = append(all, loaded{j: j, t: p.UpdatedAt})
	}
	sort.Slice(all, func(i, k int) bool { return all[i].t.After(all[k].t) })
	// Keep the list bounded; old state files stay on disk for manual recovery.
	if len(all) > 300 {
		all = all[:300]
	}
	m.mu.Lock()
	for _, it := range all {
		m.jobs[it.j.ID] = it.j
		m.order = append(m.order, it.j.ID)
	}
	m.mu.Unlock()
	return nil
}

func jobFromPersisted(m *Manager, p *persistedJob) *Job {
	j := &Job{
		ID:            p.ID,
		URL:           p.URL,
		finalURL:      p.FinalURL,
		fileName:      p.FileName,
		path:          p.Path,
		dir:           p.Dir,
		dirAuto:       p.DirAuto,
		dirSorted:     p.DirSorted,
		totalSize:     p.TotalSize,
		supportsRange: p.SupportsRange,
		etag:          p.ETag,
		lastModified:  p.LastModified,
		contentType:   p.ContentType,
		connections:   p.Connections,
		priority:      normalizePriority(p.Priority),
		kind:          p.Kind,
		infoHash:      p.InfoHash,
		magnet:        p.Magnet,
		seedPath:      p.SeedPath,
		torrentDone:   p.TorrentDone,
		status:        p.Status,
		errMsg:        p.Error,
		segments:      p.Segments,
		createdAt:     p.CreatedAt,
		updatedAt:     p.UpdatedAt,
		completedAt:   p.CompletedAt,
		speed:         &speedometer{},
		mgr:           m,
	}
	if j.connections < 1 {
		j.connections = 1
	}
	if j.kind == "" {
		j.kind = KindHTTP
	}
	j.queueSeq.Store(p.QueueSeq)
	// A job that was mid-flight when the process died is resumable, not broken.
	switch j.status {
	case StatusDownloading, StatusQueued:
		j.status = StatusPaused
	case StatusCompleted:
		// A torrent task's path is the torrent root, which exists as soon as
		// metadata arrived; only plain files can go missing this way.
		if j.kind != KindTorrent && j.path != "" {
			if _, err := os.Stat(j.path); err != nil {
				j.status = StatusError
				j.errMsg = "文件已被移动或删除"
			}
		}
	}
	return j
}

// Probe inspects a URL without creating a job.
func (m *Manager) Probe(ctx context.Context, rawURL string) (*ProbeResult, error) {
	rawURL = strings.TrimSpace(rawURL)
	if rawURL == "" {
		return nil, errors.New("URL is required")
	}
	if !strings.Contains(rawURL, "://") {
		rawURL = "https://" + rawURL
	}
	return Probe(ctx, m.client, rawURL)
}

// Reveal opens the containing folder with the file selected.
func (m *Manager) Reveal(id string) error {
	j, ok := m.job(id)
	if !ok {
		return errors.New("job not found")
	}
	path := j.filePath()
	if path == "" {
		return errors.New("no file yet")
	}
	if _, err := os.Stat(path); err != nil {
		return fmt.Errorf("file not found: %w", err)
	}
	revealFile(path)
	return nil
}

// Open launches the finished file with the system default application.
func (m *Manager) Open(id string) error {
	j, ok := m.job(id)
	if !ok {
		return errors.New("job not found")
	}
	path := j.filePath()
	if path == "" {
		return errors.New("no file yet")
	}
	j.mu.Lock()
	st := j.status
	j.mu.Unlock()
	if st != StatusCompleted {
		return errors.New("file is not finished yet")
	}
	if _, err := os.Stat(path); err != nil {
		return fmt.Errorf("file not found: %w", err)
	}
	return openFile(path)
}
