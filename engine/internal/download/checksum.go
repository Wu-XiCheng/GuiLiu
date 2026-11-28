package download

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path"
	"strings"
	"time"

	"guiliu/engine/internal/config"
)

func (m *Manager) presetFor(name string, addresses ...string) config.DownloadPreset {
	hosts := make([]string, 0, len(addresses))
	for _, raw := range addresses {
		if u, err := url.Parse(raw); err == nil && u.Hostname() != "" {
			hosts = append(hosts, u.Hostname())
		}
	}
	for _, rule := range m.settings.Get().DownloadPresets {
		if rule.Matches(name, hosts...) {
			return rule
		}
	}
	return config.DownloadPreset{}
}

func companionURLs(raw string) []string {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || u.User != nil || (u.Scheme != "http" && u.Scheme != "https") ||
		u.Path == "" || strings.HasSuffix(u.Path, "/") {
		return nil
	}
	u.RawPath, u.RawQuery, u.Fragment, u.ForceQuery = "", "", "", false
	original := u.Path
	u.Path = original + ".sha256"
	first := u.String()
	u.Path = original + ".sha256sum"
	second := u.String()
	u.Path = path.Join(path.Dir(original), "SHA256SUMS")
	return []string{first, second, u.String()}
}

func validChecksum(s string) bool {
	if len(s) != sha256.Size*2 {
		return false
	}
	_, err := hex.DecodeString(s)
	return err == nil
}

// A bare digest is meaningful only in a file-specific companion. For a
// checksum list, the filename must match the original remote filename.
func parseChecksum(raw, name string, bareAllowed bool) string {
	raw = strings.TrimPrefix(strings.TrimSpace(raw), "\uFEFF")
	if bareAllowed && validChecksum(raw) {
		return strings.ToLower(raw)
	}
	match := ""
	for line := range strings.SplitSeq(raw, "\n") {
		hash, rest, ok := strings.Cut(strings.TrimSpace(line), " ")
		file := strings.TrimPrefix(strings.TrimSpace(rest), "*")
		file = strings.TrimPrefix(file, "./")
		if !ok || !validChecksum(hash) || file != name {
			continue
		}
		hash = strings.ToLower(hash)
		if match != "" && match != hash {
			return ""
		}
		match = hash
	}
	return match
}

func (j *Job) expectedChecksum(ctx context.Context) string {
	seen := map[string]bool{}
	for _, source := range []string{j.sourceURL, j.URL, j.finalURL} {
		for index, address := range companionURLs(source) {
			if seen[address] || ctx.Err() != nil {
				continue
			}
			seen[address] = true
			req, err := newRequest(ctx, http.MethodGet, address)
			if err != nil {
				continue
			}
			resp, err := j.mgr.client.Do(req)
			if err != nil {
				continue
			}
			const maxChecksumSize = 256 << 10
			var hash string
			if resp.StatusCode == http.StatusOK && resp.ContentLength <= maxChecksumSize {
				data, err := io.ReadAll(io.LimitReader(resp.Body, maxChecksumSize+1))
				if err == nil && len(data) <= maxChecksumSize {
					hash = parseChecksum(string(data), j.checksumName, index < 2)
				}
			}
			resp.Body.Close()
			if hash != "" {
				return hash
			}
		}
	}
	return ""
}

type checksumReader struct {
	ctx context.Context
	io.Reader
}

func (r checksumReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.Reader.Read(p)
}

func (j *Job) verifyFileChecksum(fingerprint string, hashErr error) (string, error) {
	expected := j.expectedSHA256
	if expected == "" {
		ctx, cancel := context.WithTimeout(j.ctx, 8*time.Second)
		expected = j.expectedChecksum(ctx)
		cancel()
	}
	if expected == "" {
		return "missing", nil
	}
	if hashErr != nil {
		return "error", fmt.Errorf("SHA-256 校验无法读取文件: %w", hashErr)
	}
	if fingerprint != expected {
		return "mismatch", errors.New("SHA-256 校验不匹配，文件已保留供检查")
	}
	return "verified", nil
}
