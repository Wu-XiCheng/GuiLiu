package download

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

func TestBrowserSessionAuthenticatesProbeAndResumedDownload(t *testing.T) {
	payload := makePayload(4 << 20)
	headers := BrowserHeaders{"cookie": "session=browser-test", "referer": "https://example.invalid/downloads", "user-agent": "BrowserFixture/1.0", "range": "bytes=99-99"}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Cookie") != headers["cookie"] || r.Referer() != headers["referer"] || r.UserAgent() != headers["user-agent"] {
			http.Error(w, "browser session required", http.StatusForbidden)
			return
		}
		if r.Header.Get("Range") == headers["range"] {
			t.Error("captured Range must not override the downloader's range")
		}
		http.ServeContent(w, r, "file.bin", time.Time{}, bytes.NewReader(payload))
	}))
	defer srv.Close()
	m, dir := newTestManager(t)
	address := srv.URL + "/file.bin"
	if _, err := m.Probe(context.Background(), address); err == nil {
		t.Fatal("server should reject a probe without the browser's session")
	}
	if p, err := m.ProbeBrowser(context.Background(), address, headers); err != nil || !p.Ranges || p.Size != int64(len(payload)) {
		t.Fatalf("authenticated probe failed: %+v, %v", p, err)
	}
	view, err := m.CreatePlanned(address, dir, "", 4, "", Plan{Later: true, BrowserHeaders: headers})
	if err != nil {
		t.Fatal(err)
	}
	statePath := filepath.Join(m.stateDir, view.ID+".json")
	state, err := os.ReadFile(statePath)
	if err != nil || bytes.Contains(state, []byte(headers["cookie"])) {
		t.Fatalf("browser credentials were exposed in persisted state: %v", err)
	}
	if runtime.GOOS == "windows" {
		m.Close()
		m, err = NewManager(m.settings, filepath.Dir(m.stateDir))
		if err != nil {
			t.Fatal(err)
		}
		defer m.Close()
	}
	if err := m.Resume(view.ID); err != nil {
		t.Fatal(err)
	}
	done := waitStatus(t, m, view.ID, StatusCompleted, 10*time.Second)
	raw, err := os.ReadFile(done.Path)
	if err != nil || !bytes.Equal(raw, payload) {
		t.Fatalf("download differed from the authenticated resource: %v", err)
	}
}

func TestBrowserHeadersDoNotFollowRedirects(t *testing.T) {
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		for _, key := range []string{"Cookie", "Authorization", "X-Api-Key"} {
			if r.Header.Get(key) != "" {
				t.Errorf("browser credential followed redirect: %s", key)
			}
		}
		http.ServeContent(w, r, "file.bin", time.Time{}, bytes.NewReader([]byte("test")))
	}))
	defer target.Close()
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Cookie") != "session=test" || r.Header.Get("Authorization") != "Bearer test" || r.Header.Get("X-Api-Key") != "test" {
			t.Error("captured headers were missing from original request")
		}
		http.Redirect(w, r, target.URL, http.StatusFound)
	}))
	defer origin.Close()
	m, _ := newTestManager(t)
	if _, err := m.ProbeBrowser(context.Background(), origin.URL, BrowserHeaders{"Cookie": "session=test", "Authorization": "Bearer test", "X-Api-Key": "test"}); err != nil {
		t.Fatal(err)
	}
}
