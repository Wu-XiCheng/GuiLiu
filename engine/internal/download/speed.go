package download

import (
	"sync"
	"time"
)

// speedometer turns two byte counters into a smoothed bytes/second rate.
// It is sampled by the manager's ticker, not by every segment write, so the
// hot path stays a single atomic add.
type speedometer struct {
	mu        sync.Mutex
	lastAt    time.Time
	lastBytes int64
	rate      float64
}

func (s *speedometer) observe(total int64, now time.Time) int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.lastAt.IsZero() {
		s.lastAt = now
		s.lastBytes = total
		return int64(s.rate)
	}
	dt := now.Sub(s.lastAt).Seconds()
	if dt < 0.15 {
		return int64(s.rate)
	}
	instant := float64(total-s.lastBytes) / dt
	if s.rate == 0 {
		s.rate = instant
	} else {
		// EWMA keeps the number readable instead of jumping every tick.
		s.rate = s.rate*0.6 + instant*0.4
	}
	s.lastAt = now
	s.lastBytes = total
	if s.rate < 0 {
		s.rate = 0
	}
	return int64(s.rate)
}

// reset drops the rate to zero (paused/cancelled jobs show no speed).
func (s *speedometer) reset() {
	s.mu.Lock()
	s.rate = 0
	s.lastAt = time.Time{}
	s.lastBytes = 0
	s.mu.Unlock()
}

func (s *speedometer) current() int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return int64(s.rate)
}
