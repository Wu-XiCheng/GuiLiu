package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"guiliu/engine/internal/config"
)

func TestReleaseSubscriptionFiltersAndQueuesCurrentAsset(t *testing.T) {
	s, local, mgr := newTestServer(t)
	var revision atomic.Int32
	revision.Store(1)
	var conditional atomic.Int32
	github := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/repos/example/tool/releases/latest" {
			t.Error("used an unexpected GitHub endpoint")
			http.NotFound(w, r)
			return
		}
		number := revision.Load()
		etag := fmt.Sprintf(`"release-%d"`, number)
		if r.Header.Get("If-None-Match") != "" {
			conditional.Add(1)
			if r.Header.Get("If-None-Match") == etag {
				w.WriteHeader(http.StatusNotModified)
				return
			}
		}
		w.Header().Set("ETag", etag)
		_ = json.NewEncoder(w).Encode(githubRelease{
			Tag: fmt.Sprintf("v%d", number), Name: "Example Tool", Notes: "Published notes",
			Assets: []releaseAsset{
				{ID: 11, Name: "tool-windows-x86_64.zip", URL: "https://github.com/Example/tool/releases/download/current/tool-windows-x86_64.zip", Digest: "sha256:" + strings.Repeat("a", 64)},
				{ID: 12, Name: "tool-linux-amd64.tar.gz", URL: "https://github.com/example/tool/releases/download/current/tool-linux-amd64.tar.gz"},
				{ID: 13, Name: "unrelated-windows-x64.zip", URL: "https://other.invalid/artifact"},
			},
		})
	}))
	t.Cleanup(github.Close)
	s.releases.baseURL = github.URL
	if _, err := s.settings.Update(func(c *config.Settings) { c.QueuePaused = true }); err != nil {
		t.Fatal(err)
	}
	mgr.ApplySettings()

	list := func(method, route, body string) []subscription {
		t.Helper()
		resp := do(t, authed(t, method, local.URL+route, body))
		var items []subscription
		if resp.StatusCode != http.StatusOK || json.NewDecoder(resp.Body).Decode(&items) != nil || len(items) != 1 {
			t.Fatalf("subscription API %s: %d, %+v", route, resp.StatusCode, items)
		}
		return items
	}
	items := list(http.MethodPut, "/api/releases", `{"repo":"https://github.com/Example/Tool/releases","platform":"windows-x64"}`)
	got := items[0]
	if got.Latest == nil || got.Latest.Tag != "v1" || got.Seen != "v1" || len(got.Latest.Assets) != 1 || got.Latest.Assets[0].ID != 11 {
		t.Fatalf("unexpected initial result: %+v", got)
	}
	makeDue := func() {
		s.releases.mu.Lock()
		s.releases.items[0].Checked = time.Now().Add(-2 * time.Minute)
		s.releases.mu.Unlock()
	}
	makeDue()
	items = list(http.MethodPost, "/api/releases/refresh", "")
	if items[0].Latest.Tag != "v1" || conditional.Load() != 1 {
		t.Fatal("conditional request did not preserve the existing release")
	}
	revision.Store(2)
	makeDue()
	items = list(http.MethodPost, "/api/releases/refresh", "")
	if items[0].Latest.Tag != "v2" || items[0].Seen != "v1" {
		t.Fatal("refresh did not expose the new and previously seen versions")
	}
	base := local.URL + "/api/releases/example/tool"
	if r := do(t, authed(t, http.MethodPost, base+"/download", `{"tag":"v1","assetId":11}`)); r.StatusCode != http.StatusConflict {
		t.Fatalf("accepted stale release asset: %d", r.StatusCode)
	}
	if r := do(t, authed(t, http.MethodPost, base+"/download", `{"tag":"v2","assetId":11}`)); r.StatusCode != http.StatusCreated || len(mgr.List()) != 1 {
		t.Fatalf("did not enqueue matching release asset: %d", r.StatusCode)
	}
	if r := do(t, authed(t, http.MethodPost, base+"/seen", `{"tag":"v2"}`)); r.StatusCode != http.StatusNoContent {
		t.Fatalf("could not acknowledge current release: %d", r.StatusCode)
	}
	loaded := newReleaseMonitor(s.settings.DataDir()).snapshot()
	if len(loaded) != 1 || loaded[0].Seen != "v2" || loaded[0].Latest.Tag != "v2" {
		t.Fatalf("subscription state was not persisted: %+v", loaded)
	}
}
