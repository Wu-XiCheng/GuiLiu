package download

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"guiliu/engine/internal/config"
)

func TestScheduledDownloadSurvivesRestartAndHonorsSiteConnections(t *testing.T) {
	payload := makePayload(4 << 20)
	server, requests := newRangeServer(t, payload, 0, true)
	manager, dir := newTestManager(t)
	if _, err := manager.settings.Update(func(settings *config.Settings) {
		settings.SiteLimits = []config.SiteLimit{{Host: "127.0.0.1", Connections: 1}}
	}); err != nil {
		t.Fatal(err)
	}
	start := time.Now().Add(2 * time.Second)
	job, err := manager.CreatePlanned(server.URL+"/file.bin", dir, "", 4, "", Plan{StartAt: &start})
	if err != nil || job.StartAt == nil || job.Status != StatusQueued {
		t.Fatalf("create scheduled job: status=%s start=%v err=%v", job.Status, job.StartAt, err)
	}
	manager.Close()
	manager, err = NewManager(manager.settings, filepath.Dir(manager.stateDir))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(manager.Close)
	if loaded, ok := manager.Get(job.ID); !ok || loaded.StartAt == nil || !loaded.StartAt.Equal(start) || requests.Load() != 0 {
		t.Fatalf("schedule changed during restart: %+v, requests %d", loaded, requests.Load())
	}
	done := waitStatus(t, manager, job.ID, StatusCompleted, 7*time.Second)
	if done.Connections != 1 || requests.Load() != 2 || done.StartAt != nil {
		t.Fatalf("unexpected completed job: %+v, requests %d", done, requests.Load())
	}
	data, err := os.ReadFile(done.Path)
	if err != nil || digest(data) != digest(payload) {
		t.Fatalf("incorrect scheduled file: %v", err)
	}
}

func TestPauseAllWorksWithBlockedQueue(t *testing.T) {
	manager, dir := newTestManager(t)
	if _, err := manager.settings.Update(func(settings *config.Settings) { settings.QueuePaused = true }); err != nil {
		t.Fatal(err)
	}
	manager.ApplySettings()
	job, err := manager.Create("http://127.0.0.1:1/file.bin", dir, "", 1, "")
	if err != nil || job.Status != StatusQueued {
		t.Fatalf("create job on blocked queue: status=%s err=%v", job.Status, err)
	}
	done := make(chan struct{})
	go func() { manager.PauseAll(); close(done) }()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("pause on blocked queue did not finish")
	}
	waitStatus(t, manager, job.ID, StatusPaused, time.Second)
}

func TestRefreshSignedURLPreservesValidatedPartialDownload(t *testing.T) {
	payload := makePayload(8 << 20)
	server, _ := newRangeServer(t, payload, 3*time.Millisecond, true)
	other, _ := newRangeServer(t, payload, 0, true)
	manager, dir := newTestManager(t)
	job, err := manager.Create(server.URL+"/file.bin?token=old", dir, "", 1, "")
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(4 * time.Second)
	for {
		current, _ := manager.Get(job.ID)
		if current.Status == StatusDownloading && current.Downloaded > 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("partial download never started")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err := manager.Pause(job.ID); err != nil {
		t.Fatal(err)
	}
	paused := waitStatus(t, manager, job.ID, StatusPaused, time.Second)
	if _, err := manager.ReplaceURL(context.Background(), job.ID, other.URL+"/file.bin"); err == nil {
		t.Fatal("reused a partial file for a different origin with the same ETag")
	}
	fresh := server.URL + "/file.bin?token=new"
	updated, err := manager.ReplaceURL(context.Background(), job.ID, fresh)
	if err != nil || updated.URL != fresh || updated.Downloaded != paused.Downloaded || updated.Path != paused.Path {
		t.Fatalf("refresh URL: %+v, %v", updated, err)
	}
	if err := manager.Resume(job.ID); err != nil {
		t.Fatal(err)
	}
	completed := waitStatus(t, manager, job.ID, StatusCompleted, 5*time.Second)
	got, err := os.ReadFile(completed.Path)
	if err != nil || digest(got) != digest(payload) {
		t.Fatalf("incorrect resumed file: %v", err)
	}
}
