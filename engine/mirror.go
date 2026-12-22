package engine

import (
	"math"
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
	bestIdx := -1
	bestScore := -1.0

	if s.mode == "inorder" {
		for i := 0; i < len(s.mirrors); i++ {
			idx := (s.cursor + i) % len(s.mirrors)
			m := s.mirrors[idx]
			if now.Before(m.CooldownUntil) {
				continue
			}
			if maxPerServer > 0 && m.ActiveConns >= maxPerServer {
				continue
			}
			s.cursor = (idx + 1) % len(s.mirrors)
			m.ActiveConns++
			return idx, m.URI
		}
		// Fallback ignoring cooldown/limits if all are busy
		idx := s.cursor % len(s.mirrors)
		s.cursor = (idx + 1) % len(s.mirrors)
		s.mirrors[idx].ActiveConns++
		return idx, s.mirrors[idx].URI
	}

	// "adaptive" or "feedback": probe untested mirrors first, then pick highest EWMA / load-adjusted score.
	for i, m := range s.mirrors {
		if now.Before(m.CooldownUntil) {
			continue
		}
		if maxPerServer > 0 && m.ActiveConns >= maxPerServer {
			continue
		}
		if m.Samples == 0 && m.ActiveConns == 0 {
			m.ActiveConns++
			return i, m.URI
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

	if bestIdx < 0 {
		// All mirrors on cooldown or at maxPerServer; pick least-loaded mirror.
		bestIdx = 0
		minLoad := math.MaxInt
		for i, m := range s.mirrors {
			if m.ActiveConns < minLoad {
				minLoad = m.ActiveConns
				bestIdx = i
			}
		}
	}
	s.mirrors[bestIdx].ActiveConns++
	return bestIdx, s.mirrors[bestIdx].URI
}

// Release decrements the active connection count for mirror idx.
func (s *MirrorSelector) Release(idx int) {
	s.mu.Lock()
	if idx >= 0 && idx < len(s.mirrors) && s.mirrors[idx].ActiveConns > 0 {
		s.mirrors[idx].ActiveConns--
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
