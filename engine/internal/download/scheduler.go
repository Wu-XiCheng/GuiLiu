package download

import (
	"sync"
	"time"

	"guiliu/engine/internal/config"
)

// scheduler decides which queued job may hit the network next. It replaces a
// plain semaphore so that a high-priority job jumps ahead of older low-priority
// ones, and so that raising the concurrency cap starts work immediately.
type scheduler struct {
	mu      sync.Mutex
	limit   int
	blocked bool
	closed  bool
	window  config.QueueWindow
	queues  map[string]config.DownloadQueue
	running map[*Job]string
	waiting []*Job
}

func newScheduler() *scheduler {
	return &scheduler{blocked: true, running: make(map[*Job]string)}
}

// enqueue adds a job to the waiting set and starts whatever fits.
func (s *scheduler) enqueue(j *Job) {
	s.mu.Lock()
	s.waiting = append(s.waiting, j)
	s.mu.Unlock()
	s.dispatch()
}

// setPolicy updates the dispatch window and concurrency cap together.
func (s *scheduler) setPolicy(settings config.Settings) {
	queues := make(map[string]config.DownloadQueue, len(settings.DownloadQueues))
	for _, queue := range settings.DownloadQueues {
		queues[queue.ID] = queue
	}
	s.mu.Lock()
	s.limit = max(1, settings.MaxConcurrent)
	s.blocked = settings.QueuePaused
	s.window = settings.QueueWindow
	s.queues = queues
	s.mu.Unlock()
	s.dispatch()
}

// queueLocked also handles tasks retained from a deleted queue.
func (s *scheduler) queueLocked(id string) config.DownloadQueue {
	if queue, ok := s.queues[id]; ok {
		return queue
	}
	return s.queues[config.DefaultQueueID]
}

func (s *scheduler) close() {
	s.mu.Lock()
	s.closed = true
	s.mu.Unlock()
}

// kick re-runs dispatch in the background. Jobs paused or cancelled while
// queued are dropped there, which also releases anyone waiting on their done
// channel.
func (s *scheduler) kick() {
	go s.dispatch()
}

// dispatch starts waiting jobs until the cap is reached. Jobs that were paused
// or cancelled while queued are dropped instead of consuming a slot.
func (s *scheduler) dispatch() {
	for {
		s.mu.Lock()
		// Release paused/cancelled tasks even when the queue is blocked or full.
		waiting := s.waiting[:0]
		for _, job := range s.waiting {
			if job.stopped() {
				job.closeDone()
			} else {
				waiting = append(waiting, job)
			}
		}
		clear(s.waiting[len(waiting):])
		s.waiting = waiting
		now := time.Now()
		if s.closed || s.blocked || !s.window.Allows(now) || len(s.running) >= s.limit || len(s.waiting) == 0 {
			s.mu.Unlock()
			return
		}
		running := make(map[string]int, len(s.running))
		for _, id := range s.running {
			running[s.queueLocked(id).ID]++
		}
		choice, rank, seq, queueID := -1, 0, int64(0), ""
		for index, job := range s.waiting {
			if _, active := s.running[job]; active {
				continue
			}
			candidate, ready, id := job.dispatchInfo(now)
			queue := s.queueLocked(id)
			if !ready || queue.Paused || !queue.Window.Allows(now) ||
				(queue.MaxConcurrent > 0 && running[queue.ID] >= queue.MaxConcurrent) {
				continue
			}
			position := job.queueSeq.Load()
			if choice < 0 || candidate < rank || (candidate == rank && (position < seq || (position == seq && job.createdAt.Before(s.waiting[choice].createdAt)))) {
				choice, rank, seq, queueID = index, candidate, position, id
			}
		}
		if choice < 0 {
			s.mu.Unlock()
			return
		}
		j := s.waiting[choice]
		copy(s.waiting[choice:], s.waiting[choice+1:])
		s.waiting[len(s.waiting)-1] = nil
		s.waiting = s.waiting[:len(s.waiting)-1]
		s.running[j] = queueID
		s.mu.Unlock()
		go func() {
			j.execute()
			s.mu.Lock()
			delete(s.running, j)
			j.closeDone()
			s.mu.Unlock()
			s.dispatch()
		}()
	}
}

// priorityRank orders the labels; lower runs first.
func priorityRank(p string) int {
	switch p {
	case PriorityHigh:
		return 0
	case PriorityLow:
		return 2
	default:
		return 1
	}
}
