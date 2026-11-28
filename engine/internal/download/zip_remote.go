package download

import (
	"archive/zip"
	"compress/flate"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"
)

const (
	maxZIPMetadata = 8 << 20
	maxZIPEntries  = 4000
	maxZIPFile     = 32 << 30
)

type ZIPEntry struct {
	Index      int    `json:"index"`
	Name       string `json:"name"`
	Size       uint64 `json:"size"`
	Compressed uint64 `json:"compressed"`
}

type ZIPPreview struct {
	Entries []ZIPEntry `json:"entries"`
	Skipped int        `json:"skipped"`
	Size    int64      `json:"size"`
	Stamp   string     `json:"stamp"`
}

type zipSelection struct {
	ZIPEntry
	Stamp string `json:"stamp"`
}

type remoteZIP struct {
	ctx          context.Context
	cancel       context.CancelFunc
	client       *http.Client
	address      string
	etag         string
	lastModified string
	size         int64
	metadata     int64
	requests     int
	cacheStart   int64
	cache        []byte
}

func (r *remoteZIP) request(ctx context.Context, start, end int64) (io.ReadCloser, error) {
	req, err := newRequest(ctx, http.MethodGet, r.address)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", start, end))
	if strongETag(r.etag) {
		req.Header.Set("If-Match", r.etag)
	} else if r.lastModified != "" {
		req.Header.Set("If-Unmodified-Since", r.lastModified)
	}
	response, err := r.client.Do(req)
	if err != nil {
		return nil, err
	}
	if response.StatusCode >= 400 {
		response.Body.Close()
		return nil, httpStatusError{"ZIP Range", response.StatusCode}
	}
	value := response.Header.Get("Content-Range")
	gotStart, gotEnd, valid := parseContentRange(value)
	if response.StatusCode != http.StatusPartialContent || !valid || gotStart != start || gotEnd != end ||
		parseContentRangeTotal(value) != r.size || (response.ContentLength >= 0 && response.ContentLength != end-start+1) ||
		!sameHTTPFilePath(r.address, response.Request.URL.String()) ||
		(strongETag(r.etag) && response.Header.Get("ETag") != "" && response.Header.Get("ETag") != r.etag) ||
		(!strongETag(r.etag) && r.lastModified != "" && response.Header.Get("Last-Modified") != "" &&
			response.Header.Get("Last-Modified") != r.lastModified) {
		response.Body.Close()
		return nil, errors.New("服务器需要支持精确分段读取，且 ZIP 文件不能在读取期间变化")
	}
	return response.Body, nil
}

func (r *remoteZIP) ReadAt(buf []byte, offset int64) (int, error) {
	if len(buf) == 0 {
		return 0, nil
	}
	if offset < 0 || offset >= r.size {
		return 0, io.EOF
	}
	length := min(int64(len(buf)), r.size-offset)
	if offset < r.cacheStart || offset+length > r.cacheStart+int64(len(r.cache)) {
		readSize := min(max(length, 4096), r.size-offset)
		if r.metadata+readSize > maxZIPMetadata || r.requests >= 512 {
			return 0, errors.New("ZIP 目录超过预览读取上限")
		}
		body, err := r.request(r.ctx, offset, offset+readSize-1)
		if err != nil {
			return 0, err
		}
		data := make([]byte, readSize)
		_, err = io.ReadFull(body, data)
		body.Close()
		if err != nil {
			return 0, err
		}
		r.metadata += readSize
		r.requests++
		r.cacheStart, r.cache = offset, data
	}
	n := copy(buf, r.cache[offset-r.cacheStart:offset-r.cacheStart+length])
	if n < len(buf) {
		return n, io.EOF
	}
	return n, nil
}

func downloadURL(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && len(raw) <= 8192 && !strings.ContainsAny(raw, " \r\n\t") && u.User == nil &&
		u.Hostname() != "" && (u.Scheme == "http" || u.Scheme == "https")
}

func (m *Manager) readZIP(ctx context.Context, address string) (*remoteZIP, *zip.Reader, string, error) {
	if !downloadURL(address) {
		return nil, nil, "", errors.New("请输入 HTTP(S) ZIP 下载链接")
	}
	// The timeout bounds the central directory reads, including malicious ZIP metadata.
	ctx, cancel := context.WithTimeout(ctx, 18*time.Second)
	release := true
	defer func() {
		if release {
			cancel()
		}
	}()
	p, err := Probe(ctx, m.client, address)
	if err != nil {
		return nil, nil, "", err
	}
	if !p.Ranges || p.Size < 22 || !downloadURL(p.FinalURL) {
		return nil, nil, "", errors.New("远程 ZIP 需要服务器支持 Range 并提供文件大小")
	}
	r := &remoteZIP{ctx: ctx, cancel: cancel, client: m.client, address: p.FinalURL, size: p.Size, etag: p.ETag, lastModified: p.LastModified}
	z, err := zip.NewReader(r, r.size)
	if err != nil && !errors.Is(err, zip.ErrInsecurePath) {
		return nil, nil, "", fmt.Errorf("无法读取 ZIP 目录：%w", err)
	}
	if len(z.File) > maxZIPEntries {
		return nil, nil, "", errors.New("ZIP 目录最多支持 4000 个条目")
	}
	sum := sha256.New()
	fmt.Fprintf(sum, "%d %q %q\n", p.Size, r.etag, r.lastModified)
	for _, file := range z.File {
		fmt.Fprintf(sum, "%q %d %d %d %d %d\n", file.Name, file.CRC32, file.CompressedSize64,
			file.UncompressedSize64, file.Method, file.Flags)
	}
	release = false
	return r, z, hex.EncodeToString(sum.Sum(nil)), nil
}

func zipEntry(file *zip.File, i int) (ZIPEntry, bool) {
	name := file.Name
	if !file.Mode().IsRegular() || !filepath.IsLocal(filepath.FromSlash(name)) ||
		!validRelativeFolder(name) || !validFileComponent(path.Base(name)) ||
		file.Flags&1 != 0 || (file.Method != zip.Store && file.Method != zip.Deflate) ||
		file.UncompressedSize64 > maxZIPFile || file.CompressedSize64 > maxZIPFile ||
		(file.Method == zip.Store && file.UncompressedSize64 != file.CompressedSize64) ||
		(file.Method == zip.Deflate && file.CompressedSize64 == 0) {
		return ZIPEntry{}, false
	}
	return ZIPEntry{i, name, file.UncompressedSize64, file.CompressedSize64}, true
}

func (m *Manager) PreviewZIP(ctx context.Context, address string) (ZIPPreview, error) {
	r, z, stamp, err := m.readZIP(ctx, address)
	if err != nil {
		return ZIPPreview{}, err
	}
	defer r.cancel()
	out := ZIPPreview{Entries: []ZIPEntry{}, Size: r.size, Stamp: stamp}
	for i, file := range z.File {
		if entry, ok := zipEntry(file, i); ok {
			out.Entries = append(out.Entries, entry)
		} else if !file.FileInfo().IsDir() {
			out.Skipped++
		}
	}
	return out, nil
}

func (m *Manager) CreateZIP(ctx context.Context, address, dir, stamp string, selection []int) ([]JobView, error) {
	if len(selection) == 0 || len(selection) > 50 || !validChecksum(stamp) {
		return nil, errors.New("请选择 1–50 个 ZIP 文件条目")
	}
	r, z, current, err := m.readZIP(ctx, address)
	if err != nil {
		return nil, err
	}
	defer r.cancel()
	if current != stamp {
		return nil, errors.New("ZIP 已变化，请重新预览")
	}
	dir, _, err = m.transferDirectory(dir)
	if err != nil {
		return nil, err
	}
	if !filepath.IsAbs(dir) {
		return nil, errors.New("请选择绝对保存目录")
	}
	seen := make(map[int]bool, len(selection))
	pending := make([]*Job, 0, len(selection))
	var total uint64
	for _, i := range selection {
		if i < 0 || i >= len(z.File) || seen[i] {
			return nil, errors.New("ZIP 条目无效或重复")
		}
		seen[i] = true
		entry, ok := zipEntry(z.File[i], i)
		total += entry.Size
		if !ok || total > maxZIPFile {
			return nil, errors.New("无法提取所选条目，或所选文件解压后超过 32 GiB")
		}
		j := newJob(m, address, dir, path.Base(entry.Name), 1)
		j.kind = KindZIP
		j.dirAuto = false
		j.totalSize = int64(entry.Size)
		j.zipSelection = &zipSelection{entry, stamp}
		pending = append(pending, j)
	}
	out := make([]JobView, 0, len(pending))
	for _, j := range pending {
		out = append(out, m.addPlanned(j, Plan{}))
	}
	return out, nil
}

func (j *Job) executeZIP() {
	err := j.extractZIP()
	if err != nil && j.ctx.Err() == nil {
		j.fail(err)
	}
}

func (j *Job) extractZIP() error {
	r, z, stamp, err := j.mgr.readZIP(j.ctx, j.URL)
	if err != nil {
		return err
	}
	defer r.cancel()
	pick := j.zipSelection
	if pick == nil || stamp != pick.Stamp || pick.Index < 0 || pick.Index >= len(z.File) {
		return errors.New("ZIP 目录已变更，请重新预览")
	}
	entry := z.File[pick.Index]
	snapshot, ok := zipEntry(entry, pick.Index)
	if !ok || snapshot != pick.ZIPEntry {
		return errors.New("ZIP 条目已变更，请重新预览")
	}
	offset, err := entry.DataOffset()
	if err != nil || offset < 0 || offset > r.size || int64(snapshot.Compressed) > r.size-offset {
		return errors.New("ZIP 的压缩数据范围无效")
	}
	j.mu.Lock()
	j.finalURL = r.address
	j.segments = []Segment{{Start: 0, End: j.totalSize - 1}}
	progress := &atomic.Int64{}
	j.segDone = []*atomic.Int64{progress}
	j.mu.Unlock()
	j.setStatus(StatusDownloading)
	var source io.Reader = strings.NewReader("")
	if snapshot.Compressed > 0 {
		body, err := r.request(j.ctx, offset, offset+int64(snapshot.Compressed)-1)
		if err != nil {
			return err
		}
		defer body.Close()
		limited := io.LimitReader(body, int64(snapshot.Compressed))
		source = zipLimitedReader{j, r.address, limited}
	}
	if entry.Method == zip.Deflate {
		decoded := flate.NewReader(source)
		defer decoded.Close()
		source = decoded
	}
	if err := os.MkdirAll(j.dir, 0o755); err != nil {
		return err
	}
	root, err := os.OpenRoot(j.dir)
	if err != nil {
		return err
	}
	defer root.Close()
	temp := ".guiliu-zip-" + j.ID + ".part"
	file, err := root.OpenFile(temp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if errors.Is(err, os.ErrExist) {
		// A process interruption can leave the private destination for this task.
		// Remove the directory entry before creating a new file.
		if err = root.Remove(temp); err == nil {
			file, err = root.OpenFile(temp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
		}
	}
	if err != nil {
		return err
	}
	defer root.Remove(temp)
	defer file.Close()
	crc := crc32.NewIEEE()
	fingerprint := sha256.New()
	writer := &offsetWriter{file: file, done: progress, job: j}
	n, err := io.Copy(io.MultiWriter(writer, crc, fingerprint), io.LimitReader(checksumReader{j.ctx, source}, int64(snapshot.Size)+1))
	if err != nil {
		return err
	}
	if uint64(n) != snapshot.Size || crc.Sum32() != entry.CRC32 {
		return errors.New("ZIP 条目的大小或 CRC32 校验失败")
	}
	if err := file.Sync(); err != nil {
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	if err := j.ctx.Err(); err != nil {
		return err
	}
	destination, err := publishZIP(root, temp, path.Base(entry.Name))
	if err != nil {
		return err
	}
	j.mu.Lock()
	j.fileName, j.path = destination, filepath.Join(j.dir, destination)
	j.fingerprint = hex.EncodeToString(fingerprint.Sum(nil))
	j.mu.Unlock()
	j.finish()
	return nil
}

type zipLimitedReader struct {
	job     *Job
	address string
	io.Reader
}

func (r zipLimitedReader) Read(p []byte) (int, error) {
	n, err := r.Reader.Read(p)
	if n == 0 {
		return n, err
	}
	if wait := r.job.mgr.limiter.Wait(r.job.ctx, n); wait != nil {
		return 0, wait
	}
	if site := r.job.mgr.siteLimiter(r.address); site != nil {
		if wait := site.Wait(r.job.ctx, n); wait != nil {
			return 0, wait
		}
	}
	return n, err
}

func publishZIP(root *os.Root, temp, name string) (string, error) {
	base, ext := strings.TrimSuffix(name, path.Ext(name)), path.Ext(name)
	for i := 0; i < 1000; i++ {
		candidate := name
		if i > 0 {
			candidate = fmt.Sprintf("%s (%d)%s", base, i, ext)
		}
		err := root.Link(temp, candidate)
		if err == nil {
			return candidate, nil
		}
		if errors.Is(err, os.ErrExist) {
			continue
		}
		// FAT and some shared filesystems do not provide hard links.
		file, err := root.OpenFile(candidate, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
		if errors.Is(err, os.ErrExist) {
			continue
		}
		if err != nil {
			return "", fmt.Errorf("无法保存 ZIP 条目：%w", err)
		}
		_ = file.Close()
		if err := root.Rename(temp, candidate); err != nil {
			_ = root.Remove(candidate)
			return "", fmt.Errorf("无法保存 ZIP 条目：%w", err)
		}
		return candidate, nil
	}
	return "", errors.New("同名文件过多，请选择其他保存目录")
}
