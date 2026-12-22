package ratelimit

import (
	"context"
	"sync"
	"sync/atomic"
	"time"
)

// Limiter is a low-overhead token-bucket byte rate limiter.
// A limit <= 0 means unlimited (zero-overhead atomic fast path).
type Limiter struct {
	limit  atomic.Int64 // bytes per second
	mu     sync.Mutex
	tokens float64
	burst  float64
	last   time.Time
}

// New creates a Limiter capped at bytesPerSec (<= 0 means unlimited).
func New(bytesPerSec int64) *Limiter {
	l := &Limiter{
		last: time.Now(),
	}
	l.SetLimit(bytesPerSec)
	return l
}

// SetLimit dynamically updates the rate limit in bytes per second.
func (l *Limiter) SetLimit(bytesPerSec int64) {
	if bytesPerSec < 0 {
		bytesPerSec = 0
	}
	l.limit.Store(bytesPerSec)
	if bytesPerSec == 0 {
		return
	}
	l.mu.Lock()
	// Allow a burst of ~250ms or at least 64 KiB so large reads don't stall needlessly.
	burst := float64(bytesPerSec) / 4.0
	if burst < 65536 {
		burst = 65536
	}
	if burst > float64(bytesPerSec) {
		burst = float64(bytesPerSec)
	}
	l.burst = burst
	if l.tokens > l.burst {
		l.tokens = l.burst
	}
	l.last = time.Now()
	l.mu.Unlock()
}

// Limit returns the current rate limit in bytes/sec (0 = unlimited).
func (l *Limiter) Limit() int64 {
	return l.limit.Load()
}

// Wait blocks until n bytes are permitted or ctx is canceled.
func (l *Limiter) Wait(ctx context.Context, n int) error {
	if l == nil || n <= 0 {
		return nil
	}
	rate := l.limit.Load()
	if rate <= 0 {
		return nil
	}

	remaining := float64(n)
	for remaining > 0 {
		rate = l.limit.Load()
		if rate <= 0 {
			return nil
		}

		l.mu.Lock()
		now := time.Now()
		elapsed := now.Sub(l.last).Seconds()
		if elapsed > 0 {
			l.tokens += elapsed * float64(rate)
			if l.tokens > l.burst {
				l.tokens = l.burst
			}
			l.last = now
		}

		if l.tokens >= remaining {
			l.tokens -= remaining
			l.mu.Unlock()
			return nil
		}

		if l.tokens > 0 {
			remaining -= l.tokens
			l.tokens = 0
		}

		// Compute sleep needed for min(remaining, burst).
		want := remaining
		if want > l.burst {
			want = l.burst
		}
		waitDur := time.Duration((want / float64(rate)) * float64(time.Second))
		if waitDur < time.Millisecond {
			waitDur = time.Millisecond
		}
		l.mu.Unlock()

		timer := time.NewTimer(waitDur)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
	}
	return nil
}
