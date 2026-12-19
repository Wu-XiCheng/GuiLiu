package download

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"github.com/anacrolix/torrent"
)

var bufPool = sync.Pool{New: func() any { b := make([]byte, 64<<10); return &b }}

const httpReadIdleTimeout = 15 * time.Second

// Job is one download. The zero value is not usable: create it via Manager.
type Job struct {
	ID  string
	URL string

	mu             sync.RWMutex
	finalURL       string
	mirrors        []string
	mirrorSources  []mirrorSource
	sourceURL      string
	browserHeaders BrowserHeaders
	browserSession []byte
	fileName       string
	path           string
	dir            string
	// dirAuto means the destination directory came from settings, so the
	// category rule may pick a subfolder for it. dirSorted makes that happen
	// once: a re-prepare after a changed remote file must not nest folders.
	dirAuto         bool
	dirSorted       bool
	totalSize       int64
	supportsRange   bool
	etag            string
	lastModified    string
	contentType     string
	strictResume    bool
	verifySHA256    bool
	checksumName    string
	checksum        string
	fingerprint     string
	expectedSHA256  string
	fingerprinting  bool
	zipSelection    *zipSelection
	site            *SiteOptions
	siteProgress    SiteProgress
	issue           string
	issueAt         time.Time
	transferStarted time.Time
	diskSince       atomic.Int64
	diskWriters     atomic.Int32
	connections     int
	priority        string
	queueID         string
	// kind is KindHTTP for direct links and KindTorrent for magnet/seed tasks.
	// Torrent jobs carry their own progress counter and peer table because they
	// never build a segment list.
	kind               string
	magnet             string
	seedPath           string
	infoHash           string
	torrent            *torrent.Torrent
	seed               SeedView
	seedContext        context.Context
	seedCancel         context.CancelFunc
	torrentDone        int64
	peers              int
	trackers           []string
	baseTrackers       [][]string
	trackersApplied    bool
	currentTrackers    [][]string
	publicMagnet       bool
	torrentSelection   []int
	torrentFileList    []TorrentFile
	selectTorrentFiles bool
	bootstrapUsed      bool
	bt                 TorrentDiagnostics
	// peerAddrs are manual endpoints (host:port) to dial; empty for a normal
	// magnet where trackers and DHT do the discovery.
	peerAddrs []string
	// queueSeq is the user-visible queue position; lower runs first. It is
	// atomic because the scheduler reads it without taking the job lock.
	queueSeq    atomic.Int64
	status      Status
	errMsg      string
	segments    []Segment
	createdAt   time.Time
	updatedAt   time.Time
	completedAt *time.Time
	startAt     *time.Time
	waiting     bool

	segDone []*atomic.Int64
	saveMu  sync.Mutex

	ctx    context.Context
	cancel context.CancelFunc
	done   chan struct{}
	// doneOnce makes closing done idempotent: a job may be abandoned while it
	// waits for a slot, and the run loop must not close it a second time.
	doneOnce sync.Once
	speed    *speedometer

	mgr *Manager
}

func newJob(mgr *Manager, rawURL, dir, fileName string, connections int) *Job {
	now := time.Now()
	return &Job{
		ID:          newID(),
		URL:         rawURL,
		dir:         dir,
		dirAuto:     dir == "",
		fileName:    fileName,
		connections: connections,
		priority:    PriorityNormal,
		status:      StatusQueued,
		kind:        KindHTTP,
		createdAt:   now,
		updatedAt:   now,
		speed:       &speedometer{},
		mgr:         mgr,
	}
}

func newID() string {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return fmt.Sprintf("%d", time.Now().UnixNano())
	}
	return hex.EncodeToString(b[:])
}

// view produces a detached snapshot for the API.
func (j *Job) view() JobView {
	j.mu.RLock()
	defer j.mu.RUnlock()

	segs := make([]Segment, len(j.segments))
	copy(segs, j.segments)
	for i := range segs {
		if i < len(j.segDone) {
			segs[i].Done = j.segDone[i].Load()
		}
	}
	dl := j.downloadedLocked()
	if j.status == StatusCompleted {
		dl = j.totalSize
	}
	speed := int64(0)
	if j.status == StatusDownloading && j.speed != nil {
		speed = j.speed.current()
	}
	categoryName := j.fileName
	if categoryName == "" && (j.kind == KindHTTP || j.kind == KindFTP) {
		categoryName = fileNameFromURL(j.URL)
	}
	if j.kind == KindMedia && categoryName == "" {
		categoryName = "video.mp4"
	}
	var bt *TorrentDiagnostics
	var seed *SeedView
	if j.kind == KindTorrent {
		status := j.bt
		bt = &status
		value := j.seed
		seed = &value
	}
	var site *SiteProgress
	if j.kind == KindSite {
		progress := j.siteProgress
		site = &progress
	}
	archiveEntry := ""
	if j.zipSelection != nil {
		archiveEntry = j.zipSelection.Name
	}
	return JobView{
		ID:             j.ID,
		URL:            j.URL,
		FinalURL:       j.finalURL,
		Mirrors:        append([]string(nil), j.mirrors...),
		ExpectedSHA256: j.expectedSHA256,
		SourceURL:      j.sourceURL,
		Checksum:       j.checksum,
		Fingerprint:    j.fingerprint,
		Diagnosis:      j.diagnosisLocked(speed),
		Site:           site,
		ArchiveEntry:   archiveEntry,
		FileName:       j.fileName,
		Path:           j.path,
		Dir:            j.dir,
		TotalSize:      j.totalSize,
		Downloaded:     dl,
		Speed:          speed,
		Connections:    j.connections,
		Priority:       j.priority,
		QueueID:        j.mgr.settings.ResolveQueueID(j.queueID),
		QueueSeq:       j.queueSeq.Load(),
		Kind:           j.kind,
		Category:       kindForFile(categoryName),
		InfoHash:       j.infoHash,
		Magnet:         j.magnet,
		Trackers:       append([]string(nil), j.trackers...),
		PublicMagnet:   j.publicMagnet,
		Seed:           seed,
		BT:             bt,
		Peers:          j.peers,
		SupportsRange:  j.supportsRange,
		Status:         j.status,
		Error:          j.errMsg,
		ContentType:    j.contentType,
		Segments:       segs,
		CreatedAt:      j.createdAt,
		UpdatedAt:      j.updatedAt,
		CompletedAt:    j.completedAt,
		StartAt:        j.startAt,
	}
}

func (j *Job) downloaded() int64 {
	j.mu.RLock()
	defer j.mu.RUnlock()
	return j.downloadedLocked()
}

func (j *Job) downloadedLocked() int64 {
	if j.kind == KindTorrent || j.kind == KindMedia || j.kind == KindSite {
		return j.torrentDone
	}
	if len(j.segDone) == 0 {
		return segmentsTotal(j.segments)
	}
	var sum int64
	for _, d := range j.segDone {
		sum += d.Load()
	}
	return sum
}

func (j *Job) setStatus(s Status) {
	j.mu.Lock()
	j.status = s
	if s == StatusDownloading {
		j.transferStarted = time.Now()
	}
	j.updatedAt = time.Now()
	j.mu.Unlock()
	j.mgr.notify()
}

// start queues the job for the scheduler. Callers must ensure the job is
// resumable; the actual run begins when a slot opens.
func (j *Job) start() {
	j.mu.Lock()
	// done is non-nil while a run instance exists; only a paused or failed job
	// may be relaunched. A freshly created job starts with done == nil.
	if j.done != nil && j.status != StatusPaused && j.status != StatusError {
		j.mu.Unlock()
		return
	}
	ctx, cancel := context.WithCancel(withBrowserHeaders(context.Background(), j.URL, j.browserHeaders))
	j.ctx, j.cancel = ctx, cancel
	j.done = make(chan struct{})
	j.doneOnce = sync.Once{}
	j.status = StatusQueued
	j.waiting = true
	j.errMsg = ""
	j.issue = ""
	j.fingerprint = ""
	j.updatedAt = time.Now()
	j.mu.Unlock()
	j.saveState()
	j.mgr.notify()
	j.mgr.sched.enqueue(j)
}

// stopped reports whether the job was paused or cancelled before it got a slot.
func (j *Job) stopped() bool {
	j.mu.RLock()
	defer j.mu.RUnlock()
	return j.ctx == nil || j.ctx.Err() != nil
}

func (j *Job) dispatchInfo(now time.Time) (rank int, ready bool, queueID string) {
	j.mu.RLock()
	defer j.mu.RUnlock()
	return priorityRank(j.priority), j.startAt == nil || !j.startAt.After(now), j.queueID
}

// closeDone finishes the "run instance" exactly once, whether the job ran or
// was dropped from the queue before it got a slot.
func (j *Job) closeDone() {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.done == nil {
		return
	}
	j.doneOnce.Do(func() { close(j.done) })
}

// execute is the run body once the scheduler grants a concurrency slot.
func (j *Job) execute() {
	defer j.flush()
	j.mu.Lock()
	j.startAt = nil
	j.waiting = false
	j.mu.Unlock()
	j.saveState()

	if j.kind == KindTorrent {
		j.executeTorrent()
		return
	}
	if j.kind == KindMedia {
		j.executeMedia()
		return
	}
	if j.kind == KindSite {
		j.executeSite()
		return
	}
	if j.kind == KindFTP {
		j.executeFTP()
		return
	}
	if j.kind == KindZIP {
		j.executeZIP()
		return
	}

	if err := j.prepare(); err != nil {
		if j.ctx.Err() != nil {
			return
		}
		j.fail(err)
		return
	}

	j.setStatus(StatusDownloading)

	path := j.filePath()
	flags := os.O_WRONLY
	if !j.strictResume {
		flags |= os.O_CREATE
	}
	file, err := os.OpenFile(path, flags, 0o644)
	if err != nil {
		j.fail(fmt.Errorf("open %s: %w", path, err))
		return
	}
	defer file.Close()

	if total := j.total(); j.strictResume {
		info, err := file.Stat()
		if err != nil || !info.Mode().IsRegular() || info.Size() != total {
			j.fail(errors.New("部分下载文件不存在或大小已变更"))
			return
		}
	} else {
		if total < 0 || !j.rangeEnabled() {
			total = 0
		}
		endWrite := j.beginDiskWrite()
		err := file.Truncate(total)
		endWrite()
		if err != nil {
			j.fail(fmt.Errorf("allocate %s: %w", path, err))
			return
		}
	}

	for attempt := 0; attempt < 2; attempt++ {
		err := j.runSegments(file)
		if err == nil {
			endWrite := j.beginDiskWrite()
			err := file.Sync()
			endWrite()
			if err != nil {
				j.fail(err)
				return
			}
			_ = file.Close()
			j.finish()
			return
		}
		if j.ctx.Err() != nil {
			return
		}
		if errors.Is(err, rangeIgnoredError) && j.rangeEnabled() {
			j.mu.Lock()
			j.useSingleStreamLocked()
			j.mu.Unlock()
			j.speed.reset()
			j.flush()
			endWrite := j.beginDiskWrite()
			err := file.Truncate(0)
			endWrite()
			if err != nil {
				j.fail(err)
				return
			}
			continue
		}
		j.fail(err)
		return
	}
	j.fail(errors.New("download failed: server kept ignoring range requests"))
}

// runSegments lets each connection take another segment as soon as it is free.
func (j *Job) runSegments(file *os.File) error {
	segs := j.segmentCopies()
	if len(segs) == 0 {
		return errors.New("no segments")
	}
	done := make([]*atomic.Int64, len(segs))
	for i := range segs {
		done[i] = &atomic.Int64{}
		done[i].Store(segs[i].Done)
	}
	j.mu.Lock()
	j.segDone = done
	workers := min(j.connections, len(segs))
	j.mu.Unlock()

	ctx, cancel := context.WithCancelCause(j.ctx)
	defer cancel(nil)

	pending := make(chan int, len(segs))
	for i := range segs {
		if segs[i].End < 0 || segs[i].Done < segs[i].Size() {
			pending <- i
		}
	}
	close(pending)
	var wg sync.WaitGroup
	for range workers {
		wg.Go(func() {
			for i := range pending {
				if err := j.downloadSegment(ctx, i, file); err != nil {
					cancel(err)
					return
				}
			}
		})
	}

	stopFlush := make(chan struct{})
	flushDone := make(chan struct{})
	go func() {
		defer close(flushDone)
		j.flushLoop(stopFlush)
	}()
	wg.Wait()
	close(stopFlush)
	<-flushDone
	return context.Cause(ctx)
}

func (j *Job) flushLoop(stop <-chan struct{}) {
	t := time.NewTicker(800 * time.Millisecond)
	defer t.Stop()
	for {
		select {
		case <-t.C:
			j.flush()
		case <-stop:
			return
		}
	}
}

func (j *Job) flush() {
	j.mu.Lock()
	for i := range j.segments {
		if i < len(j.segDone) {
			j.segments[i].Done = j.segDone[i].Load()
		}
	}
	j.updatedAt = time.Now()
	j.mu.Unlock()
	j.saveState()
}

// prepare probes the URL and either sets up a fresh file or validates that an
// interrupted download can still be resumed.
func (j *Job) prepare() error {
	j.setStatus(StatusQueued)

	p, mirrorSources, err := j.probeSources(j.ctx)
	if err != nil {
		return err
	}

	j.mu.Lock()
	defer j.mu.Unlock()

	if j.strictResume && (!sameHTTPFilePath(j.finalURL, p.FinalURL) || !p.Ranges ||
		j.totalSize != p.Size || j.etag != p.ETag) {
		return replacementChangedError
	}
	j.mirrorSources = mirrorSources
	changed := false
	if j.totalSize > 0 {
		if p.Size >= 0 && p.Size != j.totalSize {
			changed = true
		}
		if len(j.mirrors) == 0 && p.ETag != "" && j.etag != "" && p.ETag != j.etag {
			changed = true
		}
		if len(j.mirrors) == 0 && !j.strictResume && p.LastModified != "" && j.lastModified != "" && p.LastModified != j.lastModified {
			changed = true
		}
	}

	if j.path == "" || changed || j.checksum == "mismatch" {
		if changed && j.path != "" && j.checksum != "mismatch" {
			// The remote object changed under us; restart from scratch.
			_ = os.Remove(j.path)
		}
		dir := j.dir
		if dir == "" {
			d, derr := j.mgr.settings.DownloadDir()
			if derr != nil {
				return derr
			}
			dir = d
		}
		name := j.fileName
		if name == "" {
			name = p.FileName
		}
		name = sanitizeFileName(name)
		preset := j.mgr.presetFor(name, j.sourceURL, j.URL, p.FinalURL)
		j.verifySHA256 = j.verifySHA256 || preset.SHA256
		j.checksumName = sanitizeFileName(p.FileName)
		j.checksum = ""
		// File the download into its category folder once, and only when the
		// user did not choose the directory in the new-task dialog.
		if j.dirAuto && !j.dirSorted {
			j.dirSorted = true
			sub := preset.Folder
			if sub == "" {
				sub = j.mgr.categorySubdir(name)
			}
			if sub != "" {
				dir = filepath.Join(dir, sub)
			}
		}
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
		path, err := reservePath(dir, name)
		if err != nil {
			return err
		}
		j.path = path
		j.dir = dir
		j.fileName = filepath.Base(path)
		j.totalSize = p.Size
		j.supportsRange = p.Ranges
		j.strictResume = false
		// Keep the per-job count chosen at creation (the dialog may override the
		// global default); only fall back when the job never carried one.
		if j.connections <= 0 {
			j.connections = j.mgr.defaultConnections()
		}
		addresses := []string{j.URL, p.FinalURL}
		for _, source := range mirrorSources {
			addresses = append(addresses, source.url)
		}
		j.connections = j.mgr.connectionLimit(j.connections, addresses...)
		if p.Ranges {
			j.segments = buildSegments(p.Size, j.connections)
		}
		j.segDone = nil
	}
	if !p.Ranges || !j.supportsRange {
		j.totalSize = p.Size
		j.useSingleStreamLocked()
	}

	if j.finalURL == "" || p.FinalURL != "" {
		j.finalURL = p.FinalURL
	}
	j.etag = p.ETag
	j.lastModified = p.LastModified
	j.contentType = p.ContentType
	if len(j.segments) > 0 {
		j.connections = max(1, min(j.connections, len(j.segments)))
	}
	j.updatedAt = time.Now()
	return nil
}

func buildSegments(size int64, connections int) []Segment {
	// Large files use more segments than connections so a slow connection's
	// remaining work is limited while faster connections keep taking new work.
	if connections > 1 && size/int64(connections) >= 8<<20 {
		connections *= 4
	}
	return splitSegments(size, connections)
}

func (j *Job) useSingleStreamLocked() {
	j.supportsRange = false
	j.connections = 1
	j.segments = []Segment{{Start: 0, End: max(-1, j.totalSize-1)}}
	j.segDone = nil
}

func (j *Job) segmentCopies() []Segment {
	j.mu.RLock()
	defer j.mu.RUnlock()
	out := make([]Segment, len(j.segments))
	copy(out, j.segments)
	return out
}

func (j *Job) filePath() string {
	j.mu.RLock()
	defer j.mu.RUnlock()
	return j.path
}

func (j *Job) total() int64 {
	j.mu.RLock()
	defer j.mu.RUnlock()
	return j.totalSize
}

func (j *Job) rangeEnabled() bool {
	j.mu.RLock()
	defer j.mu.RUnlock()
	return j.supportsRange
}

// downloadSegment retries one segment, resuming from its own atomic counter.
func (j *Job) downloadSegment(ctx context.Context, idx int, file *os.File) error {
	j.mu.RLock()
	if idx >= len(j.segments) || idx >= len(j.segDone) {
		j.mu.RUnlock()
		return nil
	}
	seg := j.segments[idx]
	ranges := j.supportsRange
	rawURL := j.finalURL
	if rawURL == "" || len(j.browserHeaders) > 0 {
		rawURL = j.URL
	}
	sources := []string{rawURL}
	if len(j.mirrorSources) > 0 {
		sources = sources[:0]
		for _, source := range j.mirrorSources {
			if !ranges || source.ranges {
				sources = append(sources, source.url)
			}
		}
	}
	donePtr := j.segDone[idx]
	j.mu.RUnlock()

	maxAttempts := max(5, len(sources)*2)
	var lastErr error
	rejected := make(map[string]bool)
	for attempt := 0; attempt < maxAttempts; attempt++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		address := sources[(idx+attempt)%len(sources)]
		if rejected[address] {
			continue
		}
		err := j.fetchInto(ctx, file, seg, ranges, address, donePtr)
		if err == nil {
			return nil
		}
		if errors.Is(err, rangeIgnoredError) {
			rejected[address] = true
			if len(rejected) == len(sources) {
				return err
			}
			continue
		}
		if errors.Is(err, replacementChangedError) {
			return err
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		lastErr = err
		if diagnosis := diagnoseError(err); diagnosis != "" {
			j.mu.Lock()
			j.issue, j.issueAt = diagnosis, time.Now()
			j.mu.Unlock()
		}
		if attempt+1 < len(sources) {
			continue
		}
		if attempt+1 == maxAttempts {
			break
		}
		delay := time.Duration(300*(1<<min(attempt, 5))) * time.Millisecond
		if delay > 5*time.Second {
			delay = 5 * time.Second
		}
		select {
		case <-time.After(delay):
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	if len(rejected) > 0 {
		return rangeIgnoredError
	}
	return fmt.Errorf("segment %d: %w", idx, lastErr)
}

func (j *Job) fetchInto(ctx context.Context, file *os.File, seg Segment, ranges bool, rawURL string, donePtr *atomic.Int64) error {
	done := donePtr.Load()
	useRange := ranges && seg.End >= 0

	requestCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	req, err := newRequest(requestCtx, http.MethodGet, rawURL)
	if err != nil {
		return err
	}
	if useRange {
		if done >= seg.Size() {
			return nil
		}
		end := seg.Start + seg.Size() - 1
		req.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", seg.Start+done, end))
		if j.strictResume {
			req.Header.Set("If-Range", j.etag)
		}
	}
	resp, err := j.mgr.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if useRange {
		value := resp.Header.Get("Content-Range")
		start, end, ok := parseContentRange(value)
		valid := ok && start == seg.Start+done && end == seg.End && parseContentRangeTotal(value) == j.totalSize &&
			(resp.ContentLength < 0 || resp.ContentLength == end-start+1)
		if j.strictResume && (resp.StatusCode != http.StatusPartialContent || !valid ||
			resp.Header.Get("ETag") != j.etag || !sameHTTPFilePath(j.finalURL, resp.Request.URL.String())) {
			return replacementChangedError
		}
		if resp.StatusCode == http.StatusPartialContent {
			if !valid {
				return rangeIgnoredError
			}
		} else if resp.StatusCode == http.StatusOK || rangeRejected(resp.StatusCode) {
			return rangeIgnoredError
		} else {
			return httpStatusError{"Range", resp.StatusCode}
		}
	} else {
		if resp.StatusCode < 200 || resp.StatusCode >= 300 || resp.StatusCode == http.StatusPartialContent {
			return httpStatusError{"GET", resp.StatusCode}
		}
		if done != 0 {
			// Single stream restarted at byte zero.
			donePtr.Store(0)
			if err := file.Truncate(0); err != nil {
				return err
			}
		}
	}

	var reader io.Reader = resp.Body
	if useRange {
		remain := seg.Size() - donePtr.Load()
		if remain <= 0 {
			return nil
		}
		reader = io.LimitReader(resp.Body, remain)
	}
	w := &offsetWriter{file: file, off: seg.Start + donePtr.Load(), done: donePtr, job: j}

	bufp := bufPool.Get().(*[]byte)
	defer bufPool.Put(bufp)
	buf := *bufp
	// Time only network reads, so configured bandwidth limits and disk I/O
	// never trigger the idle timeout.
	idle := time.AfterFunc(httpReadIdleTimeout, cancel)
	defer idle.Stop()
	for {
		n, rerr := reader.Read(buf)
		if !idle.Stop() {
			return fmt.Errorf("waiting for HTTP response data: %w", os.ErrDeadlineExceeded)
		}
		if n > 0 {
			if _, werr := w.Write(buf[:n]); werr != nil {
				return werr
			}
			// Pace after writing so the limiter sees the bytes that actually
			// moved. Every connection of every job shares one bucket, which is
			// what makes the ceiling global instead of per-connection. A host
			// with its own ceiling waits a second time, so the two limits
			// compose instead of overriding each other.
			if lerr := j.mgr.limiter.Wait(ctx, n); lerr != nil {
				return lerr
			}
			if site := j.mgr.siteLimiter(rawURL); site != nil {
				if lerr := site.Wait(ctx, n); lerr != nil {
					return lerr
				}
			}
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			return rerr
		}
		idle.Reset(httpReadIdleTimeout)
	}
	if seg.End >= 0 && donePtr.Load() < seg.Size() {
		return io.ErrUnexpectedEOF
	}
	return nil
}

// offsetWriter appends sequential bytes at a fixed file offset.
type offsetWriter struct {
	file *os.File
	off  int64
	done *atomic.Int64
	job  *Job
}

func (w *offsetWriter) Write(p []byte) (int, error) {
	endWrite := w.job.beginDiskWrite()
	n, err := w.file.WriteAt(p, w.off)
	endWrite()
	w.off += int64(n)
	w.done.Add(int64(n))
	return n, err
}

func (j *Job) beginDiskWrite() func() {
	if j.diskWriters.Add(1) == 1 {
		j.diskSince.Store(time.Now().UnixNano())
	}
	return func() { j.diskWriters.Add(-1) }
}

func (j *Job) finish() {
	j.flush()
	if j.total() <= 0 || j.downloaded() == j.total() {
		j.mu.Lock()
		j.fingerprinting = j.fingerprint == ""
		verify := j.verifySHA256 || j.expectedSHA256 != ""
		if verify {
			j.checksum = "checking"
		}
		fingerprint := j.fingerprint
		j.mu.Unlock()
		j.mgr.notify()
		var err error
		if fingerprint == "" {
			fingerprint, err = hashFile(j.ctx, j.filePath())
		}
		checksum := ""
		if verify {
			checksum, err = j.verifyFileChecksum(fingerprint, err)
		}
		j.mu.Lock()
		j.checksum = checksum
		j.fingerprinting = false
		if checksum != "mismatch" {
			j.fingerprint = fingerprint
		}
		j.mu.Unlock()
		if j.ctx.Err() != nil {
			return
		}
		if verify && err != nil {
			j.fail(err)
			return
		}
	}

	j.mu.Lock()
	dl := j.downloadedLocked()
	if j.totalSize > 0 && dl != j.totalSize {
		j.status = StatusError
		j.errMsg = fmt.Sprintf("size mismatch: got %d bytes, expected %d", dl, j.totalSize)
	} else {
		if j.totalSize <= 0 {
			j.totalSize = dl
		}
		now := time.Now()
		j.status = StatusCompleted
		j.completedAt = &now
		j.errMsg = ""
		j.issue = ""
		j.browserHeaders, j.browserSession = nil, nil
	}
	j.updatedAt = time.Now()
	path := j.path
	complete := j.status == StatusCompleted
	j.mu.Unlock()

	if complete {
		j.removeState()
		if j.mgr.settings.Get().AutoOpenFolder {
			revealFile(path)
		}
	}
	j.mgr.notify()
	j.mgr.checkAllDone()
}

func (j *Job) fail(err error) {
	j.mu.Lock()
	j.status = StatusError
	j.errMsg = err.Error()
	j.issue = diagnoseError(err)
	j.updatedAt = time.Now()
	j.mu.Unlock()
	j.flush()
	j.mgr.notify()
}

// pause stops network activity and flushes progress to disk.
func (j *Job) pause() error {
	j.mu.Lock()
	st := j.status
	cancel, done := j.cancel, j.done
	j.mu.Unlock()

	if st != StatusDownloading && st != StatusQueued {
		return fmt.Errorf("cannot pause a %s job", st)
	}
	// Stop pulling payload before the context goes away, otherwise the client
	// keeps writing during the shutdown wait.
	j.mu.RLock()
	handle := j.torrent
	j.mu.RUnlock()
	if handle != nil {
		handle.DisallowDataDownload()
		handle.DisallowDataUpload()
	}
	if cancel != nil {
		cancel()
	}
	// A job still waiting for a slot will never run; let the scheduler drop it
	// and release done instead of sitting out the timeout below.
	j.mgr.sched.kick()
	if done != nil {
		select {
		case <-done:
		case <-time.After(30 * time.Second):
		}
	}
	j.mu.Lock()
	if j.status == StatusDownloading || j.status == StatusQueued {
		j.status = StatusPaused
		j.startAt = nil
		j.waiting = false
		j.updatedAt = time.Now()
	}
	j.mu.Unlock()
	j.speed.reset()
	j.flush()
	j.mgr.notify()
	return nil
}

// resume restarts a paused or failed job; prepare() validates whether existing
// segments may be reused.
func (j *Job) resume() error {
	j.mu.Lock()
	st := j.status
	if st == StatusError && j.completedAt != nil {
		j.mu.Unlock()
		return errors.New("这条任务已经完成，请找回文件或重新新建任务")
	}
	if j.bt.AwaitingFiles {
		j.mu.Unlock()
		return errors.New("请先在任务详情中选择要下载的文件")
	}
	if st == StatusQueued && j.startAt != nil {
		j.startAt = nil
		j.updatedAt = time.Now()
		j.mu.Unlock()
		j.saveState()
		j.mgr.notify()
		j.mgr.sched.kick()
		return nil
	}
	j.mu.Unlock()
	if st != StatusPaused && st != StatusError {
		return fmt.Errorf("cannot resume a %s job", st)
	}
	j.start()
	return nil
}

func (j *Job) canReplaceURLLocked() bool {
	if j.kind != KindHTTP || len(j.mirrors) != 0 || j.completedAt != nil || (j.status != StatusPaused && j.status != StatusError) {
		return false
	}
	if j.done == nil {
		return true
	}
	select {
	case <-j.done:
		return true
	default:
		return false
	}
}

// cancelJob stops the job and deletes the partial file.
func (j *Job) cancelJob() error {
	j.mu.Lock()
	st := j.status
	wasComplete := j.completedAt != nil
	cancel, done := j.cancel, j.done
	j.mu.Unlock()
	if st == StatusCompleted || wasComplete {
		return errors.New("job already completed")
	}
	if cancel != nil {
		cancel()
	}
	j.mgr.sched.kick()
	if done != nil {
		select {
		case <-done:
		case <-time.After(15 * time.Second):
		}
	}
	j.mu.Lock()
	if j.status == StatusCompleted || j.completedAt != nil {
		j.mu.Unlock()
		return errors.New("job already completed")
	}
	j.status = StatusCanceled
	j.browserHeaders, j.browserSession = nil, nil
	j.errMsg = ""
	j.updatedAt = time.Now()
	j.segDone = nil
	j.segments = nil
	path := j.path
	isTorrent := j.kind == KindTorrent
	isMedia := j.kind == KindMedia
	var mediaDir string
	if isMedia && j.dir != "" {
		mediaDir = j.mediaWorkDir()
	}
	j.cancel = nil
	j.mu.Unlock()

	if isTorrent {
		j.mu.Lock()
		handle := j.torrent
		j.torrent = nil
		j.mu.Unlock()
		if handle != nil {
			handle.Drop()
		}
		j.removeTorrentPayload()
	} else if path != "" {
		_ = os.Remove(path)
	}
	if mediaDir != "" {
		_ = os.RemoveAll(mediaDir)
	}
	j.removeState()
	j.speed.reset()
	j.mgr.notify()
	return nil
}
