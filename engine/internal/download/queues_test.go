package download

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"guiliu/engine/internal/config"
)

func TestDownloadQueuesDispatchIndependently(t *testing.T) {
	m, dir := newTestManager(t)
	release := map[string]chan struct{}{
		"/a1.bin": make(chan struct{}), "/a2.bin": make(chan struct{}),
		"/b1.bin": make(chan struct{}), "/b2.bin": make(chan struct{}),
	}
	started := make(chan string, len(release))
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", "1")
		if r.Method == http.MethodHead {
			return
		}
		if r.Header.Get("Range") != "" {
			_, _ = w.Write([]byte{42})
			return
		}
		started <- r.URL.Path
		select {
		case <-release[r.URL.Path]:
			_, _ = w.Write([]byte{42})
		case <-r.Context().Done():
		}
	}))
	t.Cleanup(server.Close)
	t.Cleanup(m.Close)
	waitStart := func(want string) {
		t.Helper()
		select {
		case got := <-started:
			if got != want {
				t.Fatalf("started %s, want %s", got, want)
			}
		case <-time.After(3 * time.Second):
			t.Fatalf("%s did not start", want)
		}
	}
	apply := func(edit func(*config.Settings)) {
		t.Helper()
		if _, err := m.settings.Update(edit); err != nil {
			t.Fatal(err)
		}
		m.ApplySettings()
	}
	now := time.Now()
	closedWindow := config.QueueWindow{Start: now.Add(time.Hour).Format("15:04"), End: now.Add(2 * time.Hour).Format("15:04")}
	apply(func(s *config.Settings) {
		s.MaxConcurrent = 2
		s.DownloadQueues = []config.DownloadQueue{
			{ID: "a", Name: "A", MaxConcurrent: 1},
			{ID: "b", Name: "B", Paused: true, Window: closedWindow},
		}
	})
	create := func(path, queue, priority string) JobView {
		t.Helper()
		job, err := m.CreatePlanned(server.URL+path, dir, "", 1, priority, Plan{QueueID: queue})
		if err != nil || job.QueueID != queue {
			t.Fatalf("created job %+v, err=%v", job, err)
		}
		return job
	}
	firstA := create("/a1.bin", "a", "")
	waitStart("/a1.bin")
	secondA := create("/a2.bin", "a", PriorityHigh)
	firstB := create("/b1.bin", "b", "")
	secondB := create("/b2.bin", "b", "")
	assertWaiting := func(jobs ...JobView) {
		t.Helper()
		for _, job := range jobs {
			if got, _ := m.Get(job.ID); got.Diagnosis != "queue_wait" {
				t.Fatalf("expected %s to wait, got %+v", job.URL, got)
			}
		}
	}
	assertWaiting(secondA, firstB, secondB)
	apply(func(s *config.Settings) { s.DownloadQueues[2].Paused = false })
	assertWaiting(firstB, secondB)
	apply(func(s *config.Settings) { s.DownloadQueues[2].Window = config.QueueWindow{} })
	waitStart("/b1.bin")
	assertWaiting(secondA, secondB)
	if _, err := m.MoveToQueue(firstA.ID, "b"); err != ErrQueueJobActive {
		t.Fatalf("moved running job: %v", err)
	}
	close(release["/b1.bin"])
	waitStart("/b2.bin")
	assertWaiting(secondA)
	close(release["/a1.bin"])
	waitStart("/a2.bin")
	close(release["/a2.bin"])
	close(release["/b2.bin"])
	for _, job := range []JobView{firstA, secondA, firstB, secondB} {
		waitStatus(t, m, job.ID, StatusCompleted, 3*time.Second)
	}
}

func TestDownloadQueueMoveAndRemovalSurviveRestart(t *testing.T) {
	m, dir := newTestManager(t)
	if _, err := m.settings.Update(func(s *config.Settings) {
		s.QueuePaused = true
		s.DownloadQueues = append(s.DownloadQueues, config.DownloadQueue{ID: "work", Name: "Work", MaxConcurrent: 1})
	}); err != nil {
		t.Fatal(err)
	}
	m.ApplySettings()
	job, err := m.CreatePlanned("http://127.0.0.1:1/a.bin", dir, "", 1, "", Plan{})
	if err != nil || job.QueueID != config.DefaultQueueID {
		t.Fatalf("default queue: %+v, %v", job, err)
	}
	moved, err := m.MoveToQueue(job.ID, "work")
	if err != nil || moved.QueueID != "work" || moved.QueueSeq <= job.QueueSeq {
		t.Fatalf("move: %+v, %v", moved, err)
	}
	restart := func(current *Manager) *Manager {
		t.Helper()
		current.Close()
		store, err := config.Load(current.settings.DataDir())
		if err != nil {
			t.Fatal(err)
		}
		next, err := NewManager(store, filepath.Dir(current.stateDir))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(next.Close)
		return next
	}
	m = restart(m)
	if saved, ok := m.Get(job.ID); !ok || saved.QueueID != "work" || saved.Status != StatusQueued {
		t.Fatalf("restored move: %+v", saved)
	}
	if queues := m.settings.Get().DownloadQueues; len(queues) != 2 || queues[1].MaxConcurrent != 1 {
		t.Fatalf("restored queue policy: %+v", queues)
	}
	newJob, err := m.CreatePlanned("http://127.0.0.1:1/b.bin", dir, "", 1, "", Plan{Later: true})
	if err != nil || newJob.QueueSeq <= moved.QueueSeq {
		t.Fatalf("jobs added after a restart should append: %+v, %v", newJob, err)
	}
	if _, err := m.settings.Update(func(s *config.Settings) { s.DownloadQueues = nil }); err != nil {
		t.Fatal(err)
	}
	m.ApplySettings()
	m = restart(m)
	if saved, ok := m.Get(job.ID); !ok || saved.QueueID != config.DefaultQueueID || saved.Status != StatusQueued {
		t.Fatalf("restored job from deleted queue: %+v", saved)
	}
}
