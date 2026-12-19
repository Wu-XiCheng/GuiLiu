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

	"github.com/anacrolix/torrent"
	"guiliu/engine/internal/bittorrent"
	"guiliu/engine/internal/config"
	"guiliu/engine/internal/ratelimit"
)

// Manager owns the job table, the scheduler, the bandwidth budget and the
// shared HTTP client.
type Manager struct {
	mu      sync.RWMutex
	jobs    map[string]*Job
	order   []string
	sched   *scheduler
	limiter *ratelimit.Limiter
	client  *http.Client
	// torrents is the lazily started bittorrent client shared by every magnet or
	// seed task; an install that only uses HTTP never creates it.
	torrents      *bittorrent.Client
	seeds         seedManager
	settings      *config.Store
	stateDir      string
	policyMu      sync.Mutex
	siteLogins    *config.SiteLogins
	siteLoginsErr error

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
		sched:        newScheduler(),
		limiter:      ratelimit.New(),
		siteLimiters: make(map[string]*ratelimit.Limiter),
		settings:     settings,
		stateDir:     stateDir,
		subs:         make(map[chan struct{}]struct{}),
		stopCh:       make(chan struct{}),
		seeds:        seedManager{active: make(map[*torrent.Torrent]*Job)},
	}
	m.siteLogins, m.siteLoginsErr = config.OpenSiteLogins(settings.DataDir())
	m.client = m.newClient()
	m.torrents = bittorrent.NewWithNetworkAndProxy(func() string {
		dir, err := m.settings.DownloadDir()
		if err != nil {
			return ""
		}
		return dir
	}, filepath.Join(dataDir, "torrents"), func() config.BTNetwork { return *m.settings.Get().BTNetwork }, m.settings.HTTPProxy)
	if err := m.load(); err != nil {
		log.Printf("guiliu: loading saved jobs: %v", err)
	}
	m.ApplySettings()
	m.restoreSeeds()
	go m.loop()
	return m, nil
}

func (m *Manager) BTNetwork() bittorrent.NetworkStatus { return m.torrents.NetworkStatus() }

// ApplySettings pushes the parts of settings that affect live transfers (the
// concurrency cap and the bandwidth ceiling) into the runtime.
func (m *Manager) ApplySettings() {
	m.policyMu.Lock()
	defer m.policyMu.Unlock()
	s := m.settings.Get()
	m.limiter.SetBytesPerSec(int64(s.SpeedLimitKBps) * 1024)
	m.rebuildSiteLimiters(s.SiteLimits)
	if s.AfterAllDone == "" {
		m.CancelPower()
	}
	m.sched.setPolicy(s)
	m.notify()
}

func (m *Manager) connectionLimit(connections int, addresses ...string) int {
	sites := m.settings.Get().SiteLimits
	for _, raw := range addresses {
		u, err := neturl.Parse(raw)
		if err != nil || u.Hostname() == "" {
			continue
		}
		for _, site := range sites {
			if site.Connections > 0 && strings.EqualFold(site.Host, u.Hostname()) {
				connections = min(connections, site.Connections)
			}
		}
	}
	return connections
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
	tr := &http.Transport{
		Proxy:                 m.settings.HTTPProxy,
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
	return &http.Client{Transport: loginTransport{base: tr, logins: m.siteLogins, settings: m.settings}}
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
	return m.CreatePlanned(rawURL, dir, fileName, connections, priority, Plan{})
}

func (m *Manager) CreatePlanned(rawURL, dir, fileName string, connections int, priority string, plan Plan) (JobView, error) {
	return m.CreateHTTP(rawURL, "", dir, fileName, connections, priority, plan)
}

func (m *Manager) CreateHTTP(rawURL, sourceURL, dir, fileName string, connections int, priority string, plan Plan) (JobView, error) {
	rawURL = strings.TrimSpace(rawURL)
	if rawURL == "" {
		return JobView{}, errors.New("URL is required")
	}
	if !strings.Contains(rawURL, "://") {
		rawURL = "https://" + rawURL
	}
	if strings.HasPrefix(strings.ToLower(rawURL), "ftp://") || strings.HasPrefix(strings.ToLower(rawURL), "ftps://") {
		return m.createFTP(rawURL, dir, fileName, priority, plan)
	}
	u, err := neturl.Parse(rawURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil {
		return JobView{}, errors.New("only http(s) URLs are supported")
	}
	mirrors, digest, err := validateMirrors(rawURL, plan.Mirrors, plan.SHA256)
	if err != nil {
		return JobView{}, err
	}
	headers, err := ValidateBrowserHeaders(plan.BrowserHeaders)
	if err != nil {
		return JobView{}, err
	}
	sealed, err := sealBrowserHeaders(headers)
	if err != nil {
		return JobView{}, err
	}
	if connections <= 0 {
		connections = m.defaultConnections()
	}
	if connections > 32 {
		connections = 32
	}
	dir, automatic, err := m.transferDirectory(dir)
	if err != nil {
		return JobView{}, err
	}
	j := newJob(m, rawURL, dir, strings.TrimSpace(fileName), connections)
	j.sourceURL = sourceURL
	j.browserHeaders, j.browserSession = headers, sealed
	j.mirrors, j.expectedSHA256 = mirrors, digest
	j.dirAuto = automatic
	j.priority = normalizePriority(priority)
	return m.addPlanned(j, plan), nil
}

func (m *Manager) transferDirectory(dir string) (string, bool, error) {
	// A caller echoing the default folder still means "use the default rules",
	// so category subfolders keep applying; any other explicit dir wins.
	explicitDir := strings.TrimSpace(dir) != ""
	if !explicitDir {
		d, derr := m.settings.DownloadDir()
		if derr != nil {
			return "", false, derr
		}
		dir = d
	} else {
		if d, derr := m.settings.DownloadDir(); derr == nil && samePath(dir, d) {
			explicitDir = false
			dir = d
		}
	}
	return dir, !explicitDir, nil
}

// CreateTorrent enqueues a magnet link or an uploaded .torrent file. Torrent
// payload always lands under the configured download folder: one shared client
// owns a single data directory, so a per-task folder is not offered.
func (m *Manager) CreateTorrent(magnet string, seedData []byte, seedName, priority string, peers []string) (JobView, error) {
	return m.CreatePlannedTorrent(magnet, seedData, seedName, priority, peers, Plan{}, TorrentOptions{})
}

func (m *Manager) CreatePlannedTorrent(magnet string, seedData []byte, seedName, priority string, peers []string, plan Plan, options TorrentOptions) (JobView, error) {
	trackers, err := config.Trackers(options.Trackers)
	if err != nil {
		return JobView{}, err
	}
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
	var selected []int
	if len(seedData) > 0 {
		if options.Files != nil {
			files, err := TorrentSeedFiles(seedData)
			if err != nil {
				return JobView{}, err
			}
			selected, err = validateSelection(options.Files, len(files))
			if err != nil {
				return JobView{}, err
			}
		}
		path, err := m.torrents.StoreSeed(seedName, seedData)
		if err != nil {
			return JobView{}, err
		}
		seedPath = path
		if source == "" {
			source = "torrent:" + seedName
		}
	}
	if seedPath == "" && options.Files != nil {
		return JobView{}, errors.New("磁力链接需先获取文件清单")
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
	j.trackers = trackers
	j.publicMagnet = options.PublicMagnet && seedPath == ""
	j.torrentSelection = selected
	j.selectTorrentFiles = options.SelectFiles
	j.dirAuto = false
	j.priority = normalizePriority(priority)
	return m.addPlanned(j, plan), nil
}

func (m *Manager) addPlanned(j *Job, plan Plan) JobView {
	j.queueID = m.settings.ResolveQueueID(plan.QueueID)
	if plan.Later {
		j.status = StatusPaused
	} else if plan.StartAt != nil {
		start := *plan.StartAt
		j.startAt = &start
	}

	m.mu.Lock()
	j.queueSeq.Store(m.nextQueueSeq())
	m.jobs[j.ID] = j
	m.order = append([]string{j.ID}, m.order...)
	m.mu.Unlock()

	if plan.Later {
		j.saveState()
		m.notify()
	} else {
		j.start()
	}
	return j.view()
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

// ReplaceURL refreshes an expired HTTP URL. Reusing existing bytes requires a
// strong matching validator and range support on the replacement server.
func (m *Manager) ReplaceURL(ctx context.Context, id, raw string) (JobView, error) {
	return m.ReplaceBrowserURL(ctx, id, raw, false, nil)
}

func (m *Manager) RecoverURL(ctx context.Context, id, raw string) (JobView, error) {
	return m.ReplaceBrowserURL(ctx, id, raw, true, nil)
}

func sameHTTPFilePath(old, next string) bool {
	original, oldErr := neturl.Parse(old)
	replacement, newErr := neturl.Parse(next)
	return oldErr == nil && newErr == nil && original.Host != "" && original.Scheme == replacement.Scheme &&
		strings.EqualFold(original.Host, replacement.Host) && original.EscapedPath() == replacement.EscapedPath()
}

func (m *Manager) ReplaceBrowserURL(ctx context.Context, id, raw string, resume bool, headers BrowserHeaders) (JobView, error) {
	raw = strings.TrimSpace(raw)
	u, err := neturl.Parse(raw)
	if err != nil || u.Hostname() == "" || u.User != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return JobView{}, errors.New("请输入有效的 HTTP(S) 下载链接")
	}
	j, ok := m.job(id)
	if !ok {
		return JobView{}, errors.New("任务不存在")
	}
	j.mu.RLock()
	oldURL, oldUpdated, allowed := j.URL, j.updatedAt, j.canReplaceURLLocked()
	if headers == nil && raw == oldURL {
		headers = j.browserHeaders
	}
	j.mu.RUnlock()
	if !allowed {
		return JobView{}, errors.New("请先暂停此 HTTP 下载")
	}
	headers, err = ValidateBrowserHeaders(headers)
	if err != nil {
		return JobView{}, err
	}
	sealed, err := sealBrowserHeaders(headers)
	if err != nil {
		return JobView{}, err
	}
	probe, err := Probe(withBrowserHeaders(ctx, raw, headers), m.client, raw)
	if err != nil {
		return JobView{}, fmt.Errorf("新链接不可用: %w", err)
	}
	j.mu.Lock()
	if j.URL != oldURL || j.updatedAt != oldUpdated || !j.canReplaceURLLocked() {
		j.mu.Unlock()
		return JobView{}, errors.New("任务状态已变更，请重试")
	}
	downloaded := j.downloadedLocked()
	if resume && (j.status != StatusError || downloaded == 0 || downloaded >= j.totalSize || j.checksum == "mismatch") {
		j.mu.Unlock()
		return JobView{}, errors.New("只能接续保留了部分进度的失败任务")
	}
	if downloaded > 0 {
		if !sameHTTPFilePath(j.finalURL, probe.FinalURL) || !j.supportsRange || !probe.Ranges ||
			j.totalSize != probe.Size || !strongETag(j.etag) || j.etag != probe.ETag {
			j.mu.Unlock()
			return JobView{}, errors.New("新地址无法验证为同一文件，已保留原任务和进度")
		}
		j.strictResume = true
		j.lastModified = probe.LastModified
	}
	j.URL = raw
	j.browserHeaders, j.browserSession = headers, sealed
	j.finalURL = probe.FinalURL
	j.status = StatusPaused
	j.errMsg = ""
	j.updatedAt = time.Now()
	j.mu.Unlock()
	j.saveState()
	m.notify()
	if resume {
		if err := j.resume(); err != nil {
			return JobView{}, err
		}
	}
	return j.view(), nil
}

func strongETag(tag string) bool {
	return len(tag) >= 2 && tag[0] == '"' && tag[len(tag)-1] == '"'
}

// SetOrder rewrites queue positions from a user-supplied id order. Ids that are
// unknown are ignored; jobs missing from the list keep their relative spots
// after the listed ones.
func (m *Manager) SetOrder(ids []string) error {
	m.mu.Lock()
	ordered := make([]*Job, 0, len(m.jobs))
	seen := make(map[string]bool, len(m.jobs))
	for _, id := range ids {
		if job, ok := m.jobs[id]; ok && !seen[id] {
			ordered = append(ordered, job)
			seen[id] = true
		}
	}
	firstUnlisted := len(ordered)
	for _, id := range m.order {
		if !seen[id] {
			ordered = append(ordered, m.jobs[id])
		}
	}
	unlisted := ordered[firstUnlisted:]
	sort.SliceStable(unlisted, func(i, k int) bool { return unlisted[i].queueSeq.Load() < unlisted[k].queueSeq.Load() })
	m.sched.mu.Lock()
	for _, job := range ordered {
		job.queueSeq.Store(m.nextQueueSeq())
	}
	m.sched.mu.Unlock()
	for _, job := range ordered {
		job.saveState()
	}
	m.mu.Unlock()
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
	j.seed.Enabled = false
	j.stopSeedingLocked()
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
	m.sched.dispatch()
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

// PauseAll flushes running downloads and pauses every waiting job.
func (m *Manager) PauseAll() {
	m.pauseJobs(false)
}

func (m *Manager) pauseJobs(preserveSchedule bool) {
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
		waiting := j.waiting
		j.mu.RUnlock()
		if (st != StatusDownloading && st != StatusQueued) || (preserveSchedule && waiting) {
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
	m.sched.close()
	m.pauseJobs(true)
	m.stopSeeds()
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
		m.queueSeq.Store(max(m.queueSeq.Load(), it.j.queueSeq.Load()))
	}
	m.mu.Unlock()
	for _, it := range all {
		if it.j.status == StatusQueued {
			it.j.start()
		}
	}
	return nil
}

func jobFromPersisted(m *Manager, p *persistedJob) *Job {
	j := &Job{
		ID:                 p.ID,
		URL:                p.URL,
		finalURL:           p.FinalURL,
		mirrors:            p.Mirrors,
		sourceURL:          p.SourceURL,
		browserHeaders:     openBrowserHeaders(p.BrowserSession),
		browserSession:     p.BrowserSession,
		strictResume:       p.StrictResume,
		checksum:           p.Checksum,
		verifySHA256:       p.VerifySHA256,
		checksumName:       p.ChecksumName,
		fingerprint:        p.Fingerprint,
		expectedSHA256:     p.ExpectedSHA256,
		issue:              p.Issue,
		zipSelection:       p.ZIPSelection,
		site:               p.Site,
		siteProgress:       p.SiteProgress,
		fileName:           p.FileName,
		path:               p.Path,
		dir:                p.Dir,
		dirAuto:            p.DirAuto,
		dirSorted:          p.DirSorted,
		totalSize:          p.TotalSize,
		supportsRange:      p.SupportsRange,
		etag:               p.ETag,
		lastModified:       p.LastModified,
		contentType:        p.ContentType,
		connections:        p.Connections,
		priority:           normalizePriority(p.Priority),
		queueID:            p.QueueID,
		kind:               p.Kind,
		infoHash:           p.InfoHash,
		magnet:             p.Magnet,
		seedPath:           p.SeedPath,
		trackers:           p.Trackers,
		publicMagnet:       p.PublicMagnet,
		torrentSelection:   p.TorrentSelection,
		torrentFileList:    p.TorrentFileList,
		selectTorrentFiles: p.SelectTorrentFiles,
		bt:                 TorrentDiagnostics{MetadataReady: p.Kind == KindTorrent && p.TotalSize > 0, AwaitingFiles: p.AwaitingTorrentFiles, FileCount: len(p.TorrentFileList)},
		torrentDone:        p.TorrentDone,
		seed:               p.Seed,
		status:             p.Status,
		errMsg:             p.Error,
		segments:           p.Segments,
		createdAt:          p.CreatedAt,
		updatedAt:          p.UpdatedAt,
		completedAt:        p.CompletedAt,
		startAt:            p.StartAt,
		waiting:            p.Waiting,
		speed:              &speedometer{},
		mgr:                m,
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
	case StatusDownloading:
		j.status = StatusPaused
		j.startAt = nil
		j.waiting = false
	case StatusQueued:
		if !j.waiting && j.startAt == nil {
			j.status = StatusPaused
		}
	case StatusCompleted:
		// A torrent task's path is the torrent root, which exists as soon as
		// metadata arrived; only plain files can go missing this way.
		if j.kind != KindTorrent && j.path != "" {
			if _, err := os.Stat(j.path); err != nil {
				j.status = StatusError
				if errors.Is(err, os.ErrNotExist) {
					j.errMsg, j.issue = "文件已被移动或删除", "file_missing"
				} else {
					j.errMsg, j.issue = err.Error(), "file_io"
				}
			}
		}
	}
	return j
}

// Probe inspects a URL without creating a job.
func (m *Manager) Probe(ctx context.Context, rawURL string) (*ProbeResult, error) {
	return m.ProbeBrowser(ctx, rawURL, nil)
}

func (m *Manager) ProbeBrowser(ctx context.Context, rawURL string, headers BrowserHeaders) (*ProbeResult, error) {
	rawURL = strings.TrimSpace(rawURL)
	if rawURL == "" {
		return nil, errors.New("URL is required")
	}
	if !strings.Contains(rawURL, "://") {
		rawURL = "https://" + rawURL
	}
	clean, err := ValidateBrowserHeaders(headers)
	if err != nil {
		return nil, err
	}
	return Probe(withBrowserHeaders(ctx, rawURL, clean), m.client, rawURL)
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
		if errors.Is(err, os.ErrNotExist) && j.kind != KindTorrent {
			j.mu.Lock()
			if j.path == path && j.status == StatusCompleted {
				j.status, j.errMsg, j.issue = StatusError, "文件已被移动或删除", "file_missing"
				j.updatedAt = time.Now()
			}
			j.mu.Unlock()
			j.saveState()
			m.notify()
		}
		return fmt.Errorf("file not found: %w", err)
	}
	return openFile(path)
}
