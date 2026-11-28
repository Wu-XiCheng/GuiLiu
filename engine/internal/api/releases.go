package api

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

type releaseAsset struct {
	ID     int64  `json:"id"`
	Name   string `json:"name"`
	URL    string `json:"browser_download_url"`
	Size   int64  `json:"size"`
	Digest string `json:"digest,omitempty"`
}

type githubRelease struct {
	Tag         string         `json:"tag_name"`
	Name        string         `json:"name"`
	Notes       string         `json:"body"`
	PublishedAt string         `json:"published_at"`
	Assets      []releaseAsset `json:"assets"`
}

type subscription struct {
	Repo     string         `json:"repo"`
	Platform string         `json:"platform"`
	Seen     string         `json:"seen,omitempty"`
	Latest   *githubRelease `json:"latest,omitempty"`
	ETag     string         `json:"etag,omitempty"`
	Checked  time.Time      `json:"checked"`
	Error    string         `json:"error,omitempty"`
}

type releaseMonitor struct {
	mu        sync.Mutex
	refreshMu sync.Mutex
	path      string
	items     []subscription
	client    *http.Client
	baseURL   string
	limited   time.Time
}

func newReleaseMonitor(dir string) *releaseMonitor {
	m := &releaseMonitor{
		path: filepath.Join(dir, "releases.json"), baseURL: "https://api.github.com",
		client: &http.Client{Timeout: 12 * time.Second},
	}
	data, err := os.ReadFile(m.path)
	if err == nil {
		if err := json.Unmarshal(data, &m.items); err != nil {
			log.Printf("guiliu: loading releases: %v", err)
			m.items = nil
		}
	}
	if len(m.items) > 12 {
		m.items = m.items[:12]
	}
	return m
}

func (m *releaseMonitor) saveLocked() error {
	data, err := json.Marshal(m.items)
	if err != nil {
		return err
	}
	tmp := m.path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	defer os.Remove(tmp)
	return os.Rename(tmp, m.path)
}

var githubRepo = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9-]{0,38}/[a-zA-Z0-9_.-]{1,100}$`)
var assetParts = regexp.MustCompile(`[^a-z0-9]+`)

func parseRepo(raw string) string {
	raw = strings.TrimSpace(raw)
	if u, err := url.Parse(raw); err == nil && u.Scheme != "" {
		if u.Scheme != "https" || !strings.EqualFold(u.Host, "github.com") || u.User != nil {
			return ""
		}
		parts := strings.Split(strings.Trim(u.Path, "/"), "/")
		if len(parts) < 2 {
			return ""
		}
		raw = parts[0] + "/" + parts[1]
	}
	raw = strings.TrimSuffix(strings.Trim(raw, "/"), ".git")
	if !githubRepo.MatchString(raw) || strings.HasSuffix(raw, "/.") || strings.HasSuffix(raw, "/..") {
		return ""
	}
	return strings.ToLower(raw)
}

func validPlatform(s string) bool {
	switch s {
	case "all", "windows-x64", "windows-arm64", "linux-x64", "mac-arm64":
		return true
	}
	return false
}

func assetMatches(platform, asset string) bool {
	if platform == "all" {
		return true
	}
	asset = strings.ToLower(asset)
	words := strings.Split(assetParts.ReplaceAllString(asset, " "), " ")
	has := func(values ...string) bool {
		for _, word := range words {
			for _, value := range values {
				if word == value {
					return true
				}
			}
		}
		return false
	}
	x64 := has("x64", "amd64", "win64") || strings.Contains(asset, "x86_64") || strings.Contains(asset, "x86-64")
	arm64 := has("arm64", "aarch64")
	windows := has("windows", "win", "win64") || strings.HasSuffix(asset, ".exe") || strings.HasSuffix(asset, ".msi")
	switch platform {
	case "windows-x64":
		return windows && x64 && !arm64
	case "windows-arm64":
		return windows && arm64
	case "linux-x64":
		return has("linux", "appimage") && x64 && !arm64
	case "mac-arm64":
		return (has("mac", "macos", "darwin", "osx", "dmg") || strings.HasSuffix(asset, ".pkg")) && arm64
	}
	return false
}

func validReleaseAsset(repo string, asset releaseAsset) bool {
	u, err := url.Parse(asset.URL)
	return err == nil && u.Scheme == "https" && u.User == nil && strings.EqualFold(u.Host, "github.com") &&
		strings.HasPrefix(strings.ToLower(u.Path), "/"+repo+"/releases/download/") &&
		asset.ID > 0 && asset.Size >= 0 && asset.Name != "" && len(asset.Name) <= 240
}

func (m *releaseMonitor) find(repo string) int {
	for i, item := range m.items {
		if item.Repo == repo {
			return i
		}
	}
	return -1
}

func (m *releaseMonitor) snapshot() []subscription {
	m.mu.Lock()
	defer m.mu.Unlock()
	result := append([]subscription{}, m.items...)
	for i, item := range result {
		if item.Latest == nil {
			continue
		}
		release := *item.Latest
		release.Assets = []releaseAsset{}
		for _, asset := range item.Latest.Assets {
			if assetMatches(item.Platform, asset.Name) {
				release.Assets = append(release.Assets, asset)
			}
		}
		result[i].Latest = &release
	}
	return result
}

func (m *releaseMonitor) check(ctx context.Context, only string) {
	if !m.refreshMu.TryLock() {
		return
	}
	defer m.refreshMu.Unlock()
	m.mu.Lock()
	items := append([]subscription(nil), m.items...)
	m.mu.Unlock()
	for _, item := range items {
		if ctx.Err() != nil || time.Now().Before(m.limited) {
			return
		}
		if (only != "" && item.Repo != only) || time.Since(item.Checked) < time.Minute {
			continue
		}
		release, etag, err := m.lookup(ctx, item)
		if ctx.Err() != nil {
			return
		}
		m.mu.Lock()
		if i := m.find(item.Repo); i >= 0 {
			current := &m.items[i]
			current.Checked = time.Now()
			current.Error = ""
			if err != nil {
				current.Error = err.Error()
			} else if release != nil {
				if current.Seen == "" {
					current.Seen = release.Tag
				}
				current.Latest, current.ETag = release, etag
			}
			if err := m.saveLocked(); err != nil {
				current.Error = "无法保存订阅状态"
			}
		}
		m.mu.Unlock()
	}
}

func (m *releaseMonitor) lookup(ctx context.Context, item subscription) (*githubRelease, string, error) {
	if parseRepo(item.Repo) != item.Repo {
		return nil, "", fmt.Errorf("仓库名称无效")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, m.baseURL+"/repos/"+item.Repo+"/releases/latest", nil)
	if err != nil {
		return nil, "", err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	req.Header.Set("User-Agent", "GuiLiu")
	if item.ETag != "" {
		req.Header.Set("If-None-Match", item.ETag)
	}
	response, err := m.client.Do(req)
	if err != nil {
		return nil, "", fmt.Errorf("暂时无法连接 GitHub")
	}
	defer response.Body.Close()
	switch response.StatusCode {
	case http.StatusNotModified:
		return nil, "", nil
	case http.StatusNotFound:
		return nil, "", fmt.Errorf("仓库不存在，或尚无公开的正式发行版")
	case http.StatusTooManyRequests, http.StatusForbidden:
		if response.StatusCode == http.StatusTooManyRequests || response.Header.Get("X-RateLimit-Remaining") == "0" {
			m.limited = time.Now().Add(time.Minute)
			if reset, err := strconv.ParseInt(response.Header.Get("X-RateLimit-Reset"), 10, 64); err == nil {
				if at := time.Unix(reset, 0); at.After(m.limited) && at.Before(time.Now().Add(2*time.Hour)) {
					m.limited = at
				}
			}
			return nil, "", fmt.Errorf("GitHub 请求频率受限，稍后会自动重试")
		}
	}
	if response.StatusCode != http.StatusOK {
		return nil, "", fmt.Errorf("GitHub 返回 HTTP %d", response.StatusCode)
	}
	var release githubRelease
	if err := json.NewDecoder(io.LimitReader(response.Body, 4<<20)).Decode(&release); err != nil || release.Tag == "" {
		return nil, "", fmt.Errorf("无法读取 GitHub 发行版")
	}
	release.Notes = truncateText(release.Notes, 4000)
	release.Name = truncateText(release.Name, 150)
	release.Assets = append([]releaseAsset(nil), release.Assets[:min(len(release.Assets), 100)]...)
	allowed := release.Assets[:0]
	for _, asset := range release.Assets {
		if validReleaseAsset(item.Repo, asset) {
			allowed = append(allowed, asset)
		}
	}
	release.Assets = allowed
	return &release, response.Header.Get("ETag"), nil
}

func truncateText(text string, limit int) string {
	runes := []rune(text)
	return string(runes[:min(len(runes), limit)])
}

func (m *releaseMonitor) run(ctx context.Context) {
	m.check(ctx, "")
	ticker := time.NewTicker(30 * time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			m.check(ctx, "")
		}
	}
}

func (s *Server) listReleases(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, s.releases.snapshot())
}

func (s *Server) putRelease(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Repo     string `json:"repo"`
		Platform string `json:"platform"`
	}
	if err := decodeJSON(w, r, &in); err != nil || !validPlatform(in.Platform) {
		writeErr(w, http.StatusBadRequest, "请选择仓库和附件平台")
		return
	}
	repo := parseRepo(in.Repo)
	if repo == "" {
		writeErr(w, http.StatusBadRequest, "请输入 GitHub 仓库链接或 owner/repo")
		return
	}
	m := s.releases
	m.mu.Lock()
	i := m.find(repo)
	old := append([]subscription(nil), m.items...)
	if i >= 0 {
		m.items[i].Platform = in.Platform
	} else if len(m.items) >= 12 {
		m.mu.Unlock()
		writeErr(w, http.StatusBadRequest, "最多订阅 12 个 GitHub 仓库")
		return
	} else {
		m.items = append(m.items, subscription{Repo: repo, Platform: in.Platform})
	}
	err := m.saveLocked()
	if err != nil {
		m.items = old
	}
	m.mu.Unlock()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "无法保存订阅")
		return
	}
	m.check(r.Context(), repo)
	writeJSON(w, http.StatusOK, m.snapshot())
}

func requestRepo(r *http.Request) string {
	return parseRepo(r.PathValue("owner") + "/" + r.PathValue("repo"))
}

func (s *Server) deleteRelease(w http.ResponseWriter, r *http.Request) {
	m := s.releases
	m.mu.Lock()
	i := m.find(requestRepo(r))
	if i < 0 {
		m.mu.Unlock()
		writeErr(w, http.StatusNotFound, "订阅不存在")
		return
	}
	original := append([]subscription(nil), m.items...)
	m.items = append(m.items[:i], m.items[i+1:]...)
	err := m.saveLocked()
	if err != nil {
		m.items = original
	}
	m.mu.Unlock()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "无法保存订阅列表")
		return
	}
	writeJSON(w, http.StatusOK, m.snapshot())
}

func (s *Server) refreshReleases(w http.ResponseWriter, r *http.Request) {
	s.releases.check(r.Context(), "")
	writeJSON(w, http.StatusOK, s.releases.snapshot())
}

func (s *Server) releaseAction(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Tag     string `json:"tag"`
		AssetID int64  `json:"assetId"`
	}
	if err := decodeJSON(w, r, &in); err != nil {
		writeErr(w, http.StatusBadRequest, "发行版请求无效")
		return
	}
	m := s.releases
	m.mu.Lock()
	defer m.mu.Unlock()
	i := m.find(requestRepo(r))
	if i < 0 || m.items[i].Latest == nil || m.items[i].Latest.Tag != in.Tag {
		writeErr(w, http.StatusConflict, "发行版已变化，请刷新订阅")
		return
	}
	item := &m.items[i]
	if r.PathValue("action") == "seen" {
		old := item.Seen
		item.Seen = in.Tag
		if err := m.saveLocked(); err != nil {
			item.Seen = old
			writeErr(w, http.StatusInternalServerError, "无法保存已读状态")
			return
		}
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if r.PathValue("action") != "download" {
		writeErr(w, http.StatusNotFound, "未知订阅操作")
		return
	}
	for _, asset := range item.Latest.Assets {
		if asset.ID != in.AssetID || !validReleaseAsset(item.Repo, asset) || !assetMatches(item.Platform, asset.Name) {
			continue
		}
		digest, ok := strings.CutPrefix(asset.Digest, "sha256:")
		if _, err := hex.DecodeString(digest); !ok || err != nil || len(digest) != 64 {
			digest = ""
		}
		job, err := s.mgr.CreateReleaseAsset(asset.URL, asset.Name, digest)
		if err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		writeJSON(w, http.StatusCreated, job)
		return
	}
	writeErr(w, http.StatusNotFound, "发行附件不存在或与平台筛选不符")
}
