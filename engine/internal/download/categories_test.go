package download

import (
	"testing"

	"guiliu/engine/internal/config"
)

func TestKindForFile(t *testing.T) {
	cases := map[string]string{
		"movie.MP4": "video", "song.flac": "audio", "pic.JPG": "image",
		"doc.pdf": "document", "pack.zip": "archive", "setup.exe": "program",
		"blob.xyz": "other", "README": "other",
	}
	for name, want := range cases {
		if got := kindForFile(name); got != want {
			t.Errorf("kindForFile(%q) = %q, want %q", name, got, want)
		}
	}
}

func TestCategorySubdirFollowsSettings(t *testing.T) {
	m, _ := newTestManager(t)
	if got := m.categorySubdir("a.mp4"); got != "" {
		t.Fatalf("filing is off by default, got %q", got)
	}
	if _, err := m.settings.Update(func(s *config.Settings) {
		s.CategoriesEnabled = true
		s.CategoryDirs["video"] = "影片"
	}); err != nil {
		t.Fatalf("update settings: %v", err)
	}
	if got := m.categorySubdir("a.mp4"); got != "影片" {
		t.Fatalf("categorySubdir = %q, want 影片", got)
	}
	// A single path element only: the store must reject separators.
	if _, err := m.settings.Update(func(s *config.Settings) {
		s.CategoryDirs["video"] = `..\escape`
	}); err != nil {
		t.Fatalf("update settings: %v", err)
	}
	if got := m.categorySubdir("a.mp4"); got != "视频" {
		t.Fatalf("categorySubdir = %q, want the default after a bad name", got)
	}
}

func TestSetOrderRewritesQueuePositions(t *testing.T) {
	m, _ := newTestManager(t)
	a := newJob(m, "http://example.com/a.bin", t.TempDir(), "", 1)
	b := newJob(m, "http://example.com/b.bin", t.TempDir(), "", 1)
	a.queueSeq.Store(1)
	b.queueSeq.Store(2)
	m.mu.Lock()
	m.jobs[a.ID] = a
	m.jobs[b.ID] = b
	m.mu.Unlock()

	if err := m.SetOrder([]string{b.ID, a.ID}); err != nil {
		t.Fatalf("SetOrder: %v", err)
	}
	if b.queueSeq.Load() >= a.queueSeq.Load() {
		t.Fatalf("b should now run before a: b=%d a=%d", b.queueSeq.Load(), a.queueSeq.Load())
	}
}
