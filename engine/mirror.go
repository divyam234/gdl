package engine

import (
	"context"
	"sync"
	"time"
)

// MirrorStats tracks performance and health of a single URI mirror.
type MirrorStats struct {
	URI           string
	EWMA          float64 // bytes/sec
	TotalBytes    int64
	ActiveConns   int
	Failures      int
	ConsecFails   int
	CooldownUntil time.Time
	Samples       int
}

// MirrorSelector chooses the best URI among mirrors using inorder, feedback, or adaptive selection.
type MirrorSelector struct {
	mu      sync.Mutex
	mode    string // "inorder", "feedback", "adaptive"
	mirrors []*MirrorStats
	cursor  int
	notify  chan struct{}
}

// NewMirrorSelector initializes a selector for the given URIs.
func NewMirrorSelector(uris []string, mode string) *MirrorSelector {
	if mode == "" {
		mode = "adaptive"
	}
	ms := make([]*MirrorStats, len(uris))
	for i, u := range uris {
		ms[i] = &MirrorStats{URI: u}
	}
	return &MirrorSelector{
		mode:    mode,
		mirrors: ms,
		notify:  make(chan struct{}),
	}
}

// Acquire selects a mirror URI and increments its active connection count.
func (s *MirrorSelector) Acquire(maxPerServer int) (int, string) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if len(s.mirrors) == 0 {
		return -1, ""
	}
	if len(s.mirrors) == 1 {
		s.mirrors[0].ActiveConns++
		return 0, s.mirrors[0].URI
	}

	now := time.Now()
	if idx := s.selectLocked(maxPerServer, now, false); idx >= 0 {
		s.mirrors[idx].ActiveConns++
		return idx, s.mirrors[idx].URI
	}
	// All non-cooldown mirrors are at maxPerServer; prefer a busy healthy mirror over one on cooldown.
	if idx := s.selectLocked(0, now, false); idx >= 0 {
		s.mirrors[idx].ActiveConns++
		return idx, s.mirrors[idx].URI
	}
	// All mirrors are on cooldown; pick the least-failing / soonest-recovering mirror.
	idx := s.selectFallbackCooldownLocked()
	s.mirrors[idx].ActiveConns++
	return idx, s.mirrors[idx].URI
}

// AcquireContext selects a mirror URI, waiting for a healthy mirror slot to free up
// rather than sending traffic to mirrors on cooldown when healthy mirrors exist at maxPerServer.
func (s *MirrorSelector) AcquireContext(ctx context.Context, maxPerServer int) (int, string, error) {
	for {
		s.mu.Lock()
		if len(s.mirrors) == 0 {
			s.mu.Unlock()
			return -1, "", nil
		}
		if len(s.mirrors) == 1 {
			s.mirrors[0].ActiveConns++
			uri := s.mirrors[0].URI
			s.mu.Unlock()
			return 0, uri, nil
		}

		now := time.Now()
		if idx := s.selectLocked(maxPerServer, now, false); idx >= 0 {
			s.mirrors[idx].ActiveConns++
			uri := s.mirrors[idx].URI
			s.mu.Unlock()
			return idx, uri, nil
		}

		// If at least one mirror is not on cooldown (just saturated at maxPerServer),
		// wait for a Release() on a healthy mirror or for a lightly-failed mirror's cooldown to expire.
		if s.hasNonCooldownLocked(now) {
			if s.notify == nil {
				s.notify = make(chan struct{})
			}
			ch := s.notify
			var wakeAt time.Time
			for _, m := range s.mirrors {
				if now.Before(m.CooldownUntil) && m.ConsecFails < 3 {
					if wakeAt.IsZero() || m.CooldownUntil.Before(wakeAt) {
						wakeAt = m.CooldownUntil
					}
				}
			}
			s.mu.Unlock()

			if !wakeAt.IsZero() {
				timer := time.NewTimer(time.Until(wakeAt))
				select {
				case <-ctx.Done():
					timer.Stop()
					return -1, "", ctx.Err()
				case <-ch:
					timer.Stop()
				case <-timer.C:
				}
			} else {
				select {
				case <-ctx.Done():
					return -1, "", ctx.Err()
				case <-ch:
				}
			}
			continue
		}

		// All mirrors are on cooldown; return the least-failing / soonest-recovering mirror
		// so the caller's retry loop can handle backoff and MaxTries.
		idx := s.selectFallbackCooldownLocked()
		s.mirrors[idx].ActiveConns++
		uri := s.mirrors[idx].URI
		s.mu.Unlock()
		return idx, uri, nil
	}
}

func (s *MirrorSelector) selectLocked(maxPerServer int, now time.Time, ignoreCooldown bool) int {
	if s.mode == "inorder" {
		for i := 0; i < len(s.mirrors); i++ {
			idx := (s.cursor + i) % len(s.mirrors)
			m := s.mirrors[idx]
			if !ignoreCooldown && now.Before(m.CooldownUntil) {
				continue
			}
			if maxPerServer > 0 && m.ActiveConns >= maxPerServer {
				continue
			}
			s.cursor = (idx + 1) % len(s.mirrors)
			return idx
		}
		return -1
	}

	// "adaptive" or "feedback": probe untested mirrors first, then pick highest EWMA / load-adjusted score.
	bestIdx := -1
	bestScore := -1.0
	for i, m := range s.mirrors {
		if !ignoreCooldown && now.Before(m.CooldownUntil) {
			continue
		}
		if maxPerServer > 0 && m.ActiveConns >= maxPerServer {
			continue
		}
		if m.Samples == 0 && m.ActiveConns == 0 && m.ConsecFails == 0 {
			return i
		}
		// Score favors high EWMA and penalizes crowded mirrors and recent failures.
		speed := m.EWMA
		if speed <= 0 {
			speed = 1e6 // optimistic prior for unmeasured mirror
		}
		penalty := 1.0 + float64(m.ActiveConns)*0.35 + float64(m.ConsecFails)*2.0
		score := speed / penalty
		if score > bestScore {
			bestScore = score
			bestIdx = i
		}
	}
	return bestIdx
}

func (s *MirrorSelector) hasNonCooldownLocked(now time.Time) bool {
	for _, m := range s.mirrors {
		if !now.Before(m.CooldownUntil) {
			return true
		}
	}
	return false
}

func (s *MirrorSelector) selectFallbackCooldownLocked() int {
	bestIdx := 0
	for i := 1; i < len(s.mirrors); i++ {
		m := s.mirrors[i]
		best := s.mirrors[bestIdx]
		if m.ConsecFails != best.ConsecFails {
			if m.ConsecFails < best.ConsecFails {
				bestIdx = i
			}
			continue
		}
		if !m.CooldownUntil.Equal(best.CooldownUntil) {
			if m.CooldownUntil.Before(best.CooldownUntil) {
				bestIdx = i
			}
			continue
		}
		if m.ActiveConns < best.ActiveConns {
			bestIdx = i
		}
	}
	return bestIdx
}

func (s *MirrorSelector) broadcastLocked() {
	if s.notify != nil {
		close(s.notify)
		s.notify = make(chan struct{})
	}
}

// HasHealthyMirror reports whether at least one mirror is currently healthy (not failing or on cooldown).
func (s *MirrorSelector) HasHealthyMirror() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	for _, m := range s.mirrors {
		if m.ConsecFails == 0 && !now.Before(m.CooldownUntil) {
			return true
		}
	}
	return false
}

// Release decrements the active connection count for mirror idx.
func (s *MirrorSelector) Release(idx int) {
	s.mu.Lock()
	if idx >= 0 && idx < len(s.mirrors) && s.mirrors[idx].ActiveConns > 0 {
		s.mirrors[idx].ActiveConns--
		s.broadcastLocked()
	}
	s.mu.Unlock()
}

// ReportSpeed records an observed throughput sample (bytes/sec) for mirror idx.
func (s *MirrorSelector) ReportSpeed(idx int, bytes int64, bps float64) {
	s.mu.Lock()
	if idx >= 0 && idx < len(s.mirrors) {
		m := s.mirrors[idx]
		m.TotalBytes += bytes
		m.ConsecFails = 0
		m.CooldownUntil = time.Time{}
		m.Samples++
		if m.EWMA == 0 {
			m.EWMA = bps
		} else {
			m.EWMA = 0.35*bps + 0.65*m.EWMA
		}
	}
	s.mu.Unlock()
}

// ReportFailure records a failure or stall on mirror idx and applies exponential cooldown.
func (s *MirrorSelector) ReportFailure(idx int) {
	s.mu.Lock()
	if idx >= 0 && idx < len(s.mirrors) {
		m := s.mirrors[idx]
		m.Failures++
		m.ConsecFails++
		m.EWMA *= 0.25
		backoff := time.Duration(1<<min(m.ConsecFails, 5)) * 500 * time.Millisecond
		m.CooldownUntil = time.Now().Add(backoff)
	}
	s.mu.Unlock()
}

// ReportPermanentFailure marks a mirror as long-term unavailable (e.g. HTTP 403/404)
// so other healthy mirrors are used instead.
func (s *MirrorSelector) ReportPermanentFailure(idx int) {
	s.mu.Lock()
	if idx >= 0 && idx < len(s.mirrors) {
		m := s.mirrors[idx]
		m.Failures++
		if m.ConsecFails < 5 {
			m.ConsecFails = 5
		} else {
			m.ConsecFails++
		}
		m.EWMA = 0
		m.CooldownUntil = time.Now().Add(10 * time.Minute)
	}
	s.mu.Unlock()
}

// BestSpeed returns the highest observed EWMA throughput among all mirrors.
func (s *MirrorSelector) BestSpeed() float64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	var best float64
	for _, m := range s.mirrors {
		if m.EWMA > best {
			best = m.EWMA
		}
	}
	return best
}

// Snapshot returns a copy of mirror statistics.
func (s *MirrorSelector) Snapshot() []MirrorStats {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]MirrorStats, len(s.mirrors))
	for i, m := range s.mirrors {
		out[i] = *m
	}
	return out
}
