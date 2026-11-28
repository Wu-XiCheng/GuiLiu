package download

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestRemoteZIPTransfersOnlySelectedFile(t *testing.T) {
	const want = "the selected entry"
	var archive bytes.Buffer
	writer := zip.NewWriter(&archive)
	create := func(name string, method uint16, data []byte) {
		t.Helper()
		file, err := writer.CreateHeader(&zip.FileHeader{Name: name, Method: method})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := file.Write(data); err != nil {
			t.Fatal(err)
		}
	}
	create("unused-large.bin", zip.Store, make([]byte, 5<<20))
	create("docs/notes.txt", zip.Deflate, []byte(want))
	create("../outside.txt", zip.Store, []byte("unsafe"))
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	var transferred atomic.Int64
	var revision atomic.Int32
	revision.Store(1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/whole.zip" && r.Method == "GET" {
			w.Header().Set("Content-Length", fmt.Sprint(archive.Len()))
			w.WriteHeader(http.StatusOK)
			return
		}
		w.Header().Set("ETag", fmt.Sprintf(`"zip-%d"`, revision.Load()))
		w.Header().Set("Accept-Ranges", "bytes")
		if r.Method == "GET" {
			start, end, err := parseRangeHeader(r.Header.Get("Range"), int64(archive.Len()))
			if err != nil {
				t.Error("ZIP requested a whole archive")
			} else {
				transferred.Add(end - start + 1)
			}
		}
		http.ServeContent(w, r, "archive.zip", time.Time{}, bytes.NewReader(archive.Bytes()))
	}))
	t.Cleanup(server.Close)
	manager, root := newTestManager(t)
	address := server.URL + "/archive.zip"
	preview, err := manager.PreviewZIP(t.Context(), address)
	if err != nil || len(preview.Entries) != 2 || preview.Skipped != 1 || preview.Entries[1].Name != "docs/notes.txt" {
		t.Fatalf("preview = %+v, %v", preview, err)
	}
	if _, err := manager.PreviewZIP(t.Context(), server.URL+"/whole.zip"); err == nil {
		t.Fatal("accepted a server that ignores Range")
	}
	revision.Store(2)
	if _, err := manager.CreateZIP(t.Context(), address, root, preview.Stamp, []int{1}); err == nil || len(manager.List()) != 0 {
		t.Fatal("the archive changed after preview, yet a job was added")
	}
	revision.Store(1)
	views, err := manager.CreateZIP(t.Context(), address, root, preview.Stamp, []int{1})
	if err != nil || len(views) != 1 {
		t.Fatalf("create selected ZIP job: %v", err)
	}
	view := waitStatus(t, manager, views[0].ID, StatusCompleted, 5*time.Second)
	content, err := os.ReadFile(view.Path)
	if err != nil || string(content) != want || filepath.Base(view.Path) != "notes.txt" ||
		view.Fingerprint != fmt.Sprintf("%x", sha256.Sum256([]byte(want))) || view.ArchiveEntry != "docs/notes.txt" {
		t.Fatalf("wrong archive output: %+v, %v", view, err)
	}
	if transferred.Load() > 512<<10 {
		t.Fatalf("preview or extraction fetched too much: %d", transferred.Load())
	}
}

func TestCollectionAndFileRecovery(t *testing.T) {
	data := []byte("guiliu collection file")
	digest := fmt.Sprintf("%x", sha256.Sum256(data))
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.ServeContent(w, r, "from-web.bin", time.Time{}, bytes.NewReader(data))
	}))
	t.Cleanup(server.Close)
	manager, base := newTestManager(t)
	item := CollectionItem{URL: server.URL + "/file.bin", FileName: "renamed.bin", Folder: "bundle/updates", SHA256: digest}
	bad := item
	bad.Folder = "../../outside"
	if _, err := manager.CreateCollection(base, []CollectionItem{item, bad}); err == nil || len(manager.List()) != 0 {
		t.Fatal("invalid manifest partially entered the queue")
	}
	jobs, err := manager.CreateCollection(base, []CollectionItem{item})
	if err != nil || len(jobs) != 1 {
		t.Fatalf("valid collection: %v", err)
	}
	first := waitStatus(t, manager, jobs[0].ID, StatusCompleted, 5*time.Second)
	if first.Path != filepath.Join(base, "bundle", "updates", item.FileName) || first.Fingerprint != digest || first.Checksum != "verified" {
		t.Fatalf("destination or digest not preserved: %+v", first)
	}

	search := t.TempDir()
	moved := filepath.Join(search, "moved-and-renamed.bin")
	if err := os.Rename(first.Path, moved); err != nil {
		t.Fatal(err)
	}
	decoy := filepath.Join(search, "same-size.bin")
	if err := os.WriteFile(decoy, bytes.Repeat([]byte("x"), len(data)), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := manager.Open(first.ID); err == nil {
		t.Fatal("open should report the moved file")
	}
	result, err := manager.LocateFile(t.Context(), first.ID, search)
	if err != nil || len(result.Matches) != 1 || filepath.Base(result.Matches[0]) != filepath.Base(moved) {
		t.Fatalf("find moved file: %+v, %v", result, err)
	}
	if _, err := manager.RelinkFile(t.Context(), first.ID, decoy); err == nil {
		t.Fatal("accepted the wrong bytes of the same size")
	}
	updated, err := manager.RelinkFile(t.Context(), first.ID, moved)
	if err != nil || updated.Status != StatusCompleted || updated.Path != moved || !updated.CompletedAt.Equal(*first.CompletedAt) {
		t.Fatalf("file record incorrectly relinked: %+v, %v", updated, err)
	}
}

func TestDownloadDiagnosisUsesObservedErrors(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = io.WriteString(w, "try later")
	}))
	t.Cleanup(server.Close)
	manager, dir := newTestManager(t)
	job, err := manager.Create(server.URL+"/test.bin", dir, "", 1, "")
	if err != nil {
		t.Fatal(err)
	}
	view := waitStatus(t, manager, job.ID, StatusError, 4*time.Second)
	if view.Diagnosis != "server_throttle" || !strings.Contains(view.Error, "429") {
		t.Fatalf("rate limit diagnosis: %+v", view)
	}
}

func TestIndexLegacyFileBeforeMoving(t *testing.T) {
	manager, dir := newTestManager(t)
	job, err := manager.CreatePlanned("https://example.invalid/file.txt", dir, "", 1, "", Plan{Later: true})
	if err != nil {
		t.Fatal(err)
	}
	const data = "old file"
	path := filepath.Join(dir, "legacy.txt")
	if err := os.WriteFile(path, []byte(data), 0o644); err != nil {
		t.Fatal(err)
	}
	j, _ := manager.job(job.ID)
	now := time.Now()
	j.mu.Lock()
	j.status, j.path, j.completedAt, j.totalSize = StatusCompleted, path, &now, int64(len(data))
	j.mu.Unlock()
	view, err := manager.IndexFile(context.Background(), job.ID)
	if err != nil || view.Fingerprint != fmt.Sprintf("%x", sha256.Sum256([]byte(data))) {
		t.Fatalf("legacy index: %+v, %v", view, err)
	}
}
