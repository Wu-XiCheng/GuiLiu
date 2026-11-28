package config

import (
	"fmt"
	"path/filepath"
	"regexp"
	"strings"
)

// DownloadPreset applies to HTTP downloads. Empty selectors match any value.
type DownloadPreset struct {
	Host   string `json:"host"`
	Suffix string `json:"suffix"`
	Folder string `json:"folder"`
	SHA256 bool   `json:"sha256"`
}

var presetHost = regexp.MustCompile(`^(\*\.)?[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?(\.[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?)*$`)
var presetSuffix = regexp.MustCompile(`^[a-z0-9]+([._-][a-z0-9]+)*$`)
var windowsDeviceName = regexp.MustCompile(`(?i)^(con|prn|aux|nul|com[1-9¹²³]|lpt[1-9¹²³])(\.|$)`)

func ValidatePresets(input []DownloadPreset) ([]DownloadPreset, error) {
	if len(input) > 32 {
		return nil, fmt.Errorf("最多保存 32 条下载预设")
	}
	out := make([]DownloadPreset, 0, len(input))
	for i, rule := range input {
		rule.Host = strings.ToLower(strings.TrimSpace(rule.Host))
		rule.Suffix = strings.ToLower(strings.TrimPrefix(strings.TrimSpace(rule.Suffix), "."))
		rule.Folder = strings.TrimSpace(rule.Folder)
		if rule.Host != "" && (len(rule.Host) > 253 || !presetHost.MatchString(rule.Host)) ||
			rule.Suffix != "" && (len(rule.Suffix) > 48 || !presetSuffix.MatchString(rule.Suffix)) {
			return nil, fmt.Errorf("第 %d 条的站点或后缀格式无效", i+1)
		}
		if rule.Folder != "" && (len(rule.Folder) > 160 || strings.ContainsAny(rule.Folder, `\/:*?"<>|`) ||
			strings.ContainsFunc(rule.Folder, func(r rune) bool { return r < 32 }) ||
			strings.HasSuffix(rule.Folder, ".") || filepath.Base(rule.Folder) != rule.Folder || windowsDeviceName.MatchString(rule.Folder)) {
			return nil, fmt.Errorf("第 %d 条的子目录名无效", i+1)
		}
		if rule.Folder == "" && !rule.SHA256 {
			return nil, fmt.Errorf("第 %d 条需要填写子目录或启用 SHA-256 校验", i+1)
		}
		out = append(out, rule)
	}
	return out, nil
}

func (rule DownloadPreset) Matches(name string, hosts ...string) bool {
	if rule.Suffix != "" && !strings.HasSuffix(strings.ToLower(name), "."+rule.Suffix) {
		return false
	}
	if rule.Host == "" {
		return true
	}
	suffix, wildcard := strings.CutPrefix(rule.Host, "*.")
	for _, host := range hosts {
		host = strings.ToLower(host)
		if host == suffix || wildcard && strings.HasSuffix(host, "."+suffix) {
			return true
		}
	}
	return false
}
