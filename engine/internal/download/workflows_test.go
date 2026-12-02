package download

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"guiliu/engine/internal/config"
)

func TestBrowserRecoveryUsesOnlyValidatedRanges(t *testing.T) {
	data := makePayload(64 << 10)
	const prefix = 4096
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("ETag", `"file-v1"`)
		w.Header().Set("Accept-Ranges", "bytes")
		// Simulate a validator that changes after both probes, during transfer.
		if r.Header.Get("Range") != "bytes=0-0" && r.URL.Query().Get("token") == "changed" {
			w.Header().Set("ETag", `"file-v2"`)
		}
		http.ServeContent(w, r, "file.zip", time.Time{}, bytes.NewReader(data))
	}))
	t.Cleanup(server.Close)
	manager, dir := newTestManager(t)
	job, err := manager.CreateHTTP(server.URL+"/file.zip?token=old", server.URL+"/release.zip",
		dir, "", 1, "", Plan{Later: true})
	if err != nil {
		t.Fatal(err)
	}
	partial := make([]byte, len(data))
	copy(partial, data[:prefix])
	file := filepath.Join(dir, "file.zip")
	if err := os.WriteFile(file, partial, 0o644); err != nil {
		t.Fatal(err)
	}
	j, _ := manager.job(job.ID)
	j.mu.Lock()
	j.status, j.path, j.finalURL = StatusError, file, job.URL
	j.totalSize, j.supportsRange, j.etag = int64(len(data)), true, `"file-v1"`
	j.segments = []Segment{{Start: 0, End: int64(len(data) - 1), Done: prefix}}
	j.mu.Unlock()

	if _, err := manager.RecoverURL(context.Background(), job.ID, server.URL+"/file.zip?token=changed"); err != nil {
		t.Fatal(err)
	}
	failed := waitStatus(t, manager, job.ID, StatusError, 3*time.Second)
	unchanged, err := os.ReadFile(file)
	if err != nil || failed.Downloaded != prefix || !bytes.Equal(unchanged, partial) || !strings.Contains(failed.Error, "保留原进度") {
		t.Fatalf("invalid transfer modified the partial file: %+v", failed)
	}
	j.mu.RLock()
	done := j.done
	j.mu.RUnlock()
	<-done
	if _, err := manager.RecoverURL(context.Background(), job.ID, server.URL+"/file.zip?token=fresh"); err != nil {
		t.Fatal(err)
	}
	completed := waitStatus(t, manager, job.ID, StatusCompleted, 4*time.Second)
	result, err := os.ReadFile(completed.Path)
	if err != nil || !bytes.Equal(result, data) || completed.SourceURL != server.URL+"/release.zip" {
		t.Fatalf("resume produced the wrong result: %+v, %v", completed, err)
	}
}

func TestDownloadPresetsFileAndVerifyHTTPDownloads(t *testing.T) {
	payload := []byte("download preset fixture")
	digest := fmt.Sprintf("%x", sha256.Sum256(payload))
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/file.zip", "/bad.zip", "/unlisted.zip":
			http.ServeContent(w, r, filepath.Base(r.URL.Path), time.Time{}, bytes.NewReader(payload))
		case "/file.zip.sha256":
			if r.URL.RawQuery != "" {
				t.Error("copied download query onto companion request")
			}
			fmt.Fprintln(w, digest)
		case "/SHA256SUMS":
			fmt.Fprintf(w, "%s *another.zip\n%s *bad.zip\n", digest, strings.Repeat("0", 64))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	manager, dir := newTestManager(t)
	if _, err := manager.settings.Update(func(c *config.Settings) {
		c.CategoriesEnabled = true
		c.DownloadPresets = []config.DownloadPreset{
			{Host: "127.0.0.1", Suffix: "zip", Folder: "presets", SHA256: true},
			{Suffix: "zip", Folder: "later-rule"},
		}
	}); err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		url, explicit, folder, checksum string
		status                          Status
	}{
		{"/file.zip?token=secret", "", "presets", "verified", StatusCompleted},
		{"/bad.zip", "", "presets", "mismatch", StatusError},
		{"/unlisted.zip", filepath.Join(dir, "override"), "override", "missing", StatusCompleted},
	} {
		view, err := manager.Create(server.URL+tt.url, tt.explicit, "", 1, "")
		if err != nil {
			t.Fatal(err)
		}
		finished := waitStatus(t, manager, view.ID, tt.status, 4*time.Second)
		if filepath.Dir(finished.Path) != filepath.Join(dir, tt.folder) || finished.Checksum != tt.checksum {
			t.Fatalf("preset %s: unexpected state %+v", tt.url, finished)
		}
		if _, err := os.Stat(finished.Path); err != nil {
			t.Fatalf("downloaded file missing: %v", err)
		}
	}
}
