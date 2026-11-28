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
	running int
	waiting []*Job
}

func newScheduler(limit int) *scheduler {
	if limit < 1 {
		limit = 1
	}
	return &scheduler{limit: limit}
}

// enqueue adds a job to the waiting set and starts whatever fits.
func (s *scheduler) enqueue(j *Job) {
	s.mu.Lock()
	s.waiting = append(s.waiting, j)
	s.mu.Unlock()
	s.dispatch()
}

// setPolicy updates the dispatch window and concurrency cap together.
func (s *scheduler) setPolicy(n int, blocked bool, window config.QueueWindow) {
	if n < 1 {
		n = 1
	}
	s.mu.Lock()
	s.limit = n
	s.blocked = blocked
	s.window = window
	s.mu.Unlock()
	s.dispatch()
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
		if s.closed || s.blocked || !s.window.Allows(now) || s.running >= s.limit || len(s.waiting) == 0 {
			s.mu.Unlock()
			return
		}
		choice, rank, seq := -1, 0, int64(0)
		for index, job := range s.waiting {
			candidate, ready := job.readyRank(now)
			position := job.queueSeq.Load()
			if ready && (choice < 0 || candidate < rank || (candidate == rank && (position < seq || (position == seq && job.createdAt.Before(s.waiting[choice].createdAt))))) {
				choice, rank, seq = index, candidate, position
			}
		}
		if choice < 0 {
			s.mu.Unlock()
			return
		}
		j := s.waiting[choice]
		s.waiting = append(s.waiting[:choice], s.waiting[choice+1:]...)
		s.running++
		s.mu.Unlock()
		go func() {
			j.execute()
			s.mu.Lock()
			s.running--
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
