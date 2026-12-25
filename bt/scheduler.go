package bt

import (
	"math/rand/v2"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	// BlockSize is the standard BitTorrent 16 KiB request block size.
	BlockSize = 16 * 1024

	// blockStealTimeout is how long a block can stay in-flight before another fast peer can steal it.
	blockStealTimeout = 2 * time.Second

	// maxActiveBytes caps total in-flight piece buffer RAM (16 MiB -> 64 pieces at 256 KiB, 24 at 1 MiB).
	maxActiveBytes = 16 * 1024 * 1024
)

// BlockRequest uniquely identifies a 16 KiB (or trailing smaller) block within a piece.
type BlockRequest struct {
	Index  int
	Begin  int
	Length int
}

type blockState struct {
	received   bool
	reqBy      string // peer key of primary requester
	reqAt      time.Time
	extraReqs []string // duplicate requesters (only populated on timeout steal or endgame)
}

type activePiece struct {
	index    int
	length   int
	buf      []byte
	blocks   []blockState
	received int
}

// Scheduler coordinates O(1) rarest-first / sequential piece selection, piece affinity,
// request stealing for slow peers, and endgame mode without touching Storage locks on the hot path.
type Scheduler struct {
	mu              sync.Mutex
	meta            *Metainfo
	storage         *Storage
	sequential      bool
	maxActivePieces int
	avail           []int // number of connected peers having each piece
	active          map[int]*activePiece
	remaining       []int // unpicked, wanted, incomplete piece indices
	remPos          []int // piece index -> index in remaining (-1 if not in remaining)
	bufPool         sync.Pool
	endgame         bool
	priority        []bool // pieces prioritized via --bt-prioritize-piece=head[=SIZE],tail[=SIZE]
}

// NewScheduler creates a piece/block scheduler for meta and storage.
func NewScheduler(meta *Metainfo, storage *Storage, sequential bool) *Scheduler {
	pLen := int(meta.PieceLength)
	numPieces := meta.NumPieces()
	maxAct := maxActiveBytes / max(pLen, BlockSize)
	if maxAct < 24 {
		maxAct = 24
	}
	if maxAct > 96 {
		maxAct = 96
	}
	s := &Scheduler{
		meta:            meta,
		storage:         storage,
		sequential:      sequential,
		maxActivePieces: maxAct,
		avail:           make([]int, numPieces),
		active:          make(map[int]*activePiece, maxAct),
		remPos:          make([]int, numPieces),
		bufPool: sync.Pool{
			New: func() any {
				b := make([]byte, pLen)
				return &b
			},
		},
	}
	for i := range s.remPos {
		s.remPos[i] = -1
	}
	s.syncNeededLocked()
	return s
}

func (s *Scheduler) syncNeededLocked() {
	for i := range s.remPos {
		s.remPos[i] = -1
	}
	needed := s.storage.NeededPieces()
	s.remaining = s.remaining[:0]
	for _, idx := range needed {
		if _, isAct := s.active[idx]; isAct {
			continue
		}
		s.remPos[idx] = len(s.remaining)
		s.remaining = append(s.remaining, idx)
	}
}

// SyncNeeded refreshes the scheduler's remaining piece set (e.g. after dynamic SelectFiles).
func (s *Scheduler) SyncNeeded() {
	s.mu.Lock()
	s.syncNeededLocked()
	s.mu.Unlock()
}

// RequeuePiece puts a piece back into the remaining pool (e.g. after SHA-1 verification failure).
func (s *Scheduler) RequeuePiece(index int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if index < 0 || index >= len(s.remPos) {
		return
	}
	if _, isAct := s.active[index]; isAct {
		return
	}
	if s.remPos[index] < 0 {
		s.remPos[index] = len(s.remaining)
		s.remaining = append(s.remaining, index)
	}
}

// MarkPieceDone removes a piece completed externally (e.g. via BEP 19 WebSeed) from remaining.
func (s *Scheduler) MarkPieceDone(index int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.removeFromRemainingLocked(index)
}

func (s *Scheduler) removeFromRemainingLocked(index int) {
	pos := s.remPos[index]
	if pos < 0 {
		return
	}
	last := len(s.remaining) - 1
	if pos != last {
		moved := s.remaining[last]
		s.remaining[pos] = moved
		s.remPos[moved] = pos
	}
	s.remaining = s.remaining[:last]
	s.remPos[index] = -1
}

func bitsetHas(bits []uint64, idx int) bool {
	w := idx >> 6
	return w >= 0 && w < len(bits) && (bits[w]&(1<<uint(idx&63))) != 0
}

func appendUniqueStr(s []string, v string) []string {
	for _, x := range s {
		if x == v {
			return s
		}
	}
	return append(s, v)
}

func removeStr(s []string, v string) []string {
	for i, x := range s {
		if x == v {
			last := len(s) - 1
			s[i] = s[last]
			s[last] = ""
			return s[:last]
		}
	}
	return s
}

func containsStr(s []string, v string) bool {
	for _, x := range s {
		if x == v {
			return true
		}
	}
	return false
}

// AddPeerBitfield updates piece rarity counts when a peer's bitfield arrives.
func (s *Scheduler) AddPeerBitfield(bf []bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := min(len(bf), len(s.avail))
	for i := 0; i < n; i++ {
		if bf[i] {
			s.avail[i]++
		}
	}
}

func (s *Scheduler) addPeerBitset(hasAll bool, bits []uint64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if hasAll {
		for i := range s.avail {
			s.avail[i]++
		}
		return
	}
	n := len(s.avail)
	for wi, w := range bits {
		if w == 0 {
			continue
		}
		base := wi << 6
		for w != 0 {
			bit := 0
			for (w & (1 << uint(bit))) == 0 {
				bit++
			}
			idx := base + bit
			if idx < n {
				s.avail[idx]++
			}
			w &^= 1 << uint(bit)
		}
	}
}

// RemovePeerBitfield decrements piece rarity counts and releases in-flight requests held by peerKey.
func (s *Scheduler) RemovePeerBitfield(peerKey string, bf []bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := min(len(bf), len(s.avail))
	for i := 0; i < n; i++ {
		if bf[i] && s.avail[i] > 0 {
			s.avail[i]--
		}
	}
	s.releasePeerRequestsLocked(peerKey)
}

func (s *Scheduler) removePeerBitset(peerKey string, hasAll bool, bits []uint64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if hasAll {
		for i := range s.avail {
			if s.avail[i] > 0 {
				s.avail[i]--
			}
		}
	} else {
		n := len(s.avail)
		for wi, w := range bits {
			if w == 0 {
				continue
			}
			base := wi << 6
			for w != 0 {
				bit := 0
				for (w & (1 << uint(bit))) == 0 {
					bit++
				}
				idx := base + bit
				if idx < n && s.avail[idx] > 0 {
					s.avail[idx]--
				}
				w &^= 1 << uint(bit)
			}
		}
	}
	s.releasePeerRequestsLocked(peerKey)
}

// ReleasePeerRequests releases all in-flight block assignments held by peerKey (e.g. on choke or stall).
func (s *Scheduler) ReleasePeerRequests(peerKey string) {
	s.mu.Lock()
	s.releasePeerRequestsLocked(peerKey)
	s.mu.Unlock()
}

func (s *Scheduler) releasePeerRequestsLocked(peerKey string) {
	for _, ap := range s.active {
		for bi := range ap.blocks {
			b := &ap.blocks[bi]
			if b.reqBy == peerKey {
				b.reqBy = ""
				b.reqAt = time.Time{}
			}
			if len(b.extraReqs) > 0 {
				b.extraReqs = removeStr(b.extraReqs, peerKey)
			}
		}
	}
}

// PeerHasPiece increments availability for a single piece (on HAVE).
func (s *Scheduler) PeerHasPiece(index int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if index >= 0 && index < len(s.avail) {
		s.avail[index]++
	}
}

// ReleaseBlock releases a rejected or canceled block request for peerKey.
func (s *Scheduler) ReleaseBlock(peerKey string, index, begin int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	ap, ok := s.active[index]
	if !ok {
		return
	}
	bi := begin / BlockSize
	if bi < 0 || bi >= len(ap.blocks) {
		return
	}
	b := &ap.blocks[bi]
	if b.reqBy == peerKey {
		b.reqBy = ""
		b.reqAt = time.Time{}
	}
	if len(b.extraReqs) > 0 {
		b.extraReqs = removeStr(b.extraReqs, peerKey)
	}
}

// NextBlocks picks up to maxBlocks block requests for peerKey given peerHas (peer's piece bitset).
func (s *Scheduler) NextBlocks(peerKey string, peerHas []bool, maxBlocks int) []BlockRequest {
	if maxBlocks <= 0 {
		return nil
	}
	bits := make([]uint64, (len(peerHas)+63)/64)
	for i, h := range peerHas {
		if h {
			bits[i>>6] |= 1 << uint(i&63)
		}
	}
	return s.nextBlocksBitset(peerKey, false, bits, maxBlocks, nil)
}

func (s *Scheduler) nextBlocksBitset(peerKey string, hasAll bool, bits []uint64, maxBlocks int, dst []BlockRequest) []BlockRequest {
	if maxBlocks <= 0 {
		return dst[:0]
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	now := time.Now()
	out := dst[:0]
	if cap(out) < maxBlocks {
		out = make([]BlockRequest, 0, maxBlocks)
	}

	// Phase 1: Piece affinity — pull unrequested (or stale/snubbed) blocks from already-active pieces first!
	for idx, ap := range s.active {
		if len(out) >= maxBlocks {
			return out
		}
		if !hasAll && !bitsetHas(bits, idx) {
			continue
		}
		for bi := range ap.blocks {
			if len(out) >= maxBlocks {
				return out
			}
			b := &ap.blocks[bi]
			if b.received {
				continue
			}
			// Available if unrequested or timed out (steal from slow/stalled peer).
			if b.reqBy == "" {
				b.reqBy = peerKey
				b.reqAt = now
				begin := bi * BlockSize
				length := min(BlockSize, ap.length-begin)
				out = append(out, BlockRequest{Index: idx, Begin: begin, Length: length})
			} else if b.reqBy != peerKey && now.Sub(b.reqAt) >= blockStealTimeout {
				b.extraReqs = appendUniqueStr(b.extraReqs, b.reqBy)
				b.reqBy = peerKey
				b.reqAt = now
				begin := bi * BlockSize
				length := min(BlockSize, ap.length-begin)
				out = append(out, BlockRequest{Index: idx, Begin: begin, Length: length})
			}
		}
	}

	// Phase 2: Open new pieces (rarest-first or sequential) until we fill maxBlocks.
	for len(out) < maxBlocks && len(s.active) < s.maxActivePieces && len(s.remaining) > 0 {
		nextIdx := s.pickNextPieceLocked(hasAll, bits)
		if nextIdx < 0 {
			break
		}
		s.removeFromRemainingLocked(nextIdx)
		ap := s.activatePieceLocked(nextIdx)
		for bi := range ap.blocks {
			if len(out) >= maxBlocks {
				break
			}
			b := &ap.blocks[bi]
			b.reqBy = peerKey
			b.reqAt = now
			begin := bi * BlockSize
			length := min(BlockSize, ap.length-begin)
			out = append(out, BlockRequest{Index: nextIdx, Begin: begin, Length: length})
		}
	}

	// Phase 3: True Endgame mode — ONLY when no unpicked pieces remain at all!
	if len(out) < maxBlocks && len(s.remaining) == 0 && len(s.active) > 0 {
		s.endgame = true
		for idx, ap := range s.active {
			if len(out) >= maxBlocks {
				break
			}
			if !hasAll && !bitsetHas(bits, idx) {
				continue
			}
			for bi := range ap.blocks {
				if len(out) >= maxBlocks {
					break
				}
				b := &ap.blocks[bi]
				if b.received {
					continue
				}
				if b.reqBy == peerKey || containsStr(b.extraReqs, peerKey) {
					continue
				}
				if b.reqBy == "" {
					b.reqBy = peerKey
					b.reqAt = now
				} else {
					b.extraReqs = append(b.extraReqs, peerKey)
				}
				begin := bi * BlockSize
				length := min(BlockSize, ap.length-begin)
				out = append(out, BlockRequest{Index: idx, Begin: begin, Length: length})
			}
		}
	}

	return out
}

func (s *Scheduler) pickNextPieceLocked(hasAll bool, bits []uint64) int {
	n := len(s.remaining)
	if n == 0 {
		return -1
	}
	// Prioritized pieces (head/tail) take precedence before normal rarest-first / sequential.
	if len(s.priority) > 0 {
		bestPri := -1
		for _, idx := range s.remaining {
			if idx < len(s.priority) && s.priority[idx] && (hasAll || bitsetHas(bits, idx)) {
				if bestPri < 0 || idx < bestPri {
					bestPri = idx
				}
			}
		}
		if bestPri >= 0 {
			return bestPri
		}
	}
	if s.sequential {
		bestIdx := -1
		for _, idx := range s.remaining {
			if hasAll || bitsetHas(bits, idx) {
				if bestIdx < 0 || idx < bestIdx {
					bestIdx = idx
				}
			}
		}
		return bestIdx
	}

	// O(1) sampled rarest-first: inspect up to 64 candidates starting from a random offset in s.remaining.
	// Falls back to scanning further only if peer doesn't have any of the first 64 sampled pieces.
	start := rand.IntN(n)
	bestAvail := int(^uint(0) >> 1)
	bestIdx := -1
	checked := 0
	const sampleLimit = 64

	for step := 0; step < n; step++ {
		idx := s.remaining[(start+step)%n]
		if !hasAll && !bitsetHas(bits, idx) {
			continue
		}
		av := s.avail[idx]
		if av < bestAvail {
			bestAvail = av
			bestIdx = idx
			if av <= 1 {
				return bestIdx
			}
		}
		checked++
		if checked >= sampleLimit {
			break
		}
	}
	return bestIdx
}

func (s *Scheduler) activatePieceLocked(index int) *activePiece {
	pLen := int(s.meta.PieceSize(index))
	numBlocks := (pLen + BlockSize - 1) / BlockSize
	bp := s.bufPool.Get().(*[]byte)
	rawBuf := *bp
	if cap(rawBuf) < pLen {
		rawBuf = make([]byte, pLen)
	}
	ap := &activePiece{
		index:  index,
		length: pLen,
		buf:    rawBuf[:pLen],
		blocks: make([]blockState, numBlocks),
	}
	s.active[index] = ap
	return ap
}

// BlockResult describes the outcome of submitting a received block.
type BlockResult struct {
	Duplicate      bool
	PieceCompleted bool
	PieceIndex     int
	PieceData      []byte   // non-nil when PieceCompleted is true; caller MUST call ReleasePieceBuf after WritePiece!
	CancelPeers    []string // other peers that had an endgame request for this exact block
}

// SubmitBlock records a received block from peerKey.
// When the final block of a piece arrives, it removes the piece from active and returns its full buffer for SHA-1 verification + disk write.
func (s *Scheduler) SubmitBlock(peerKey string, index, begin int, data []byte) BlockResult {
	s.mu.Lock()
	defer s.mu.Unlock()

	ap, ok := s.active[index]
	if !ok {
		return BlockResult{Duplicate: true}
	}
	bi := begin / BlockSize
	if bi < 0 || bi >= len(ap.blocks) || begin+len(data) > ap.length {
		return BlockResult{Duplicate: true}
	}
	b := &ap.blocks[bi]
	if b.received {
		return BlockResult{Duplicate: true}
	}

	copy(ap.buf[begin:begin+len(data)], data)
	b.received = true
	ap.received++

	var cancelPeers []string
	if b.reqBy != "" && b.reqBy != peerKey {
		cancelPeers = append(cancelPeers, b.reqBy)
	}
	if len(b.extraReqs) > 0 {
		for _, p := range b.extraReqs {
			if p != peerKey {
				cancelPeers = append(cancelPeers, p)
			}
		}
	}
	b.extraReqs = nil
	b.reqBy = ""

	if ap.received == len(ap.blocks) {
		delete(s.active, index)
		return BlockResult{
			PieceCompleted: true,
			PieceIndex:     index,
			PieceData:      ap.buf,
			CancelPeers:    cancelPeers,
		}
	}
	return BlockResult{CancelPeers: cancelPeers}
}

// ReleasePieceBuf returns a piece buffer back to the sync.Pool after Storage.WritePiece completes.
func (s *Scheduler) ReleasePieceBuf(buf []byte) {
	if cap(buf) >= int(s.meta.PieceLength) {
		b := buf[:cap(buf)]
		s.bufPool.Put(&b)
	}
}

// HasActivePiece reports whether piece index is currently being downloaded.
func (s *Scheduler) HasActivePiece(index int) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, ok := s.active[index]
	return ok
}

// SetSequential updates sequential download mode dynamically.
func (s *Scheduler) SetSequential(seq bool) {
	s.mu.Lock()
	s.sequential = seq
	s.mu.Unlock()
}

// SetPrioritizePiece parses an aria2c --bt-prioritize-piece spec ("head[=SIZE],tail[=SIZE]")
// and marks the corresponding pieces for priority selection.
func (s *Scheduler) SetPrioritizePiece(spec string) {
	spec = strings.TrimSpace(spec)
	s.mu.Lock()
	defer s.mu.Unlock()
	if spec == "" {
		s.priority = nil
		return
	}
	numPieces := s.meta.NumPieces()
	pieceLen := s.meta.PieceLength
	if numPieces <= 0 || pieceLen <= 0 {
		return
	}
	pri := make([]bool, numPieces)
	var headSize, tailSize int64
	for _, token := range strings.Split(spec, ",") {
		token = strings.TrimSpace(token)
		if token == "" {
			continue
		}
		parts := strings.SplitN(token, "=", 2)
		key := strings.ToLower(strings.TrimSpace(parts[0]))
		sz := int64(1024 * 1024) // aria2c default 1 MiB
		if len(parts) == 2 {
			if parsed := parseBTSize(parts[1]); parsed > 0 {
				sz = parsed
			}
		}
		switch key {
		case "head":
			headSize = sz
		case "tail":
			tailSize = sz
		}
	}
	for _, fs := range s.meta.Files {
		if fs.Length <= 0 {
			continue
		}
		if headSize > 0 {
			hEnd := min(fs.Offset+headSize, fs.Offset+fs.Length)
			first := int(fs.Offset / pieceLen)
			last := int((hEnd - 1) / pieceLen)
			for p := first; p <= last && p < numPieces; p++ {
				pri[p] = true
			}
		}
		if tailSize > 0 {
			tStart := max(fs.Offset, fs.Offset+fs.Length-tailSize)
			first := int(tStart / pieceLen)
			last := int((fs.Offset + fs.Length - 1) / pieceLen)
			for p := first; p <= last && p < numPieces; p++ {
				pri[p] = true
			}
		}
	}
	s.priority = pri
}

func parseBTSize(s string) int64 {
	s = strings.TrimSpace(strings.ToUpper(s))
	if s == "" {
		return 0
	}
	mult := int64(1)
	if strings.HasSuffix(s, "K") || strings.HasSuffix(s, "KB") || strings.HasSuffix(s, "KIB") {
		mult = 1024
		s = strings.TrimRight(s, "KIB")
	} else if strings.HasSuffix(s, "M") || strings.HasSuffix(s, "MB") || strings.HasSuffix(s, "MIB") {
		mult = 1024 * 1024
		s = strings.TrimRight(s, "MIB")
	} else if strings.HasSuffix(s, "G") || strings.HasSuffix(s, "GB") || strings.HasSuffix(s, "GIB") {
		mult = 1024 * 1024 * 1024
		s = strings.TrimRight(s, "GIB")
	}
	v, err := strconv.ParseInt(strings.TrimSpace(s), 10, 64)
	if err != nil || v <= 0 {
		return 0
	}
	return v * mult
}
