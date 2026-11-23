package download

import (
	"sort"
	"sync"
)

// scheduler decides which queued job may hit the network next. It replaces a
// plain semaphore so that a high-priority job jumps ahead of older low-priority
// ones, and so that raising the concurrency cap starts work immediately.
type scheduler struct {
	mu      sync.Mutex
	limit   int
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

// setLimit changes the concurrency cap; room that opens is filled at once.
func (s *scheduler) setLimit(n int) {
	if n < 1 {
		n = 1
	}
	s.mu.Lock()
	s.limit = n
	s.mu.Unlock()
	s.dispatch()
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
		if s.running >= s.limit || len(s.waiting) == 0 {
			s.mu.Unlock()
			return
		}
		sort.SliceStable(s.waiting, func(a, b int) bool {
			ra, rb := priorityRank(s.waiting[a].priority), priorityRank(s.waiting[b].priority)
			if ra != rb {
				return ra < rb
			}
			// The user can drag rows in the downloads list; that order wins over
			// creation time, which is only the tie-breaker.
			if qa, qb := s.waiting[a].queueSeq.Load(), s.waiting[b].queueSeq.Load(); qa != qb {
				return qa < qb
			}
			return s.waiting[a].createdAt.Before(s.waiting[b].createdAt)
		})
		j := s.waiting[0]
		s.waiting = s.waiting[1:]
		if j.stopped() {
			s.mu.Unlock()
			j.closeDone()
			continue
		}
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
