package download

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"time"
)

func hashFile(ctx context.Context, path string) (string, error) {
	before, err := os.Lstat(path)
	if err != nil {
		return "", err
	}
	if !before.Mode().IsRegular() {
		return "", errors.New("请选择普通文件")
	}
	file, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer file.Close()
	opened, err := file.Stat()
	if err != nil || !opened.Mode().IsRegular() || !os.SameFile(before, opened) {
		return "", errors.New("读取前文件已变化")
	}
	sum := sha256.New()
	n, err := io.Copy(sum, checksumReader{ctx, file})
	if err != nil {
		return "", err
	}
	after, err := os.Lstat(path)
	if err != nil || !os.SameFile(opened, after) || after.Size() != n || !after.ModTime().Equal(opened.ModTime()) {
		return "", errors.New("校验期间文件已变化")
	}
	return hex.EncodeToString(sum.Sum(nil)), nil
}

type fileRecord struct {
	path, fingerprint string
	size              int64
	updated           time.Time
}

func (j *Job) fileRecord() (fileRecord, error) {
	j.mu.RLock()
	defer j.mu.RUnlock()
	if (j.kind == KindTorrent || j.kind == KindSite) || j.completedAt == nil || j.path == "" || j.totalSize < 0 ||
		(j.status != StatusCompleted && j.status != StatusError) {
		return fileRecord{}, errors.New("只有已完成的单文件记录可以找回")
	}
	return fileRecord{j.path, j.fingerprint, j.totalSize, j.updatedAt}, nil
}

func (m *Manager) IndexFile(ctx context.Context, id string) (JobView, error) {
	j, ok := m.job(id)
	if !ok {
		return JobView{}, errors.New("任务不存在")
	}
	record, err := j.fileRecord()
	if err != nil {
		return JobView{}, err
	}
	if record.fingerprint != "" {
		return j.view(), nil
	}
	info, err := os.Lstat(record.path)
	if err != nil || !info.Mode().IsRegular() || info.Size() != record.size {
		return JobView{}, errors.New("原文件已缺失或大小已变化，无法登记指纹")
	}
	fingerprint, err := hashFile(ctx, record.path)
	if err != nil {
		return JobView{}, err
	}
	j.mu.Lock()
	if j.status != StatusCompleted || j.path != record.path || !j.updatedAt.Equal(record.updated) {
		j.mu.Unlock()
		return JobView{}, errors.New("记录已变更，请重试")
	}
	j.fingerprint = fingerprint
	j.updatedAt = time.Now()
	j.mu.Unlock()
	j.saveState()
	m.notify()
	return j.view(), nil
}

type FileSearch struct {
	Matches []string `json:"matches"`
	Scanned int      `json:"scanned"`
	Limited bool     `json:"limited"`
}

var searchLimit = errors.New("file search limit")

func (m *Manager) LocateFile(ctx context.Context, id, dir string) (FileSearch, error) {
	j, ok := m.job(id)
	if !ok {
		return FileSearch{}, errors.New("任务不存在")
	}
	record, err := j.fileRecord()
	if err != nil {
		return FileSearch{}, err
	}
	if !validChecksum(record.fingerprint) {
		return FileSearch{}, errors.New("这条记录没有文件指纹，无法验证已移动的文件")
	}
	if !filepath.IsAbs(dir) {
		return FileSearch{}, errors.New("请选择搜索目录")
	}
	dir = filepath.Clean(dir)
	info, err := os.Stat(dir)
	if err != nil || !info.IsDir() {
		return FileSearch{}, errors.New("搜索目录不可用")
	}
	// Follow an explicitly chosen root if it is a junction, leaving child links out of the search.
	dir, err = filepath.EvalSymlinks(dir)
	if err != nil {
		return FileSearch{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	out := FileSearch{Matches: []string{}}
	var hashedBytes int64
	err = filepath.WalkDir(dir, func(path string, entry fs.DirEntry, walkErr error) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if walkErr != nil {
			if path == dir {
				return walkErr
			}
			out.Limited = true
			return nil
		}
		out.Scanned++
		if out.Scanned > 50000 || len(out.Matches) >= 12 {
			return searchLimit
		}
		if !entry.Type().IsRegular() {
			return nil
		}
		info, err := entry.Info()
		if err != nil || info.Size() != record.size {
			return nil
		}
		// Allow at least one candidate even for a large video or disk image.
		limit := max(int64(32<<30), record.size)
		if hashedBytes > limit-record.size {
			return searchLimit
		}
		hashedBytes += record.size
		hash, err := hashFile(ctx, path)
		if err != nil {
			out.Limited = true
		} else if hash == record.fingerprint {
			out.Matches = append(out.Matches, path)
		}
		return nil
	})
	if errors.Is(err, searchLimit) || errors.Is(err, context.DeadlineExceeded) {
		out.Limited = true
		err = nil
	}
	return out, err
}

func (m *Manager) RelinkFile(ctx context.Context, id, path string) (JobView, error) {
	j, ok := m.job(id)
	if !ok {
		return JobView{}, errors.New("任务不存在")
	}
	record, err := j.fileRecord()
	if err != nil {
		return JobView{}, err
	}
	if !filepath.IsAbs(path) || !validChecksum(record.fingerprint) {
		return JobView{}, errors.New("新位置或下载记录的文件指纹无效")
	}
	path = filepath.Clean(path)
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() != record.size {
		return JobView{}, errors.New("新位置的文件大小不匹配")
	}
	fingerprint, err := hashFile(ctx, path)
	if err != nil {
		return JobView{}, fmt.Errorf("无法验证新文件：%w", err)
	}
	if fingerprint != record.fingerprint {
		return JobView{}, errors.New("新位置的文件 SHA-256 与原记录不匹配")
	}
	j.mu.Lock()
	if j.path != record.path || !j.updatedAt.Equal(record.updated) ||
		(j.status != StatusError && j.status != StatusCompleted) {
		j.mu.Unlock()
		return JobView{}, errors.New("记录已变更，请重新查找")
	}
	j.path, j.dir, j.fileName = path, filepath.Dir(path), filepath.Base(path)
	j.status, j.errMsg, j.issue = StatusCompleted, "", ""
	j.updatedAt = time.Now()
	j.mu.Unlock()
	j.saveState()
	m.notify()
	return j.view(), nil
}
