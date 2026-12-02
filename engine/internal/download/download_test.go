package download

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"guiliu/engine/internal/config"
)

func makePayload(n int) []byte {
	b := make([]byte, n)
	for i := range b {
		b[i] = byte((i*31 + 7) % 251)
	}
	return b
}

func digest(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func parseRangeHeader(v string, total int64) (int64, int64, error) {
	if !strings.HasPrefix(v, "bytes=") {
		return 0, 0, fmt.Errorf("bad range %q", v)
	}
	spec := strings.TrimPrefix(v, "bytes=")
	a, b, ok := strings.Cut(spec, "-")
	if !ok {
		return 0, 0, fmt.Errorf("bad range %q", v)
	}
	start, err := strconv.ParseInt(a, 10, 64)
	if err != nil {
		return 0, 0, err
	}
	end := total - 1
	if b != "" {
		end, err = strconv.ParseInt(b, 10, 64)
		if err != nil {
			return 0, 0, err
		}
	}
	if end >= total {
		end = total - 1
	}
	if start > end || start < 0 {
		return 0, 0, fmt.Errorf("unsatisfiable range %q", v)
	}
	return start, end, nil
}

// newRangeServer serves payload at /file.bin. When honorRange is false it
// always answers 200 with the whole body, like a server that lies about
// Accept-Ranges. delay is applied per 16 KiB chunk.
func newRangeServer(t *testing.T, payload []byte, delay time.Duration, honorRange bool) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	var rangeReqs atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/file.bin" {
			http.NotFound(w, r)
			return
		}
		total := int64(len(payload))
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("Content-Disposition", `attachment; filename="test.bin"`)
		w.Header().Set("ETag", `"v1"`)
		w.Header().Set("Accept-Ranges", "bytes")

		start, end := int64(0), total-1
		partial := false
		if honorRange {
			if rh := r.Header.Get("Range"); rh != "" && r.Method == http.MethodGet {
				rangeReqs.Add(1)
				var err error
				start, end, err = parseRangeHeader(rh, total)
				if err != nil {
					w.WriteHeader(http.StatusRequestedRangeNotSatisfiable)
					return
				}
				partial = true
			}
		}
		w.Header().Set("Content-Length", strconv.FormatInt(end-start+1, 10))
		if partial {
			w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, total))
			w.WriteHeader(http.StatusPartialContent)
		} else {
			w.WriteHeader(http.StatusOK)
		}
		if r.Method == http.MethodHead {
			return
		}
		body := payload[start : end+1]
		const chunk = 16 << 10
		for i := 0; i < len(body); i += chunk {
			j := i + chunk
			if j > len(body) {
				j = len(body)
			}
			if _, err := w.Write(body[i:j]); err != nil {
				return
			}
			if delay > 0 {
				time.Sleep(delay)
			}
		}
	}))
	t.Cleanup(srv.Close)
	return srv, &rangeReqs
}

func newTestManager(t *testing.T) (*Manager, string) {
	t.Helper()
	root := t.TempDir()
	st, err := config.Load(filepath.Join(root, "cfg"))
	if err != nil {
		t.Fatalf("config.Load: %v", err)
	}
	dlDir := filepath.Join(root, "downloads")
	if _, err := st.Update(func(s *config.Settings) {
		s.DownloadDir = dlDir
		s.Connections = 4
		s.MaxConcurrent = 2
		s.AutoOpenFolder = false
	}); err != nil {
		t.Fatalf("settings update: %v", err)
	}
	m, err := NewManager(st, filepath.Join(root, "data"))
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	t.Cleanup(m.Close)
	return m, dlDir
}

func waitStatus(t *testing.T, m *Manager, id string, want Status, timeout time.Duration) JobView {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		v, ok := m.Get(id)
		if ok {
			if v.Status == want {
				return v
			}
			if v.Status == StatusError {
				t.Fatalf("job %s failed while waiting for %s: %s", id, want, v.Error)
			}
		}
		time.Sleep(25 * time.Millisecond)
	}
	v, _ := m.Get(id)
	t.Fatalf("timed out waiting for %s; status=%s downloaded=%d/%d err=%s",
		want, v.Status, v.Downloaded, v.TotalSize, v.Error)
	return JobView{}
}

func TestSplitSegments(t *testing.T) {
	cases := []struct {
		size        int64
		conns       int
		wantSegs    int
		wantFirstLo int64
	}{
		{0, 8, 1, 0},
		{100, 8, 1, 0},
		{8 << 20, 8, 8, 0},
		{8<<20 + 1, 8, 8, 0},
	}
	for _, c := range cases {
		segs := splitSegments(c.size, c.conns)
		if len(segs) != c.wantSegs {
			t.Errorf("splitSegments(%d,%d) gave %d segments, want %d", c.size, c.conns, len(segs), c.wantSegs)
		}
		var covered int64
		for _, s := range segs {
			covered += s.Size()
		}
		if c.size > 0 && covered != c.size {
			t.Errorf("splitSegments(%d,%d) covers %d bytes", c.size, c.conns, covered)
		}
		if segs[0].Start != c.wantFirstLo {
			t.Errorf("first segment starts at %d", segs[0].Start)
		}
		if segs[len(segs)-1].End != c.size-1 && c.size > 0 {
			t.Errorf("last segment ends at %d, want %d", segs[len(segs)-1].End, c.size-1)
		}
	}
}

func TestSanitizeFileName(t *testing.T) {
	cases := map[string]string{
		`a/b\c:d*e?f"g<h>i|j.txt`: "a_b_c_d_e_f_g_h_i_j.txt",
		"CON.txt":                 "_CON.txt",
		"  spaced  .bin ":         "spaced  .bin",
		"":                        "download",
	}
	for in, want := range cases {
		if got := sanitizeFileName(in); got != want {
			t.Errorf("sanitizeFileName(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestDownloadCompletes(t *testing.T) {
	payload := makePayload(8 << 20)
	srv, rangeReqs := newRangeServer(t, payload, 0, true)
	m, dlDir := newTestManager(t)

	v, err := m.Create(srv.URL+"/file.bin", dlDir, "", 4, "")
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	got := waitStatus(t, m, v.ID, StatusCompleted, 20*time.Second)
	if got.TotalSize != int64(len(payload)) {
		t.Fatalf("totalSize = %d, want %d", got.TotalSize, len(payload))
	}
	if got.Downloaded != got.TotalSize {
		t.Fatalf("downloaded = %d, total = %d", got.Downloaded, got.TotalSize)
	}
	if filepath.Base(got.Path) != "test.bin" {
		t.Fatalf("file name = %q, want test.bin (from Content-Disposition)", got.Path)
	}
	raw, err := os.ReadFile(got.Path)
	if err != nil {
		t.Fatalf("read result: %v", err)
	}
	if digest(raw) != digest(payload) {
		t.Fatalf("downloaded bytes differ from the source")
	}
	if rangeReqs.Load() < 2 {
		t.Fatalf("expected ranged requests, saw %d", rangeReqs.Load())
	}
}

func TestPauseAndResume(t *testing.T) {
	payload := makePayload(16 << 20)
	srv, _ := newRangeServer(t, payload, 2*time.Millisecond, true)
	m, dlDir := newTestManager(t)

	v, err := m.Create(srv.URL+"/file.bin", dlDir, "", 4, "")
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	// Let some bytes land, then stop the job mid-flight.
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		cur, _ := m.Get(v.ID)
		if cur.Downloaded > 0 && cur.Status == StatusDownloading {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err := m.Pause(v.ID); err != nil {
		t.Fatalf("Pause: %v", err)
	}
	paused, _ := m.Get(v.ID)
	if paused.Status != StatusPaused {
		t.Fatalf("status after pause = %s (%s)", paused.Status, paused.Error)
	}
	if paused.Downloaded <= 0 || paused.Downloaded >= paused.TotalSize {
		t.Fatalf("partial progress = %d/%d, expected a partial download", paused.Downloaded, paused.TotalSize)
	}

	if err := m.Resume(v.ID); err != nil {
		t.Fatalf("Resume: %v", err)
	}
	got := waitStatus(t, m, v.ID, StatusCompleted, 30*time.Second)
	raw, err := os.ReadFile(got.Path)
	if err != nil {
		t.Fatalf("read result: %v", err)
	}
	if digest(raw) != digest(payload) {
		t.Fatalf("resumed download is corrupt")
	}
}

func TestFallsBackWhenServerIgnoresRange(t *testing.T) {
	payload := makePayload(4 << 20)
	srv, _ := newRangeServer(t, payload, 0, false)
	m, dlDir := newTestManager(t)

	v, err := m.Create(srv.URL+"/file.bin", dlDir, "", 4, "")
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	got := waitStatus(t, m, v.ID, StatusCompleted, 20*time.Second)
	if got.SupportsRange || got.Connections != 1 {
		t.Fatalf("job still reports range support after the server ignored ranges")
	}
	raw, err := os.ReadFile(got.Path)
	if err != nil {
		t.Fatalf("read result: %v", err)
	}
	if digest(raw) != digest(payload) {
		t.Fatalf("single-stream fallback produced corrupt bytes")
	}
}

func TestAdaptiveRangeFallbackUsesConfiguredUserAgent(t *testing.T) {
	const customAgent = "GuiLiuTest/1.0"
	payload := makePayload(4 << 20)
	for _, mode := range []string{"probe-rejected", "probe-body-stalled", "transfer-rejected"} {
		t.Run(mode, func(t *testing.T) {
			stalled := make(chan struct{})
			var fullRequests atomic.Int32
			var unexpectedAgent atomic.Bool
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.UserAgent() != customAgent {
					unexpectedAgent.Store(true)
				}
				requested := r.Header.Get("Range")
				switch {
				case requested == "":
					fullRequests.Add(1)
				case mode == "probe-rejected":
					w.WriteHeader(http.StatusRequestedRangeNotSatisfiable)
					return
				case mode == "probe-body-stalled":
					w.Header().Set("Content-Length", strconv.Itoa(len(payload)))
					w.WriteHeader(http.StatusOK)
					w.(http.Flusher).Flush()
					<-r.Context().Done()
					return
				case requested == "bytes=0-0":
				case strings.HasPrefix(requested, "bytes=0-"):
					close(stalled)
					<-r.Context().Done()
					return
				default:
					<-stalled
					w.WriteHeader(http.StatusForbidden)
					return
				}
				http.ServeContent(w, r, "file.bin", time.Time{}, bytes.NewReader(payload))
			}))
			t.Cleanup(server.Close)
			m, dir := newTestManager(t)
			if _, err := m.settings.Update(func(s *config.Settings) { s.UserAgent = customAgent }); err != nil {
				t.Fatal(err)
			}
			job, err := m.Create(server.URL+"/file.bin", dir, "", 4, "")
			if err != nil {
				t.Fatal(err)
			}
			done := waitStatus(t, m, job.ID, StatusCompleted, 5*time.Second)
			if done.SupportsRange || done.Connections != 1 || fullRequests.Load() == 0 || unexpectedAgent.Load() {
				t.Fatalf("unexpected fallback: range=%v, connections=%d, full requests=%d, wrong UA=%v",
					done.SupportsRange, done.Connections, fullRequests.Load(), unexpectedAgent.Load())
			}
			raw, err := os.ReadFile(done.Path)
			if err != nil || !bytes.Equal(raw, payload) {
				t.Fatalf("single-stream result differed from the source: %v", err)
			}
		})
	}
}

func TestStalledRangeResumesFromBytesAlreadyWritten(t *testing.T) {
	payload := makePayload(1 << 20)
	const prefix = 32 << 10
	var resumed atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Header.Get("Range") {
		case fmt.Sprintf("bytes=0-%d", len(payload)-1):
			w.Header().Set("Content-Length", strconv.Itoa(len(payload)))
			w.Header().Set("Content-Range", fmt.Sprintf("bytes 0-%d/%d", len(payload)-1, len(payload)))
			w.WriteHeader(http.StatusPartialContent)
			_, _ = w.Write(payload[:prefix])
			w.(http.Flusher).Flush()
			<-r.Context().Done()
			return
		case fmt.Sprintf("bytes=%d-%d", prefix, len(payload)-1):
			resumed.Store(true)
		}
		http.ServeContent(w, r, "file.bin", time.Time{}, bytes.NewReader(payload))
	}))
	t.Cleanup(server.Close)
	m, dir := newTestManager(t)
	job, err := m.Create(server.URL+"/file.bin", dir, "", 1, "")
	if err != nil {
		t.Fatal(err)
	}
	done := waitStatus(t, m, job.ID, StatusCompleted, httpReadIdleTimeout+5*time.Second)
	raw, err := os.ReadFile(done.Path)
	if err != nil || !resumed.Load() || !bytes.Equal(raw, payload) {
		t.Fatalf("stalled range did not resume correctly: resumed=%v, read error=%v", resumed.Load(), err)
	}
}

func TestRejectsNonHTTPURL(t *testing.T) {
	m, dlDir := newTestManager(t)
	if _, err := m.Create("file:///etc/passwd", dlDir, "", 4, ""); err == nil {
		t.Fatal("expected file:// URL to be rejected")
	}
}
