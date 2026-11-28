package download

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

type MediaTools struct {
	YTDLP     string `json:"ytDlp"`
	FFmpeg    string `json:"ffmpeg"`
	JSRuntime string `json:"jsRuntime"`
}

func toolPath(name string) string {
	if base := os.Getenv("LOCALAPPDATA"); base != "" {
		file := filepath.Join(base, "GuiLiuMedia", "bin", name+".exe")
		if stat, err := os.Stat(file); err == nil && filepath.IsAbs(file) && stat.Mode().IsRegular() {
			return file
		}
	}
	path, err := exec.LookPath(name)
	if err != nil || !filepath.IsAbs(path) {
		return ""
	}
	return path
}

var vimeoWatch = regexp.MustCompile(`(?:^|/)\d+/?$`)

func CurrentMediaTools() MediaTools {
	return MediaTools{YTDLP: toolPath("yt-dlp"), FFmpeg: toolPath("ffmpeg"), JSRuntime: mediaRuntime()}
}

func mediaRuntime() string {
	for _, name := range []string{"deno", "node"} {
		if path := toolPath(name); path != "" {
			return name + ":" + path
		}
	}
	return ""
}

// MediaURL recognizes supported watch pages and manifest links. Discovery can
// also explicitly identify extensionless manifests based on the HTTP response.
func MediaURL(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil {
		return false
	}
	path := strings.ToLower(u.Path)
	switch strings.ToLower(u.Hostname()) {
	case "youtube.com", "www.youtube.com", "m.youtube.com", "music.youtube.com":
		return (path == "/watch" && u.Query().Get("v") != "") || strings.HasPrefix(path, "/shorts/") || strings.HasPrefix(path, "/embed/") || strings.HasPrefix(path, "/live/")
	case "youtu.be", "b23.tv":
		return len(strings.Trim(path, "/")) > 0
	case "youtube-nocookie.com", "www.youtube-nocookie.com":
		return strings.HasPrefix(path, "/embed/")
	case "bilibili.com", "www.bilibili.com", "m.bilibili.com", "player.bilibili.com":
		return strings.HasPrefix(path, "/video/") || strings.HasPrefix(path, "/bangumi/play/") || path == "/player.html"
	case "vimeo.com", "www.vimeo.com", "player.vimeo.com":
		return vimeoWatch.MatchString(path)
	case "www.dailymotion.com", "dailymotion.com":
		return strings.HasPrefix(path, "/video/") || strings.HasPrefix(path, "/embed/video/")
	case "dai.ly":
		return len(strings.Trim(path, "/")) > 0
	}
	return strings.HasSuffix(path, ".m3u8") || strings.HasSuffix(path, ".m3u") || strings.HasSuffix(path, ".mpd")
}

func (m *Manager) CreateMedia(raw, dir, name, priority string, plan Plan) (JobView, error) {
	raw = strings.TrimSpace(raw)
	u, err := url.Parse(raw)
	if err != nil || len(raw) > 8192 || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || u.User != nil {
		return JobView{}, errors.New("媒体任务需要有效的 HTTP(S) 地址")
	}
	tools := CurrentMediaTools()
	if tools.YTDLP == "" || tools.FFmpeg == "" {
		return JobView{}, errors.New("媒体下载需要 yt-dlp 和 FFmpeg，请在「设置 → 媒体下载」检查工具")
	}
	dir, automatic, err := m.transferDirectory(dir)
	if err != nil {
		return JobView{}, err
	}
	j := newJob(m, raw, dir, strings.TrimSpace(name), 0)
	j.kind, j.dirAuto, j.priority = KindMedia, automatic, normalizePriority(priority)
	return m.addPlanned(j, plan), nil
}

func (j *Job) mediaWorkDir() string {
	sum := sha256.Sum256([]byte(j.ID))
	return filepath.Join(j.dir, fmt.Sprintf(".guiliu-media-%x", sum[:12]))
}

func (j *Job) executeMedia() {
	tools := CurrentMediaTools()
	if tools.YTDLP == "" || tools.FFmpeg == "" {
		j.fail(errors.New("找不到 yt-dlp 或 FFmpeg"))
		return
	}
	j.mu.Lock()
	if j.dirAuto && !j.dirSorted {
		if sub := j.mgr.categorySubdir("video.mp4"); sub != "" {
			j.dir = filepath.Join(j.dir, sub)
		}
		j.dirSorted = true
	}
	dir, name := j.dir, j.fileName
	work := j.mediaWorkDir()
	j.mu.Unlock()
	if err := os.MkdirAll(work, 0o700); err != nil {
		j.fail(err)
		return
	}
	if st, err := os.Lstat(work); err != nil || !st.IsDir() || st.Mode()&os.ModeSymlink != 0 {
		j.fail(errors.New("媒体临时目录无效"))
		return
	}
	j.setStatus(StatusDownloading)
	args := []string{"--ignore-config", "--no-plugin-dirs", "--no-playlist", "--playlist-items", "1", "--no-cache-dir", "--no-simulate", "--windows-filenames", "--encoding", "utf-8",
		"--newline", "--progress", "--progress-template", "download:GL_BYTES %(progress.downloaded_bytes)s",
		"--print", "after_move:GL_FILE %(filepath)j", "--abort-on-unavailable-fragments", "--concurrent-fragments", "4",
		"--match-filters", "!is_live", "--socket-timeout", "20", "--ffmpeg-location", tools.FFmpeg,
		"--merge-output-format", "mp4/mkv", "-o", "%(title).120B [%(id)s].%(ext)s"}
	if tools.JSRuntime != "" {
		args = append(args, "--no-js-runtimes", "--js-runtimes", tools.JSRuntime)
	}
	if proxy := j.mgr.settings.Get().Proxy; proxy != "" {
		args = append(args, "--proxy", proxy)
	}
	if limit := j.mgr.settings.Get().SpeedLimitKBps; limit > 0 {
		args = append(args, "--limit-rate", strconv.Itoa(limit)+"K")
	}
	args = append(args, "--", j.URL)
	cmd := exec.CommandContext(j.ctx, tools.YTDLP, args...)
	cmd.Dir = work
	cmd.WaitDelay = 3 * time.Second
	output := &mediaOutput{job: j}
	cmd.Stdout, cmd.Stderr = output, output
	err := runMediaCommand(j.ctx, cmd)
	if j.ctx.Err() != nil {
		return
	}
	if err != nil {
		if output.failure != "" {
			err = errors.New(output.failure)
		}
		j.fail(fmt.Errorf("媒体下载失败：%w", err))
		return
	}
	file, err := mediaResult(work, output.file)
	if err != nil {
		j.fail(err)
		return
	}
	st, err := os.Stat(file)
	if err != nil || st.Size() == 0 {
		j.fail(errors.New("媒体工具没有生成有效文件"))
		return
	}
	ext := filepath.Ext(file)
	if name == "" {
		name = filepath.Base(file)
	} else if !strings.EqualFold(filepath.Ext(name), ext) {
		name += ext
	}
	path, err := publishMedia(file, dir, sanitizeFileName(name))
	if err != nil {
		j.fail(err)
		return
	}
	j.mu.Lock()
	j.fileName, j.path, j.totalSize, j.torrentDone = filepath.Base(path), path, st.Size(), st.Size()
	j.contentType = "video/" + strings.TrimPrefix(ext, ".")
	j.mu.Unlock()
	_ = os.RemoveAll(work)
	j.finish()
}

func mediaResult(work, output string) (string, error) {
	if output == "" {
		return "", errors.New("媒体工具未返回已完成的文件")
	}
	if !filepath.IsAbs(output) {
		output = filepath.Join(work, output)
	}
	rel, err := filepath.Rel(work, output)
	if err != nil || rel != filepath.Base(rel) || rel == "." || rel == ".." {
		return "", errors.New("媒体输出路径无效")
	}
	file := filepath.Join(work, rel)
	st, err := os.Lstat(file)
	if err != nil || !st.Mode().IsRegular() {
		return "", errors.New("媒体输出文件无效")
	}
	return file, nil
}

func publishMedia(file, dir, name string) (string, error) {
	for range 10 {
		path := uniquePath(dir, name)
		placeholder, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
		if errors.Is(err, os.ErrExist) {
			continue
		}
		if err != nil {
			return "", err
		}
		_ = placeholder.Close()
		if err := os.Rename(file, path); err != nil {
			_ = os.Remove(path)
			return "", err
		}
		return path, nil
	}
	return "", errors.New("无法分配媒体文件名")
}

type mediaOutput struct {
	job              *Job
	pending          string
	file             string
	failure          string
	lastBytes, bytes int64
}

func (o *mediaOutput) Write(chunk []byte) (int, error) {
	o.pending += string(chunk)
	for {
		line, rest, ok := strings.Cut(o.pending, "\n")
		if !ok {
			break
		}
		o.pending = rest
		line = strings.TrimSpace(line)
		switch {
		case strings.HasPrefix(line, "GL_FILE "):
			_ = json.Unmarshal([]byte(strings.TrimPrefix(line, "GL_FILE ")), &o.file)
		case strings.HasPrefix(line, "GL_BYTES "):
			n, err := strconv.ParseInt(strings.TrimSpace(strings.TrimPrefix(line, "GL_BYTES ")), 10, 64)
			if err != nil || n < 0 {
				continue
			}
			if n < o.lastBytes {
				o.lastBytes = 0
			}
			o.bytes += n - o.lastBytes
			o.lastBytes = n
			o.job.mu.Lock()
			o.job.torrentDone, o.job.updatedAt = o.bytes, time.Now()
			o.job.mu.Unlock()
			o.job.speed.observe(o.bytes, time.Now())
		case strings.HasPrefix(line, "ERROR:"):
			msg := []rune(strings.TrimSpace(strings.TrimPrefix(line, "ERROR:")))
			o.failure = string(msg[:min(len(msg), 350)])
		}
	}
	if len(o.pending) > 8192 {
		o.pending = ""
	}
	return len(chunk), nil
}
