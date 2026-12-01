package download

import (
	"bytes"
	"context"
	"errors"
	"os"
	"sync"
	"time"

	"github.com/anacrolix/torrent"
)

type seedManager struct {
	mu      sync.Mutex
	closing bool
	active  map[*torrent.Torrent]*Job
	workers sync.WaitGroup
}

type SeedView struct {
	Enabled  bool   `json:"enabled"`
	Active   bool   `json:"active"`
	Uploaded int64  `json:"uploaded"`
	Error    string `json:"error,omitempty"`
}

func (m *Manager) SetTorrentSeeding(id string, enabled bool) (JobView, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	job := m.jobs[id]
	if job == nil {
		return JobView{}, errors.New("任务不存在")
	}
	if err := m.changeSeeding(job, enabled); err != nil {
		return JobView{}, err
	}
	job.saveState()
	m.notify()
	return job.view(), nil
}

func (m *Manager) changeSeeding(j *Job, enabled bool) error {
	m.seeds.mu.Lock()
	defer m.seeds.mu.Unlock()
	if m.seeds.closing {
		return errors.New("引擎正在退出")
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.kind != KindTorrent || j.status != StatusCompleted {
		return errors.New("仅能为已完成的 BT 任务做种")
	}
	if !enabled {
		j.seed.Enabled = false
		j.seed.Error = ""
		j.stopSeedingLocked()
		return nil
	}
	if j.seedCancel != nil {
		if !j.seed.Enabled {
			return errors.New("做种正在停止，请稍后重试")
		}
		return nil
	}
	j.seed.Enabled, j.seed.Error = true, ""
	ctx, cancel := context.WithCancel(context.Background())
	j.seedContext, j.seedCancel = ctx, cancel
	m.seeds.workers.Go(func() { m.runSeeder(ctx, j) })
	m.CancelPower()
	return nil
}

func (j *Job) stopSeedingLocked() {
	if j.seedCancel != nil {
		j.seedCancel()
	}
	j.seed.Active = false
}

func (m *Manager) runSeeder(ctx context.Context, j *Job) {
	err := m.seedTorrent(ctx, j)
	j.mu.Lock()
	if j.seedContext == ctx {
		j.stopSeedingLocked()
		j.seedCancel, j.seedContext = nil, nil
		if err != nil && !errors.Is(err, context.Canceled) {
			j.seed.Enabled, j.seed.Error = false, err.Error()
		}
	}
	j.mu.Unlock()
	m.mu.RLock()
	if m.jobs[j.ID] == j {
		j.saveState()
	}
	m.mu.RUnlock()
	m.notify()
}

func (m *Manager) seedTorrent(ctx context.Context, j *Job) error {
	j.mu.RLock()
	dir, file, seedPath := j.dir, j.path, j.seedPath
	j.mu.RUnlock()
	if !samePath(dir, m.torrents.DataDir()) {
		return errors.New("请将 BT 下载目录切换到此任务原来的目录")
	}
	if _, err := os.Stat(file); err != nil {
		return errors.New("做种文件已移动或无法读取")
	}
	t, err := j.openTorrent()
	if err != nil {
		return err
	}
	m.seeds.mu.Lock()
	if owner := m.seeds.active[t]; owner != nil {
		m.seeds.mu.Unlock()
		return errors.New("同一个种子已有做种任务")
	}
	m.seeds.active[t] = j
	m.seeds.mu.Unlock()
	defer func() {
		m.seeds.mu.Lock()
		t.DisallowDataUpload()
		delete(m.seeds.active, t)
		m.seeds.mu.Unlock()
	}()

	wait, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	select {
	case <-wait.Done():
		return wait.Err()
	case <-t.GotInfo():
	}
	if seedPath == "" {
		meta := t.Metainfo()
		var raw bytes.Buffer
		if err := meta.Write(&raw); err != nil {
			return err
		}
		saved, err := m.torrents.StoreSeed(t.Name(), raw.Bytes())
		if err != nil {
			return err
		}
		j.mu.Lock()
		j.seedPath = saved
		j.mu.Unlock()
	}
	if err := t.VerifyDataContext(ctx); err != nil {
		return err
	}
	if !t.Complete().Bool() && t.BytesCompleted() == 0 {
		return errors.New("没有可校验并上传的分片")
	}

	j.mu.Lock()
	if j.seedContext != ctx || ctx.Err() != nil {
		j.mu.Unlock()
		return context.Canceled
	}
	j.seed.Active = true
	previous := j.seed.Uploaded
	j.mu.Unlock()
	stats := t.Stats()
	started := stats.BytesWrittenData.Int64()
	t.AllowDataUpload()
	m.notify()
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-t.Closed():
			return errors.New("种子连接已关闭")
		case <-ticker.C:
			stats := t.Stats()
			j.mu.Lock()
			if j.seedContext == ctx {
				j.seed.Uploaded = previous + max(0, stats.BytesWrittenData.Int64()-started)
				j.peers = stats.ActivePeers
			}
			j.mu.Unlock()
			m.notify()
		}
	}
}

func (m *Manager) restoreSeeds() {
	for _, job := range m.jobs {
		job.mu.RLock()
		restore := job.kind == KindTorrent && job.status == StatusCompleted && job.seed.Enabled
		job.mu.RUnlock()
		if restore {
			_ = m.changeSeeding(job, true)
		}
	}
}

func (m *Manager) stopSeeds() {
	m.seeds.mu.Lock()
	m.seeds.closing = true
	m.seeds.mu.Unlock()
	m.mu.RLock()
	for _, j := range m.jobs {
		j.mu.Lock()
		j.stopSeedingLocked()
		j.mu.Unlock()
	}
	m.mu.RUnlock()
	m.seeds.workers.Wait()
}
