package download

import (
	"errors"
	"time"
)

var (
	ErrQueueNotFound    = errors.New("队列不存在")
	ErrQueueJobNotFound = errors.New("任务不存在")
	ErrQueueJobActive   = errors.New("请先暂停任务，再移动队列")
	ErrQueueJobCanceled = errors.New("已取消的任务无法移动队列")
)

// MoveToQueue appends an idle or waiting task to its destination queue.
func (m *Manager) MoveToQueue(id, queueID string) (JobView, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	j, ok := m.jobs[id]
	if !ok {
		return JobView{}, ErrQueueJobNotFound
	}
	if err := m.moveToQueue(j, queueID); err != nil {
		return JobView{}, err
	}
	m.sched.kick()
	m.notify()
	return j.view(), nil
}

func (m *Manager) moveToQueue(j *Job, queueID string) error {
	m.sched.mu.Lock()
	defer m.sched.mu.Unlock()
	if _, ok := m.sched.queues[queueID]; !ok {
		return ErrQueueNotFound
	}
	j.saveMu.Lock()
	defer j.saveMu.Unlock()
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.status == StatusCanceled {
		return ErrQueueJobCanceled
	}
	if m.sched.queueLocked(j.queueID).ID == queueID {
		return nil
	}
	if _, active := m.sched.running[j]; active || j.status == StatusDownloading {
		return ErrQueueJobActive
	}
	state := j.persistedLocked()
	state.QueueID = queueID
	state.QueueSeq = m.nextQueueSeq()
	state.UpdatedAt = time.Now()
	if err := j.writeState(state); err != nil {
		return err
	}
	j.queueID = state.QueueID
	j.queueSeq.Store(state.QueueSeq)
	j.updatedAt = state.UpdatedAt
	return nil
}
