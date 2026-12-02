package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"guiliu/engine/internal/download"
)

func TestUpdateChecksOnlyOfficialStableReleaseAndComparesNumbers(t *testing.T) {
	s, local, _ := newTestServer(t)
	s.version = "0.9.0"
	var lookups atomic.Int32
	github := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		lookups.Add(1)
		if r.URL.Path != "/repos/wu-xicheng/guiliu/releases/latest" || r.Header.Get("User-Agent") != "GuiLiu" {
			t.Errorf("unexpected release request: %s", r.URL.Path)
		}
		fmt.Fprintf(w, `{"tag_name":"v0.10.0","assets":[
			{"id":2,"name":"GuiLiu-0.10.0-windows-x64-setup.exe","browser_download_url":"https://other.example/Wu-XiCheng/GuiLiu/releases/download/v0.10.0/GuiLiu.exe","size":8},
			{"id":3,"name":"GuiLiu-0.10.0-windows-arm64-setup.exe","browser_download_url":"https://github.com/Wu-XiCheng/GuiLiu/releases/download/v0.10.0/GuiLiu-arm64.exe","size":8},
			{"id":4,"name":"GuiLiu-0.10.0-windows-x64-setup.exe","browser_download_url":"https://github.com/Wu-XiCheng/GuiLiu/releases/download/v0.10.0/GuiLiu.exe","digest":"sha256:%s","size":8}
		]}`, strings.Repeat("a", 64))
	}))
	defer github.Close()
	s.releases.baseURL = github.URL
	get := func() updateInfo {
		res := do(t, authed(t, http.MethodGet, local.URL+"/api/updates", ""))
		var data updateInfo
		if res.StatusCode != http.StatusOK || json.NewDecoder(res.Body).Decode(&data) != nil {
			t.Fatalf("invalid update response: %s", res.Status)
		}
		return data
	}
	out := get()
	if !out.Available || out.Latest != "v0.10.0" || out.Installer != "GuiLiu-0.10.0-windows-x64-setup.exe" || len(out.InstallerSHA256) != 64 {
		t.Fatalf("expected verified x64 candidate: %+v", out)
	}
	res := do(t, authed(t, http.MethodPost, local.URL+"/api/updates/download", `{"tag":"v0.1.0"}`))
	if res.StatusCode != http.StatusConflict {
		t.Fatalf("stale release should not be downloaded: %s", res.Status)
	}
	paused := do(t, authed(t, http.MethodPost, local.URL+"/api/queue/pause", ""))
	if paused.StatusCode != http.StatusOK {
		t.Fatalf("could not pause dispatch for the test: %s", paused.Status)
	}
	res = do(t, authed(t, http.MethodPost, local.URL+"/api/updates/download", `{"tag":"v0.10.0"}`))
	var job download.JobView
	if res.StatusCode != http.StatusCreated {
		t.Fatalf("could not add the new installer: %s", res.Status)
	}
	if err := json.NewDecoder(res.Body).Decode(&job); err != nil {
		t.Fatal(err)
	}
	if job.URL != "https://github.com/Wu-XiCheng/GuiLiu/releases/download/v0.10.0/GuiLiu.exe" ||
		job.ExpectedSHA256 != out.InstallerSHA256 || job.Status != download.StatusQueued {
		t.Fatalf("update queued incorrect URL, checksum, or status: %+v", job)
	}

	if again := get(); !again.Available || lookups.Load() != 1 {
		t.Fatalf("expected cached response, lookups=%d", lookups.Load())
	}
}
