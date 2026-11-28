package download

import (
	"bytes"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/anacrolix/torrent"
	"github.com/anacrolix/torrent/metainfo"
)

const maxTorrentFiles = 20000

func TorrentSeedFiles(data []byte) ([]TorrentFile, error) {
	meta, err := metainfo.Load(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("读取种子：%w", err)
	}
	info, err := meta.UnmarshalInfo()
	if err != nil {
		return nil, fmt.Errorf("读取种子文件清单：%w", err)
	}
	var files []TorrentFile
	for item := range info.UpvertedFilesIter() {
		if len(files) == maxTorrentFiles {
			return nil, errors.New("种子文件过多，无法显示可选清单")
		}
		files = append(files, TorrentFile{Index: len(files), Name: item.DisplayPath(&info), Size: item.Length})
	}
	return files, nil
}

// Nil in job state means all files, which is also the default for older jobs.
func validateSelection(indices []int, count int) ([]int, error) {
	if len(indices) == 0 || len(indices) > maxTorrentFiles || count == 0 {
		return nil, errors.New("请至少选择一个文件")
	}
	indices = slices.Clone(indices)
	slices.Sort(indices)
	indices = slices.Compact(indices)
	if indices[0] < 0 || indices[len(indices)-1] >= count {
		return nil, errors.New("文件清单已变更，请重新选择")
	}
	if len(indices) == count {
		return nil, nil
	}
	return indices, nil
}

func (m *Manager) TorrentSelection(id string) ([]TorrentFile, error) {
	j, ok := m.job(id)
	if !ok {
		return nil, errors.New("任务不存在")
	}
	j.mu.RLock()
	defer j.mu.RUnlock()
	if !j.bt.AwaitingFiles {
		return nil, errors.New("任务未在等待选择文件")
	}
	return slices.Clone(j.torrentFileList), nil
}

func (m *Manager) StartTorrentSelection(id string, indices []int) (JobView, error) {
	j, ok := m.job(id)
	if !ok {
		return JobView{}, errors.New("任务不存在")
	}
	j.mu.RLock()
	done := j.done
	waiting := j.bt.AwaitingFiles
	j.mu.RUnlock()
	if !waiting {
		return JobView{}, errors.New("任务未在等待选择文件")
	}
	if done != nil {
		select {
		case <-done:
		case <-time.After(time.Second):
			return JobView{}, errors.New("正在保存文件清单，请稍后重试")
		}
	}
	j.mu.Lock()
	if j.status != StatusPaused || !j.bt.AwaitingFiles {
		j.mu.Unlock()
		return JobView{}, errors.New("任务状态已变更")
	}
	selection, err := validateSelection(indices, len(j.torrentFileList))
	if err != nil {
		j.mu.Unlock()
		return JobView{}, err
	}
	j.torrentSelection = selection
	j.selectTorrentFiles = false
	j.bt.AwaitingFiles = false
	j.torrentFileList = nil
	j.mu.Unlock()
	j.start()
	return j.view(), nil
}

func (j *Job) prepareTorrentSelection(files []*torrent.File) (indices []int, waiting bool, err error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.bt.FileCount = len(files)
	if j.selectTorrentFiles && len(files) > 1 {
		if len(files) > maxTorrentFiles {
			return nil, false, errors.New("种子文件过多，无法显示可选清单")
		}
		j.torrentFileList = make([]TorrentFile, 0, len(files))
		for i, file := range files {
			j.torrentFileList = append(j.torrentFileList, TorrentFile{Index: i, Name: file.DisplayPath(), Size: file.Length()})
		}
		j.bt.AwaitingFiles = true
		j.status = StatusPaused
		j.updatedAt = time.Now()
		return nil, true, nil
	}
	j.selectTorrentFiles = false
	if j.torrentSelection == nil {
		return nil, false, nil
	}
	indices, err = validateSelection(j.torrentSelection, len(files))
	return indices, false, err
}

func torrentSelectionProgress(files []*torrent.File) (int64, bool) {
	var bytes int64
	complete := true
	for _, file := range files {
		for _, piece := range file.State() {
			if piece.Complete && !piece.Marking && !piece.Checking {
				bytes += piece.Bytes
			} else {
				complete = false
			}
		}
	}
	return bytes, complete
}
