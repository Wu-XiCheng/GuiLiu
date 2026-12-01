package api

import (
	"context"
	"encoding/hex"
	"errors"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

const officialRepo = "wu-xicheng/guiliu"
const releasesPage = "https://github.com/Wu-XiCheng/GuiLiu/releases/latest"

var officialVersionPattern = regexp.MustCompile(`^v?(0|[1-9][0-9]*)[.](0|[1-9][0-9]*)[.](0|[1-9][0-9]*)$`)

type updateState struct {
	mu      sync.Mutex
	latest  *githubRelease
	etag    string
	checked time.Time
}

type updateInfo struct {
	Current         string `json:"current"`
	Latest          string `json:"latest"`
	Available       bool   `json:"available"`
	Page            string `json:"page"`
	Installer       string `json:"installer,omitempty"`
	InstallerSHA256 string `json:"installerSha256,omitempty"`
	PublishedAt     string `json:"publishedAt"`
}

func versionParts(raw string) ([]uint64, error) {
	match := officialVersionPattern.FindStringSubmatch(raw)
	if match == nil {
		return nil, errors.New("版本号格式无效")
	}
	parts := make([]uint64, 3)
	for i, part := range match[1:] {
		n, err := strconv.ParseUint(part, 10, 32)
		if err != nil {
			return nil, errors.New("版本号格式无效")
		}
		parts[i] = n
	}
	return parts, nil
}

func (s *Server) officialRelease(ctx context.Context) (*githubRelease, error) {
	state := &s.updates
	state.mu.Lock()
	defer state.mu.Unlock()
	if state.latest != nil && time.Since(state.checked) < time.Minute {
		return state.latest, nil
	}
	monitor := s.releases
	monitor.refreshMu.Lock()
	defer monitor.refreshMu.Unlock()
	if time.Now().Before(monitor.limited) {
		return nil, errors.New("GitHub 请求频率受限，请稍后再试")
	}
	fresh, etag, err := monitor.lookup(ctx, subscription{Repo: officialRepo, ETag: state.etag})
	if err != nil {
		return nil, err
	}
	if fresh != nil {
		state.latest, state.etag = fresh, etag
	}
	if state.latest == nil {
		return nil, errors.New("无法读取 GuiLiu 正式发行版")
	}
	state.checked = time.Now()
	return state.latest, nil
}

func (s *Server) currentUpdate(ctx context.Context) (updateInfo, *releaseAsset, error) {
	release, err := s.officialRelease(ctx)
	if err != nil {
		return updateInfo{}, nil, err
	}
	current, err := versionParts(s.version)
	if err != nil {
		return updateInfo{}, nil, err
	}
	latest, err := versionParts(release.Tag)
	if err != nil {
		return updateInfo{}, nil, err
	}
	out := updateInfo{
		Current: s.version, Latest: release.Tag, Available: slices.Compare(latest, current) > 0,
		Page: releasesPage, PublishedAt: release.PublishedAt,
	}
	if !out.Available {
		return out, nil, nil
	}
	for _, asset := range release.Assets {
		name := strings.ToLower(asset.Name)
		if !assetMatches("windows-x64", name) || !strings.HasSuffix(name, "-setup.exe") || !strings.HasPrefix(name, "guiliu") {
			continue
		}
		out.Installer = asset.Name
		if digest, ok := strings.CutPrefix(asset.Digest, "sha256:"); ok && len(digest) == 64 {
			if _, err := hex.DecodeString(digest); err == nil {
				out.InstallerSHA256 = strings.ToLower(digest)
			}
		}
		return out, &asset, nil
	}
	return out, nil, nil
}

func (s *Server) checkUpdate(w http.ResponseWriter, r *http.Request) {
	out, _, err := s.currentUpdate(r.Context())
	if err != nil {
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) downloadUpdate(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Tag string `json:"tag"`
	}
	if err := decodeJSONLimit(w, r, &in, 1024); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	out, asset, err := s.currentUpdate(r.Context())
	if err != nil {
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}
	if out.Latest != in.Tag || asset == nil {
		writeErr(w, http.StatusConflict, "发行版已变化或没有合适的安装包，请重新检查")
		return
	}
	job, err := s.mgr.CreateReleaseAsset(asset.URL, asset.Name, out.InstallerSHA256)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, job)
}
