// Package config owns the small, user-editable settings blob.
package config

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync"
)

// Settings is persisted as JSON in the app data directory.
type Settings struct {
	// DownloadDir is the default destination directory for new jobs.
	DownloadDir string `json:"downloadDir"`
	// Connections is the default number of parallel range requests per job.
	Connections int `json:"connections"`
	// MaxConcurrent is how many jobs may download at the same time.
	MaxConcurrent int `json:"maxConcurrent"`
	// AutoOpenFolder reveals the finished file in Explorer.
	AutoOpenFolder bool `json:"autoOpenFolder"`
	// Proxy is an optional http(s) proxy URL; empty means "use environment".
	Proxy string `json:"proxy"`
	// SpeedLimitKBps caps the whole app in KiB/s; 0 means unlimited.
	SpeedLimitKBps int `json:"speedLimitKBps"`
}

// Store guards the settings file.
type Store struct {
	mu   sync.RWMutex
	path string
	cur  Settings
}

// Defaults returns settings for a fresh install.
func Defaults() Settings {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		home = "."
	}
	return Settings{
		DownloadDir:    filepath.Join(home, "Downloads", "GuiLiu"),
		Connections:    8,
		MaxConcurrent:  2,
		AutoOpenFolder: false,
		Proxy:          "",
	}
}

// Load reads settings from dir (creating defaults when missing).
func Load(dir string) (*Store, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	s := &Store{path: filepath.Join(dir, "settings.json"), cur: Defaults()}
	raw, err := os.ReadFile(s.path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			if err := s.saveLocked(); err != nil {
				return nil, err
			}
			return s, nil
		}
		return nil, err
	}
	if err := json.Unmarshal(raw, &s.cur); err != nil {
		// A corrupt settings file must not brick the app: keep defaults.
		s.cur = Defaults()
	}
	s.sanitize()
	return s, nil
}

// Get returns a copy of the current settings.
func (s *Store) Get() Settings {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.cur
}

// Update applies fn to a copy, sanitizes it, persists it, then swaps it in.
func (s *Store) Update(fn func(*Settings)) (Settings, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	next := s.cur
	fn(&next)
	s.cur = next
	s.sanitize()
	if err := s.saveLocked(); err != nil {
		return s.cur, err
	}
	return s.cur, nil
}

// Dir ensures the configured download directory exists and returns it.
func (s *Store) DownloadDir() (string, error) {
	dir := s.Get().DownloadDir
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	return dir, nil
}

func (s *Store) sanitize() {
	if s.cur.DownloadDir == "" {
		s.cur.DownloadDir = Defaults().DownloadDir
	}
	s.cur.DownloadDir = filepath.Clean(s.cur.DownloadDir)
	if s.cur.Connections < 1 {
		s.cur.Connections = 1
	}
	if s.cur.Connections > 32 {
		s.cur.Connections = 32
	}
	if s.cur.MaxConcurrent < 1 {
		s.cur.MaxConcurrent = 1
	}
	if s.cur.MaxConcurrent > 8 {
		s.cur.MaxConcurrent = 8
	}
	if s.cur.SpeedLimitKBps < 0 {
		s.cur.SpeedLimitKBps = 0
	}
	if s.cur.SpeedLimitKBps > 10_000_000 {
		s.cur.SpeedLimitKBps = 10_000_000
	}
}

func (s *Store) saveLocked() error {
	raw, err := json.MarshalIndent(s.cur, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic(s.path, raw)
}

// writeFileAtomic writes data to path via a sibling temp file + rename.
func writeFileAtomic(path string, data []byte) error {
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}
