package engine

import (
	"math/rand"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/divyam234/gdl/state"
)

// Segment represents an active or queued byte range [Start, End).
// Offset is the current written position (Start <= Offset <= End).
// End can be shrunk atomically by a work-stealing peer!
type Segment struct {
	ID     int
	Start  int64
	offset atomic.Int64
	end    atomic.Int64
	active atomic.Bool
}

// Offset returns the current byte offset written so far.
func (s *Segment) Offset() int64 { return s.offset.Load() }

// End returns the current exclusive end byte offset.
func (s *Segment) End() int64 { return s.end.Load() }

// Remaining returns bytes left to download in this segment.
func (s *Segment) Remaining() int64 {
	rem := s.end.Load() - s.offset.Load()
	if rem < 0 {
		return 0
	}
	return rem
}

// Advance advances the segment's written offset by n bytes and returns the new offset.
func (s *Segment) Advance(n int64) int64 {
	return s.offset.Add(n)
}

// Scheduler manages pending, active, and completed byte ranges with dynamic work-stealing.
type Scheduler struct {
	mu           sync.Mutex
	totalSize    int64
	minSplitSize int64
	nextID       int
	pending       []*Segment
	active        map[int]*Segment
	completed     []state.Range
	pieceSelector string // "default", "inorder", "random", "geom"
}

// SetPieceSelector configures the piece/segment selection order ("default", "inorder", "random", "geom").
func (sc *Scheduler) SetPieceSelector(mode string) {
	sc.mu.Lock()
	defer sc.mu.Unlock()
	sc.pieceSelector = strings.ToLower(strings.TrimSpace(mode))
}

// NewScheduler creates a work-stealing scheduler for missingRanges.
func NewScheduler(totalSize, minSplitSize int64, split int, missingRanges []state.Range, priorCompleted []state.Range) *Scheduler {
	if minSplitSize <= 0 {
		minSplitSize = 1 << 20 // 1 MiB default
	}
	if split <= 0 {
		split = 1
	}

	sc := &Scheduler{
		totalSize:    totalSize,
		minSplitSize: minSplitSize,
		active:       make(map[int]*Segment, split*2),
		completed:    append([]state.Range(nil), priorCompleted...),
	}

	// Calculate total missing bytes to determine initial chunk size.
	var totalMissing int64
	for _, r := range missingRanges {
		totalMissing += r.End - r.Start
	}
	if totalMissing <= 0 {
		return sc
	}

	chunkSize := totalMissing / int64(split)
	if chunkSize < minSplitSize {
		chunkSize = minSplitSize
	}

	for _, r := range missingRanges {
		for pos := r.Start; pos < r.End; {
			end := pos + chunkSize
			// Avoid creating a tiny tail fragment smaller than minSplitSize/2.
			if r.End-end < minSplitSize/2 {
				end = r.End
			}
			if end > r.End {
				end = r.End
			}
			seg := &Segment{
				ID:    sc.nextID,
				Start: pos,
			}
			seg.offset.Store(pos)
			seg.end.Store(end)
			sc.nextID++
			sc.pending = append(sc.pending, seg)
			pos = end
		}
	}
	return sc
}

// ClaimFirst claims the first pending segment (typically starting at offset 0).
func (sc *Scheduler) ClaimFirst() *Segment {
	sc.mu.Lock()
	defer sc.mu.Unlock()
	if len(sc.pending) == 0 {
		return nil
	}
	seg := sc.pending[0]
	sc.pending = sc.pending[1:]
	seg.active.Store(true)
	sc.active[seg.ID] = seg
	return seg
}

// ClaimNext returns the next pending segment, or steals the upper half of the largest active segment.
func (sc *Scheduler) ClaimNext() *Segment {
	sc.mu.Lock()
	defer sc.mu.Unlock()

	if len(sc.pending) > 0 {
		idx := 0
		switch sc.pieceSelector {
		case "random":
			idx = rand.Intn(len(sc.pending))
		case "geom":
			// Geometric selector: pick from front on first segment, then progressively spaced indices.
			if len(sc.pending) > 2 && len(sc.active) > 0 {
				idx = len(sc.pending) / 2
			}
		case "inorder":
			// Always pick the lowest Start offset pending segment.
			for i := 1; i < len(sc.pending); i++ {
				if sc.pending[i].Start < sc.pending[idx].Start {
					idx = i
				}
			}
		}
		seg := sc.pending[idx]
		sc.pending = append(sc.pending[:idx], sc.pending[idx+1:]...)
		seg.active.Store(true)
		sc.active[seg.ID] = seg
		return seg
	}

	// Work-stealing: find the active segment with the largest remaining byte count.
	var victim *Segment
	var maxRem int64
	for _, seg := range sc.active {
		rem := seg.Remaining()
		if rem > maxRem {
			maxRem = rem
			victim = seg
		}
	}

	// Only steal if remaining bytes allow both halves to be worthwhile (>= minSplitSize, or >= 256 KiB floor for tail hedging).
	stealThreshold := sc.minSplitSize
	if stealThreshold > 512<<10 {
		stealThreshold = 512 << 10
	}
	if stealThreshold < 64<<10 {
		stealThreshold = 64 << 10
	}
	if victim == nil || maxRem < stealThreshold*2 {
		return nil
	}

	curOff := victim.Offset()
	curEnd := victim.End()
	rem := curEnd - curOff
	if rem < stealThreshold*2 {
		return nil
	}
	// Align split point to 4 KiB page boundary for clean disk writes.
	mid := curOff + (rem / 2)
	mid = (mid / 4096) * 4096
	if mid <= curOff+4096 || mid >= curEnd-4096 {
		return nil
	}

	// Atomically shrink victim's end boundary; victim checks seg.End() on each read iteration.
	victim.end.Store(mid)

	stolen := &Segment{
		ID:    sc.nextID,
		Start: mid,
	}
	stolen.offset.Store(mid)
	stolen.end.Store(curEnd)
	stolen.active.Store(true)
	sc.nextID++
	sc.active[stolen.ID] = stolen
	return stolen
}

// Complete marks a segment finished (either fully or partially) and requeues any unfinished tail.
func (sc *Scheduler) Complete(seg *Segment) {
	sc.mu.Lock()
	defer sc.mu.Unlock()

	delete(sc.active, seg.ID)
	seg.active.Store(false)

	off := seg.Offset()
	end := seg.End()
	if off > seg.Start {
		doneEnd := off
		if doneEnd > end {
			doneEnd = end
		}
		if doneEnd > seg.Start {
			sc.completed = append(sc.completed, state.Range{Start: seg.Start, End: doneEnd})
		}
	}
	if off < end {
		// Requeue unfinished remainder at front so another worker picks it up immediately.
		remSeg := &Segment{
			ID:    sc.nextID,
			Start: off,
		}
		remSeg.offset.Store(off)
		remSeg.end.Store(end)
		sc.nextID++
		sc.pending = append([]*Segment{remSeg}, sc.pending...)
	}
}

// Done reports whether all bytes have been downloaded (no pending or active segments).
func (sc *Scheduler) Done() bool {
	sc.mu.Lock()
	defer sc.mu.Unlock()
	return len(sc.pending) == 0 && len(sc.active) == 0
}

// CompletedRanges returns a merged snapshot of all completed byte ranges (including in-flight progress).
func (sc *Scheduler) CompletedRanges() []state.Range {
	sc.mu.Lock()
	defer sc.mu.Unlock()

	ranges := make([]state.Range, 0, len(sc.completed)+len(sc.active))
	ranges = append(ranges, sc.completed...)
	for _, seg := range sc.active {
		off := seg.Offset()
		end := seg.End()
		if off > end {
			off = end
		}
		if off > seg.Start {
			ranges = append(ranges, state.Range{Start: seg.Start, End: off})
		}
	}
	return state.MergeRanges(ranges)
}

// ActiveCount returns the number of currently active segments.
func (sc *Scheduler) ActiveCount() int {
	sc.mu.Lock()
	defer sc.mu.Unlock()
	return len(sc.active)
}
