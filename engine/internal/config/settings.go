// Package config owns the small, user-editable settings blob.
package config

import (
	"encoding/json"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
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
	// Proxy is an optional proxy URL; empty follows environment and OS settings.
	Proxy string `json:"proxy"`
	// UserAgent overrides the default User-Agent for HTTP downloads.
	UserAgent string `json:"userAgent"`
	// SpeedLimitKBps caps the whole app in KiB/s; 0 means unlimited.
	SpeedLimitKBps int `json:"speedLimitKBps"`
	// CategoriesEnabled files each download into a per-kind subdirectory.
	CategoriesEnabled bool `json:"categoriesEnabled"`
	// CategoryDirs maps a kind ("video", "audio", …) to its folder name.
	CategoryDirs map[string]string `json:"categoryDirs"`
	// SiteLimits caps individual hosts in KiB/s on top of the global ceiling.
	SiteLimits []SiteLimit `json:"siteLimits"`
	// AfterAllDone is what to do once the last task finishes: "", "shutdown" or "sleep".
	AfterAllDone    string           `json:"afterAllDone"`
	QueuePaused     bool             `json:"queuePaused"`
	QueueWindow     QueueWindow      `json:"queueWindow"`
	DownloadQueues  []DownloadQueue  `json:"downloadQueues"`
	TorrentTrackers []string         `json:"torrentTrackers,omitempty"`
	BTNetwork       *BTNetwork       `json:"btNetwork,omitempty"`
	Remote          RemoteSettings   `json:"remote"`
	DownloadPresets []DownloadPreset `json:"downloadPresets,omitempty"`
}

type BTNetwork struct {
	Port              int  `json:"port"`
	DisableIPv6       bool `json:"disableIPv6"`
	PortMapping       bool `json:"portMapping"`
	BootstrapTrackers bool `json:"bootstrapTrackers"`
}

const DefaultBTPort = 51413

func DefaultBTNetwork() BTNetwork { return BTNetwork{Port: DefaultBTPort} }

type RemoteSettings struct {
	Enabled bool   `json:"enabled"`
	LAN     bool   `json:"lan"`
	Port    int    `json:"port"`
	Secret  string `json:"secret,omitempty"`
}

const DefaultRemotePort = 16800

// SiteLimit is a per-host bandwidth ceiling.
type SiteLimit struct {
	Host        string `json:"host"`
	KBps        int    `json:"kbps"`
	Connections int    `json:"connections,omitempty"`
}

// QueueWindow uses the machine's local time. Empty endpoints disable the window.
type QueueWindow struct {
	Start string `json:"start"`
	End   string `json:"end"`
}

func (w QueueWindow) Valid() bool {
	if w.Start == "" && w.End == "" {
		return true
	}
	start, firstErr := time.Parse("15:04", w.Start)
	end, lastErr := time.Parse("15:04", w.End)
	return firstErr == nil && lastErr == nil && !start.Equal(end) && start.Format("15:04") == w.Start && end.Format("15:04") == w.End
}

func (w QueueWindow) Allows(now time.Time) bool {
	if w.Start == "" {
		return true
	}
	clock := now.Format("15:04")
	if w.Start < w.End {
		return clock >= w.Start && clock < w.End
	}
	return clock >= w.Start || clock < w.End
}

// CategoryKinds lists the folders a download can be filed into.
var CategoryKinds = []string{"video", "audio", "image", "document", "archive", "program", "other"}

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
		DownloadDir:       filepath.Join(home, "Downloads", "GuiLiu"),
		Connections:       8,
		MaxConcurrent:     2,
		AutoOpenFolder:    false,
		Proxy:             "",
		CategoriesEnabled: false,
		CategoryDirs:      defaultCategoryDirs(),
		AfterAllDone:      "",
		DownloadQueues:    []DownloadQueue{defaultDownloadQueue()},
		Remote:            RemoteSettings{Port: DefaultRemotePort},
		BTNetwork:         newBTNetwork(),
	}
}

func defaultCategoryDirs() map[string]string {
	return map[string]string{
		"video":    "视频",
		"audio":    "音频",
		"image":    "图片",
		"document": "文档",
		"archive":  "压缩包",
		"program":  "程序",
		"other":    "其他",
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
	return clone(s.cur)
}

func (s *Store) UserAgent() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.cur.UserAgent
}

func ValidUserAgent(value string) bool {
	for _, b := range []byte(value) {
		if b < ' ' || b == 0x7f {
			return false
		}
	}
	return true
}

func (s *Store) DataDir() string { return filepath.Dir(s.path) }

// Update applies fn to a copy, sanitizes it, persists it, then swaps it in.
func (s *Store) Update(fn func(*Settings)) (Settings, error) {
	return s.UpdateChecked(func(next *Settings) error {
		fn(next)
		return nil
	})
}

// UpdateChecked validates against the latest settings before attempting a write.
func (s *Store) UpdateChecked(fn func(*Settings) error) (Settings, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	previous := s.cur
	next := clone(previous)
	if err := fn(&next); err != nil {
		return Settings{}, err
	}
	s.cur = clone(next)
	s.sanitize()
	if err := s.saveLocked(); err != nil {
		s.cur = previous
		return s.cur, err
	}
	return clone(s.cur), nil
}

func clone(settings Settings) Settings {
	settings.CategoryDirs = maps.Clone(settings.CategoryDirs)
	settings.SiteLimits = append([]SiteLimit(nil), settings.SiteLimits...)
	settings.DownloadQueues = append([]DownloadQueue(nil), settings.DownloadQueues...)
	settings.TorrentTrackers = append([]string(nil), settings.TorrentTrackers...)
	settings.DownloadPresets = append([]DownloadPreset(nil), settings.DownloadPresets...)
	if settings.BTNetwork != nil {
		network := *settings.BTNetwork
		settings.BTNetwork = &network
	}
	return settings
}

func newBTNetwork() *BTNetwork {
	network := DefaultBTNetwork()
	return &network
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
	s.cur.UserAgent = strings.TrimSpace(s.cur.UserAgent)
	if !ValidUserAgent(s.cur.UserAgent) {
		s.cur.UserAgent = ""
	}
	if s.cur.BTNetwork == nil {
		s.cur.BTNetwork = newBTNetwork()
	}
	if s.cur.BTNetwork.Port != 0 && (s.cur.BTNetwork.Port < 1024 || s.cur.BTNetwork.Port > 65535) {
		s.cur.BTNetwork.Port = DefaultBTPort
	}
	if s.cur.Remote.Port < 1024 || s.cur.Remote.Port > 65535 {
		s.cur.Remote.Port = DefaultRemotePort
	}
	s.cur.TorrentTrackers, _ = Trackers(s.cur.TorrentTrackers)
	s.cur.DownloadPresets, _ = ValidatePresets(s.cur.DownloadPresets)
	s.cur.DownloadQueues = sanitizeQueues(s.cur.DownloadQueues)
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
	if s.cur.CategoryDirs == nil {
		s.cur.CategoryDirs = defaultCategoryDirs()
	}
	for _, kind := range CategoryKinds {
		name := strings.TrimSpace(s.cur.CategoryDirs[kind])
		// A folder name must stay a single path element under the download dir.
		name = strings.Trim(name, `\/`)
		if name == "" || name == "." || name == ".." || strings.ContainsAny(name, `/\`) {
			name = defaultCategoryDirs()[kind]
		}
		s.cur.CategoryDirs[kind] = name
	}
	limits := s.cur.SiteLimits[:0]
	for _, l := range s.cur.SiteLimits {
		host := strings.ToLower(strings.TrimSpace(l.Host))
		if host == "" {
			continue
		}
		if l.KBps < 0 {
			l.KBps = 0
		}
		if l.KBps > 10_000_000 {
			l.KBps = 10_000_000
		}
		limits = append(limits, SiteLimit{Host: host, KBps: l.KBps, Connections: max(0, min(l.Connections, 32))})
	}
	s.cur.SiteLimits = limits
	if !s.cur.QueueWindow.Valid() {
		s.cur.QueueWindow = QueueWindow{}
	}
	switch s.cur.AfterAllDone {
	case "shutdown", "sleep":
	default:
		s.cur.AfterAllDone = ""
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
