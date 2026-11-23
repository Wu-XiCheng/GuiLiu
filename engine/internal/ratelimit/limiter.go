// Package ratelimit provides one shared token bucket so every connection of
// every job draws from a single bandwidth budget.
package ratelimit

import (
	"context"
	"math"
	"sync"
	"time"
)

// Limiter is a byte-per-second token bucket. A zero rate disables it: Wait
// returns immediately and costs nothing.
type Limiter struct {
	mu     sync.Mutex
	rate   float64
	burst  float64
	tokens float64
	last   time.Time
}

// New returns an unlimited limiter.
func New() *Limiter {
	return &Limiter{last: time.Now()}
}

// SetBytesPerSec reconfigures the ceiling. n <= 0 means unlimited. The bucket
// starts empty so a fresh limit takes effect immediately rather than after a
// free burst.
func (l *Limiter) SetBytesPerSec(n int64) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.last = time.Now()
	if n <= 0 {
		l.rate, l.burst, l.tokens = 0, 0, 0
		return
	}
	l.rate = float64(n)
	// A quarter second of traffic, but never less than a few read buffers, so
	// one large read can always be satisfied instead of waiting for a burst
	// that the bucket can never hold.
	l.burst = math.Max(float64(n)/4, 256*1024)
	l.tokens = math.Min(l.tokens, l.burst)
}

// BytesPerSec reports the configured ceiling, 0 when unlimited.
func (l *Limiter) BytesPerSec() int64 {
	l.mu.Lock()
	defer l.mu.Unlock()
	return int64(l.rate)
}

// Wait blocks until n bytes may be transferred, or ctx is done. It is safe for
// concurrent use: the bucket is shared, so N connections share one ceiling.
// Requests larger than the bucket are paid off in chunks, because a bucket can
// never hold more than its burst.
func (l *Limiter) Wait(ctx context.Context, n int) error {
	for n > 0 {
		chunk := n
		if b := l.burstSize(); b > 0 && chunk > b {
			chunk = b
		}
		if err := l.waitAtMost(ctx, chunk); err != nil {
			return err
		}
		n -= chunk
	}
	return nil
}

func (l *Limiter) burstSize() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return int(l.burst)
}

func (l *Limiter) waitAtMost(ctx context.Context, n int) error {
	for {
		d := l.reserve(n)
		if d <= 0 {
			return nil
		}
		// Short hops keep a pause or cancel responsive even at low rates.
		if d > 50*time.Millisecond {
			d = 50 * time.Millisecond
		}
		t := time.NewTimer(d)
		select {
		case <-ctx.Done():
			t.Stop()
			return ctx.Err()
		case <-t.C:
		}
	}
}

// reserve takes n tokens when they are available and otherwise reports how
// long the caller must wait. Tokens keep accruing while the caller sleeps, so
// the next attempt needs less time; taking nothing on a failed attempt is what
// makes progress possible at all.
func (l *Limiter) reserve(n int) time.Duration {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.rate <= 0 {
		return 0
	}
	now := time.Now()
	if elapsed := now.Sub(l.last).Seconds(); elapsed > 0 {
		l.tokens = math.Min(l.burst, l.tokens+elapsed*l.rate)
		l.last = now
	}
	need := float64(n)
	if l.tokens >= need {
		l.tokens -= need
		return 0
	}
	return time.Duration((need - l.tokens) / l.rate * float64(time.Second))
}
