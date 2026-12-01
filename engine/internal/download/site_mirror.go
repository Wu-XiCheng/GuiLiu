package download

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/temoto/robotstxt"
	"guiliu/engine/internal/config"
)

const siteAgent = "GuiLiuMirror"
const maxSiteBytes = 512 << 20
const maxResourceBytes = 24 << 20

type SiteOptions struct {
	Depth    int `json:"depth"`
	MaxFiles int `json:"maxFiles"`
}

type SiteProgress struct {
	Files   int `json:"files"`
	Skipped int `json:"skipped"`
}

type siteResource struct {
	address   *url.URL
	name      string
	mediaType string
	header    string
	depth     int
}

type siteCapture struct {
	job      *Job
	client   http.Client
	origin   string
	stage    string
	group    *robotstxt.Group
	interval time.Duration
	options  SiteOptions
	seen     map[string]bool
	saved    map[string]*siteResource
	queue    []*siteResource
	files    []*siteResource
	bytes    int64
	fetched  int64
	skipped  int
}

func (m *Manager) CreateSite(raw, dir, priority string, plan Plan, options SiteOptions) (JobView, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Hostname() == "" || u.User != nil || (u.Scheme != "https" && u.Scheme != "http") {
		return JobView{}, errors.New("请输入有效的 HTTP(S) 站点入口")
	}
	if options.Depth < 0 || options.Depth > 12 || options.MaxFiles < 1 || options.MaxFiles > 1000 {
		return JobView{}, errors.New("深度须为 0–12，文件数上限须为 1–1000")
	}
	dir, _, err = m.transferDirectory(dir)
	if err != nil {
		return JobView{}, err
	}
	u = canonicalSiteURL(u)
	j := newJob(m, u.String(), dir, sanitizeFileName(u.Hostname())+" (offline)", 1)
	j.kind, j.priority, j.site = KindSite, normalizePriority(priority), &options
	return m.addPlanned(j, plan), nil
}

func canonicalSiteURL(u *url.URL) *url.URL {
	copy := *u
	copy.Fragment, copy.RawFragment = "", ""
	if copy.Path == "" {
		copy.Path = "/"
	}
	copy.Host = strings.TrimPrefix(config.Origin(&copy), copy.Scheme+"://")
	return &copy
}

func (j *Job) executeSite() {
	if err := j.captureSite(); err != nil {
		if j.ctx.Err() == nil {
			j.fail(err)
		}
		return
	}
	j.mgr.notify()
	if j.mgr.settings.Get().AutoOpenFolder {
		revealFile(j.filePath())
	}
	j.mgr.checkAllDone()
}

func (j *Job) captureSite() error {
	entry, err := url.Parse(j.URL)
	if err != nil || j.site == nil {
		return errors.New("站点镜像任务缺少配置")
	}
	if err := os.MkdirAll(j.dir, 0o755); err != nil {
		return err
	}
	stage, err := os.MkdirTemp(j.dir, ".guiliu-site-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage)
	c := siteCapture{
		job: j, client: *j.mgr.client, origin: config.Origin(entry),
		stage: stage, options: *j.site, interval: 150 * time.Millisecond,
		seen: make(map[string]bool), saved: make(map[string]*siteResource),
	}
	c.client.Timeout = 45 * time.Second
	c.client.CheckRedirect = func(r *http.Request, via []*http.Request) error {
		if len(via) >= 8 || config.Origin(r.URL) != c.origin || r.URL.User != nil {
			return errors.New("镜像采集仅跟随同源重定向")
		}
		if c.group != nil && !c.group.Test(r.URL.RequestURI()) {
			return errors.New("robots.txt 禁止采集重定向目标")
		}
		return nil
	}
	if err := c.loadRobots(entry); err != nil {
		return err
	}
	if !c.group.Test(entry.RequestURI()) {
		return errors.New("robots.txt 禁止采集此入口")
	}

	front := &siteResource{address: entry, name: "index.html"}
	c.seen[entry.String()] = true
	c.queue = append(c.queue, front)
	j.mu.Lock()
	j.siteProgress, j.torrentDone = SiteProgress{}, 0
	j.mu.Unlock()
	j.setStatus(StatusDownloading)
	for i := 0; i < len(c.queue); i++ {
		if i != 0 {
			select {
			case <-j.ctx.Done():
				return j.ctx.Err()
			case <-time.After(c.interval):
			}
		}
		item := c.queue[i]
		if c.saved[item.address.String()] != nil {
			continue
		}
		if err := c.captureResource(item); err != nil {
			if i == 0 {
				return fmt.Errorf("无法保存站点入口: %w", err)
			}
			c.skipped++
		}
		j.mu.Lock()
		j.siteProgress = SiteProgress{Files: len(c.files), Skipped: c.skipped}
		j.torrentDone = c.bytes
		j.mu.Unlock()
	}
	for _, item := range c.files {
		if err := j.ctx.Err(); err != nil {
			return err
		}
		if err := c.rewriteResource(item); err != nil {
			return err
		}
	}
	if err := j.ctx.Err(); err != nil {
		return err
	}
	target := filepath.Join(j.dir, sanitizeFileName(entry.Hostname())+"-offline-"+j.ID)
	if err := os.Rename(stage, target); err != nil {
		return err
	}
	now := time.Now()
	j.mu.Lock()
	j.path, j.fileName = filepath.Join(target, "index.html"), filepath.Base(target)
	j.totalSize, j.status, j.completedAt, j.updatedAt = c.bytes, StatusCompleted, &now, now
	j.finalURL, j.contentType = front.address.String(), "text/html"
	j.mu.Unlock()
	j.saveState()
	return nil
}

func (c *siteCapture) request(address *url.URL) (*http.Response, error) {
	req, err := newRequest(c.job.ctx, http.MethodGet, address.String())
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", siteAgent+"/1.0")
	return c.client.Do(req)
}

func (c *siteCapture) loadRobots(entry *url.URL) error {
	location := entry.ResolveReference(&url.URL{Path: "/robots.txt"})
	res, err := c.request(location)
	if err != nil {
		return fmt.Errorf("读取 robots.txt: %w", err)
	}
	defer res.Body.Close()
	data, err := io.ReadAll(io.LimitReader(res.Body, 512<<10))
	if err != nil {
		return err
	}
	robots, err := robotstxt.FromStatusAndBytes(res.StatusCode, data)
	if err != nil {
		return err
	}
	// TestAgent also handles the allow/disallow-all rules for an absent or
	// temporarily unavailable robots.txt. FindGroup handles per-URL rules.
	if !robots.TestAgent(entry.RequestURI(), siteAgent) {
		return errors.New("robots.txt 禁止采集此入口")
	}
	c.group = robots.FindGroup(siteAgent)
	c.interval = max(c.interval, c.group.CrawlDelay)
	return nil
}

func (c *siteCapture) enqueue(base *url.URL, raw string, depth int, page bool) {
	if len(c.queue) >= c.options.MaxFiles || (page && depth > c.options.Depth) {
		return
	}
	address, _ := c.resolve(base, raw)
	if address == nil || c.seen[address.String()] || !c.group.Test(address.RequestURI()) {
		return
	}
	c.seen[address.String()] = true
	c.queue = append(c.queue, &siteResource{address: address, depth: depth})
}

func (c *siteCapture) resolve(base *url.URL, raw string) (*url.URL, string) {
	link, err := base.Parse(strings.TrimSpace(raw))
	if err != nil || link.User != nil || config.Origin(link) != c.origin || len(link.String()) > 8192 {
		return nil, ""
	}
	return canonicalSiteURL(link), link.EscapedFragment()
}

func (c *siteCapture) captureResource(item *siteResource) error {
	res, err := c.request(item.address)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return httpStatusError{"GET", res.StatusCode}
	}
	limit := min(int64(maxResourceBytes), maxSiteBytes-c.fetched)
	if limit <= 0 || res.ContentLength > limit {
		return errors.New("站点镜像超过大小上限")
	}
	data, err := c.readResource(res.Body, limit)
	if err != nil {
		return err
	}
	item.header = res.Header.Get("Content-Type")
	item.mediaType, _, _ = mime.ParseMediaType(item.header)
	if item.mediaType == "" || item.mediaType == "application/octet-stream" {
		item.mediaType, _, _ = mime.ParseMediaType(http.DetectContentType(data))
	}
	ext := siteExtension(item.mediaType)
	if ext == "" {
		return errors.New("不支持离线保存此资源类型")
	}
	if item.name == "index.html" && ext != ".html" {
		return errors.New("入口须为 HTML 页面")
	}
	initial := item.address.String()
	item.address = canonicalSiteURL(res.Request.URL)
	key := item.address.String()
	if saved := c.saved[key]; saved != nil && item.name != "index.html" {
		c.saved[initial] = saved
		return nil
	}
	if item.name == "" {
		digest := sha256.Sum256([]byte(key))
		item.name = fmt.Sprintf("%x%s", digest[:12], ext)
	}
	if err := os.WriteFile(filepath.Join(c.stage, item.name), data, 0o644); err != nil {
		return err
	}
	c.saved[initial], c.saved[key] = item, item
	c.files = append(c.files, item)
	c.bytes += int64(len(data))
	c.processLinks(item, data, false)
	return nil
}

func (c *siteCapture) readResource(r io.Reader, limit int64) ([]byte, error) {
	reader := io.LimitReader(r, limit+1)
	buffer := bufPool.Get().(*[]byte)
	defer bufPool.Put(buffer)
	var data []byte
	for {
		n, err := reader.Read(*buffer)
		if n > 0 {
			c.fetched += int64(n)
			data = append(data, (*buffer)[:n]...)
			if int64(len(data)) > limit {
				return nil, errors.New("站点镜像超过大小上限")
			}
			if err := c.job.mgr.limiter.Wait(c.job.ctx, n); err != nil {
				return nil, err
			}
			if site := c.job.mgr.siteLimiter(c.origin); site != nil {
				if err := site.Wait(c.job.ctx, n); err != nil {
					return nil, err
				}
			}
		}
		if err == io.EOF {
			return data, nil
		}
		if err != nil {
			return nil, err
		}
	}
}

func siteExtension(content string) string {
	switch content {
	case "text/html", "application/xhtml+xml":
		return ".html"
	case "text/css":
		return ".css"
	case "image/png":
		return ".png"
	case "image/jpeg":
		return ".jpg"
	case "image/gif":
		return ".gif"
	case "image/webp":
		return ".webp"
	case "image/avif":
		return ".avif"
	case "image/x-icon", "image/vnd.microsoft.icon":
		return ".ico"
	case "font/woff":
		return ".woff"
	case "font/woff2":
		return ".woff2"
	case "font/ttf":
		return ".ttf"
	case "video/mp4":
		return ".mp4"
	case "video/webm":
		return ".webm"
	case "audio/mpeg":
		return ".mp3"
	case "audio/ogg":
		return ".ogg"
	case "application/pdf":
		return ".pdf"
	default:
		return ""
	}
}

func (c *siteCapture) rewriteResource(item *siteResource) error {
	ext := filepath.Ext(item.name)
	if ext != ".html" && ext != ".css" {
		return nil
	}
	file := filepath.Join(c.stage, item.name)
	data, err := os.ReadFile(file)
	if err != nil {
		return err
	}
	return os.WriteFile(file, c.processLinks(item, data, true), 0o644)
}
