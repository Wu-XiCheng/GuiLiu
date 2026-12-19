package api

import (
	"bufio"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"guiliu/engine/internal/config"
	"guiliu/engine/internal/download"
)

const testToken = "0123456789abcdef0123456789abcdef"

func newTestServer(t *testing.T) (*Server, *httptest.Server, *download.Manager) {
	t.Helper()
	root := t.TempDir()
	st, err := config.Load(filepath.Join(root, "cfg"))
	if err != nil {
		t.Fatalf("config.Load: %v", err)
	}
	if _, err := st.Update(func(s *config.Settings) {
		s.DownloadDir = filepath.Join(root, "dl")
		s.Connections = 2
		s.MaxConcurrent = 1
	}); err != nil {
		t.Fatalf("settings: %v", err)
	}
	mgr, err := download.NewManager(st, filepath.Join(root, "data"))
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	t.Cleanup(mgr.Close)
	s := New(mgr, st, testToken, "0.1.0", func() {})
	ts := httptest.NewServer(s.routes())
	t.Cleanup(ts.Close)
	return s, ts, mgr
}

func do(t *testing.T, req *http.Request) *http.Response {
	t.Helper()
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", req.Method, req.URL, err)
	}
	t.Cleanup(func() { resp.Body.Close() })
	return resp
}

func authed(t *testing.T, method, url, body string) *http.Request {
	t.Helper()
	var (
		r   *http.Request
		err error
	)
	if body == "" {
		r, err = http.NewRequest(method, url, nil)
	} else {
		r, err = http.NewRequest(method, url, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
	}
	if err != nil {
		t.Fatalf("build request: %v", err)
	}
	r.Header.Set("X-Guiliu-Token", testToken)
	return r
}

func TestIngestAcceptsBrowserResourceAndLegacyLink(t *testing.T) {
	s := New(nil, nil, testToken, "0.1.0", nil)
	handler := s.ingestRoutes()
	for _, tc := range []struct {
		body   string
		origin string
		status int
		want   ingestRequest
	}{
		{`{"url":"https://example.com/report?download=1","fileName":"季度报告.pdf"}`, "chrome-extension://example", http.StatusAccepted, ingestRequest{URL: "https://example.com/report?download=1", FileName: "季度报告.pdf"}},
		{`{"url":"https://example.com/demo.zip"}`, "chrome-extension://example", http.StatusAccepted, ingestRequest{URL: "https://example.com/demo.zip"}},
		{`{"url":"https://example.com/demo.zip","requestHeaders":{"https://example.com/demo.zip":{"cookie":"session=test","referer":"https://example.com/","range":"bytes=99-"}}}`, "chrome-extension://example", http.StatusAccepted, ingestRequest{URL: "https://example.com/demo.zip", RequestHeaders: map[string]download.BrowserHeaders{"https://example.com/demo.zip": {"Cookie": "session=test", "Referer": "https://example.com/"}}}},
		{`{"url":"https://example.com/demo.zip","requestHeaders":{"https://elsewhere.example/demo.zip":{"cookie":"session=test"}}}`, "chrome-extension://example", http.StatusBadRequest, ingestRequest{}},
		{`{"urls":["https://example.com/a.zip","https://example.com/b.zip"]}`, "chrome-extension://example", http.StatusAccepted, ingestRequest{URLs: []string{"https://example.com/a.zip", "https://example.com/b.zip"}}},
		{`{"urls":["https://example.com/a.zip","https://example.com/stream"],"mediaUrls":["https://example.com/stream"]}`, "chrome-extension://example", http.StatusAccepted, ingestRequest{URLs: []string{"https://example.com/a.zip", "https://example.com/stream"}, MediaURLs: []string{"https://example.com/stream"}}},
		{`{"url":"https://example.com/a.zip","mediaUrls":["https://example.com/unrelated"]}`, "chrome-extension://example", http.StatusBadRequest, ingestRequest{}},
		{`{"urls":["https://example.com/a.zip","file:///private"]}`, "chrome-extension://example", http.StatusBadRequest, ingestRequest{}},
		{`{"url":"https://example.com/demo.zip"}`, "https://example.com", http.StatusForbidden, ingestRequest{}},
		{`{"url":"https:///demo.zip"}`, "chrome-extension://example", http.StatusBadRequest, ingestRequest{}},
		{`{"url":"https://example.com/demo.zip","fileName":"../demo.zip"}`, "chrome-extension://example", http.StatusBadRequest, ingestRequest{}},
	} {
		req := httptest.NewRequest(http.MethodPost, "/ingest", strings.NewReader(tc.body))
		req.Header.Set("Origin", tc.origin)
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, req)
		if response.Code != tc.status {
			t.Fatalf("ingest %s: status %d, want %d", tc.body, response.Code, tc.status)
		}
		select {
		case got := <-s.ingest:
			if tc.status != http.StatusAccepted || !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("ingest %s: queued %+v, want %+v", tc.body, got, tc.want)
			}
		default:
			if tc.status == http.StatusAccepted {
				t.Fatalf("ingest %s: link was not queued", tc.body)
			}
		}
	}
}

func TestIngestChecksReplayBeforeHandoff(t *testing.T) {
	s, _, _ := newTestServer(t)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Cookie") != "session=test" {
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte("Please sign in"))
			return
		}
		w.Header().Set("Content-Type", "application/zip")
		http.ServeContent(w, r, "file.zip", time.Time{}, strings.NewReader("download"))
	}))
	defer upstream.Close()
	address := upstream.URL + "/file.zip"
	for _, authorized := range []bool{false, true} {
		payload := ingestRequest{URL: address, ExpectedSize: 8, ExpectedType: "application/zip"}
		want := http.StatusBadGateway
		if authorized {
			payload.RequestHeaders = map[string]download.BrowserHeaders{address: {"Cookie": "session=test"}}
			want = http.StatusNoContent
		}
		body, err := json.Marshal(payload)
		if err != nil {
			t.Fatal(err)
		}
		request := httptest.NewRequest(http.MethodPost, "/ingest/check", strings.NewReader(string(body)))
		request.Header.Set("Origin", "chrome-extension://test")
		response := httptest.NewRecorder()
		s.ingestRoutes().ServeHTTP(response, request)
		if response.Code != want {
			t.Fatalf("authorized=%v: status %d, want %d", authorized, response.Code, want)
		}
		if len(s.ingest) != 0 {
			t.Fatal("replay check queued a task")
		}
	}
}

func TestAuthIsRequired(t *testing.T) {
	_, ts, _ := newTestServer(t)
	req, err := http.NewRequest(http.MethodGet, ts.URL+"/api/jobs", nil)
	if err != nil {
		t.Fatalf("build request: %v", err)
	}
	resp := do(t, req)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401", resp.StatusCode)
	}
}

func TestHealthAndSettings(t *testing.T) {
	_, ts, _ := newTestServer(t)
	resp := do(t, authed(t, http.MethodGet, ts.URL+"/api/health", ""))
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("health status = %d", resp.StatusCode)
	}
	var health map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&health); err != nil {
		t.Fatalf("decode health: %v", err)
	}
	if health["version"] != "0.1.0" {
		t.Fatalf("version = %v", health["version"])
	}

	resp = do(t, authed(t, http.MethodPut, ts.URL+"/api/settings", `{"downloadDir":"","connections":16,"maxConcurrent":3,"autoOpenFolder":true,"proxy":"","userAgent":" GuiLiuTest/1.0 "}`))
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("put settings status = %d", resp.StatusCode)
	}
	var st config.Settings
	if err := json.NewDecoder(resp.Body).Decode(&st); err != nil {
		t.Fatalf("decode settings: %v", err)
	}
	if st.Connections != 16 || st.MaxConcurrent != 3 || !st.AutoOpenFolder || st.UserAgent != "GuiLiuTest/1.0" {
		t.Fatalf("settings not applied: %+v", st)
	}
	resp = do(t, authed(t, http.MethodPut, ts.URL+"/api/settings", `{"userAgent":"bad\r\nheader"}`))
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("invalid User-Agent status = %d", resp.StatusCode)
	}
}

func TestJobLifecycleOverHTTP(t *testing.T) {
	payload := make([]byte, 1<<20)
	for i := range payload {
		payload[i] = byte(i % 251)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Accept-Ranges", "bytes")
		w.Header().Set("ETag", `"x"`)
		w.Header().Set("Content-Length", strconv.Itoa(len(payload)))
		if rh := r.Header.Get("Range"); rh != "" && r.Method == http.MethodGet {
			var a, b int
			if _, err := fmtSscanRange(rh, &a, &b); err == nil {
				w.Header().Set("Content-Range", "bytes "+strconv.Itoa(a)+"-"+strconv.Itoa(b)+"/"+strconv.Itoa(len(payload)))
				w.WriteHeader(http.StatusPartialContent)
				w.Write(payload[a : b+1])
				return
			}
		}
		w.Write(payload)
	}))
	defer srv.Close()

	_, ts, mgr := newTestServer(t)
	body := `{"url":"` + srv.URL + `/payload.bin","dir":"","fileName":"","connections":2}`
	resp := do(t, authed(t, http.MethodPost, ts.URL+"/api/jobs", body))
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create status = %d", resp.StatusCode)
	}
	var created download.JobView
	if err := json.NewDecoder(resp.Body).Decode(&created); err != nil {
		t.Fatalf("decode create: %v", err)
	}
	if created.ID == "" {
		t.Fatal("created job has no id")
	}

	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		v, ok := mgr.Get(created.ID)
		if ok && v.Status == download.StatusCompleted {
			break
		}
		if ok && v.Status == download.StatusError {
			t.Fatalf("job failed: %s", v.Error)
		}
		time.Sleep(20 * time.Millisecond)
	}
	got, _ := mgr.Get(created.ID)
	if got.Status != download.StatusCompleted {
		t.Fatalf("final status = %s", got.Status)
	}
	raw, err := os.ReadFile(got.Path)
	if err != nil {
		t.Fatalf("read file: %v", err)
	}
	if len(raw) != len(payload) {
		t.Fatalf("file size = %d, want %d", len(raw), len(payload))
	}

	resp = do(t, authed(t, http.MethodGet, ts.URL+"/api/jobs", ""))
	var list []download.JobView
	if err := json.NewDecoder(resp.Body).Decode(&list); err != nil {
		t.Fatalf("decode list: %v", err)
	}
	if len(list) != 1 || list[0].ID != created.ID {
		t.Fatalf("list = %+v", list)
	}

	resp = do(t, authed(t, http.MethodDelete, ts.URL+"/api/jobs/"+created.ID, ""))
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("delete status = %d", resp.StatusCode)
	}
	if _, ok := mgr.Get(created.ID); ok {
		t.Fatal("job still present after delete")
	}
}

// fmtSscanRange parses "bytes=a-b" without importing fmt in the test body.
func fmtSscanRange(v string, a, b *int) (int, error) {
	v = strings.TrimPrefix(v, "bytes=")
	parts := strings.SplitN(v, "-", 2)
	if len(parts) != 2 {
		return 0, os.ErrInvalid
	}
	x, err := strconv.Atoi(parts[0])
	if err != nil {
		return 0, err
	}
	y, err := strconv.Atoi(parts[1])
	if err != nil {
		return 0, err
	}
	*a, *b = x, y
	return 2, nil
}

func TestEventsStreamsSnapshot(t *testing.T) {
	_, ts, _ := newTestServer(t)
	req, _ := http.NewRequest(http.MethodGet, ts.URL+"/api/events?token="+testToken, nil)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("events: %v", err)
	}
	defer resp.Body.Close()
	if ct := resp.Header.Get("Content-Type"); !strings.Contains(ct, "text/event-stream") {
		t.Fatalf("content-type = %q", ct)
	}
	br := bufio.NewReader(resp.Body)
	line, err := br.ReadString('\n')
	if err != nil {
		t.Fatalf("read event line: %v", err)
	}
	if strings.TrimSpace(line) != "event: jobs" {
		t.Fatalf("first line = %q", line)
	}
	data, err := br.ReadString('\n')
	if err != nil {
		t.Fatalf("read data line: %v", err)
	}
	if !strings.HasPrefix(data, "data: [") {
		t.Fatalf("data line = %q", data)
	}
}

func TestCORSPreflight(t *testing.T) {
	_, ts, _ := newTestServer(t)
	req, _ := http.NewRequest(http.MethodOptions, ts.URL+"/api/jobs", nil)
	req.Header.Set("Origin", "tauri://localhost")
	req.Header.Set("Access-Control-Request-Method", "POST")
	resp := do(t, req)
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("preflight status = %d", resp.StatusCode)
	}
	if got := resp.Header.Get("Access-Control-Allow-Origin"); got != "tauri://localhost" {
		t.Fatalf("allow-origin = %q", got)
	}
	// Unknown origins must not be whitelisted.
	req2, _ := http.NewRequest(http.MethodOptions, ts.URL+"/api/jobs", nil)
	req2.Header.Set("Origin", "https://evil.example")
	resp2 := do(t, req2)
	if got := resp2.Header.Get("Access-Control-Allow-Origin"); got != "" {
		t.Fatalf("evil origin was allowed: %q", got)
	}
}
