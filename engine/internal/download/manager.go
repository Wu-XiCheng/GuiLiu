package download

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	neturl "net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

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
	settings *config.Store
	stateDir string

	subsMu sync.Mutex
	subs   map[chan struct{}]struct{}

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
		jobs:     make(map[string]*Job),
		sched:    newScheduler(settings.Get().MaxConcurrent),
		limiter:  ratelimit.New(),
		settings: settings,
		stateDir: stateDir,
		subs:     make(map[chan struct{}]struct{}),
		stopCh:   make(chan struct{}),
	}
	m.client = m.newClient()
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
	if dir == "" {
		d, derr := m.settings.DownloadDir()
		if derr != nil {
			return JobView{}, derr
		}
		dir = d
	}
	j := newJob(m, rawURL, dir, strings.TrimSpace(fileName), connections)
	j.priority = normalizePriority(priority)

	m.mu.Lock()
	m.jobs[j.ID] = j
	m.order = append([]string{j.ID}, m.order...)
	m.mu.Unlock()

	j.saveState()
	j.start()
	return j.view(), nil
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
		totalSize:     p.TotalSize,
		supportsRange: p.SupportsRange,
		etag:          p.ETag,
		lastModified:  p.LastModified,
		contentType:   p.ContentType,
		connections:   p.Connections,
		priority:      normalizePriority(p.Priority),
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
	// A job that was mid-flight when the process died is resumable, not broken.
	switch j.status {
	case StatusDownloading, StatusQueued:
		j.status = StatusPaused
	case StatusCompleted:
		if j.path != "" {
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
