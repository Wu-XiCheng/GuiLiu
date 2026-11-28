package download

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"unicode/utf8"
)

var reservedFileName = regexp.MustCompile(`(?i)^(con|prn|aux|nul|com[0-9¹²³]|lpt[0-9¹²³])(\.|$)`)

func validFileComponent(name string) bool {
	return name != "" && len(name) <= 240 && utf8.ValidString(name) && name == strings.TrimSpace(name) &&
		!strings.HasSuffix(name, ".") && !strings.ContainsAny(name, `\/:*?"<>|`) &&
		!strings.ContainsFunc(name, func(r rune) bool { return r < 32 || r == 127 }) &&
		filepath.IsLocal(name) && !reservedFileName.MatchString(name)
}

func validRelativeFolder(folder string) bool {
	if folder == "" || folder == "." {
		return true
	}
	if len(folder) > 1024 || !fs.ValidPath(folder) {
		return false
	}
	for part := range strings.SplitSeq(folder, "/") {
		if !validFileComponent(part) {
			return false
		}
	}
	return true
}

// CollectionItem identifies a portable HTTP download and its relative destination.
type CollectionItem struct {
	URL      string `json:"url"`
	FileName string `json:"fileName"`
	Folder   string `json:"folder"`
	SHA256   string `json:"sha256,omitempty"`
}

func (m *Manager) CreateCollection(base string, items []CollectionItem) ([]JobView, error) {
	if len(items) < 1 || len(items) > 100 {
		return nil, errors.New("每份下载清单需要 1–100 个文件")
	}
	if !filepath.IsAbs(base) {
		return nil, errors.New("请选择清单的保存根目录")
	}
	base = filepath.Clean(base)
	type candidate struct {
		item   CollectionItem
		folder string
	}
	pending := make([]candidate, 0, len(items))
	seen := map[string]bool{}
	for i, item := range items {
		item.URL = strings.TrimSpace(item.URL)
		item.SHA256 = strings.ToLower(item.SHA256)
		if !downloadURL(item.URL) || !validFileComponent(item.FileName) || !validRelativeFolder(item.Folder) ||
			(item.SHA256 != "" && !validChecksum(item.SHA256)) {
			return nil, fmt.Errorf("清单第 %d 项的链接、保存路径或 SHA-256 无效", i+1)
		}
		sub := filepath.Clean(filepath.FromSlash(item.Folder))
		key := strings.ToLower(filepath.Join(sub, item.FileName))
		if seen[key] {
			return nil, fmt.Errorf("清单第 %d 项的目标位置重复", i+1)
		}
		seen[key] = true
		pending = append(pending, candidate{item, sub})
	}

	if err := os.MkdirAll(base, 0o755); err != nil {
		return nil, err
	}
	root, err := os.OpenRoot(base)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	for _, entry := range pending {
		if err := root.MkdirAll(entry.folder, 0o755); err != nil {
			return nil, fmt.Errorf("无法创建清单保存目录：%w", err)
		}
	}
	jobs := make([]JobView, 0, len(pending))
	for _, entry := range pending {
		j := newJob(m, entry.item.URL, filepath.Join(base, entry.folder), entry.item.FileName, m.defaultConnections())
		j.expectedSHA256 = entry.item.SHA256
		j.dirAuto = false
		jobs = append(jobs, m.addPlanned(j, Plan{}))
	}
	return jobs, nil
}

func (m *Manager) CreateReleaseAsset(address, name, digest string) (JobView, error) {
	if !downloadURL(address) || !validFileComponent(name) || (digest != "" && !validChecksum(digest)) {
		return JobView{}, errors.New("发行附件的地址、文件名或校验值无效")
	}
	dir, err := m.settings.DownloadDir()
	if err != nil {
		return JobView{}, err
	}
	j := newJob(m, address, dir, name, m.defaultConnections())
	j.dirAuto = true
	j.expectedSHA256 = strings.ToLower(digest)
	return m.addPlanned(j, Plan{}), nil
}
