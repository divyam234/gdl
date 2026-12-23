package bt

import (
	"crypto/sha1"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"

	"github.com/divyam234/gdl/engine"
)

// ParseSelectFile parses an aria2c-compatible --select-file spec (e.g. "1,3-5,8") into a 0-based boolean slice.
// An empty spec selects all files.
func ParseSelectFile(spec string, numFiles int) ([]bool, error) {
	selected := make([]bool, numFiles)
	spec = strings.TrimSpace(spec)
	if spec == "" {
		for i := range selected {
			selected[i] = true
		}
		return selected, nil
	}
	for _, part := range strings.Split(spec, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		if dash := strings.IndexByte(part, '-'); dash >= 0 {
			lo, err1 := strconv.Atoi(strings.TrimSpace(part[:dash]))
			hi, err2 := strconv.Atoi(strings.TrimSpace(part[dash+1:]))
			if err1 != nil || err2 != nil || lo < 1 || hi < lo {
				return nil, fmt.Errorf("bt: invalid select-file range %q", part)
			}
			for idx := lo; idx <= hi && idx <= numFiles; idx++ {
				selected[idx-1] = true
			}
		} else {
			idx, err := strconv.Atoi(part)
			if err != nil || idx < 1 {
				return nil, fmt.Errorf("bt: invalid select-file index %q", part)
			}
			if idx <= numFiles {
				selected[idx-1] = true
			}
		}
	}
	return selected, nil
}

// FileProgress represents per-file status inside a torrent.
type FileProgress struct {
	Index           int    `json:"index"`
	Path            string `json:"path"`
	Length          int64  `json:"length"`
	CompletedLength int64  `json:"completedLength"`
	Selected        bool   `json:"selected"`
}

// Storage manages multi-file disk I/O, piece verification, selective downloads, and fast-resume state.
type Storage struct {
	meta      *Metainfo
	baseDir   string
	allocMode string
	resumePath string

	mu            sync.RWMutex
	files         []*os.File
	filePaths     []string
	selected      []bool // per file
	have          []bool // per piece
	wantPiece     []bool // per piece (overlaps any selected file)
	haveCount       int
	haveWantedCount int
	wantCount     int
	completedBytes int64
	selectedBytes  int64
	fileCompleted []int64 // per file completed bytes (approximate from completed pieces)
	closed        bool
	maxOpenFiles  int
	openOrder     []int // FIFO/LRU order of open file indices when maxOpenFiles > 0
}

// StorageOptions configures multi-file BitTorrent storage behavior.
type StorageOptions struct {
	AllocMode      string
	SelectFile     string
	IndexOut       map[int]string // 1-based file index -> custom output path
	HashCheckSeed  *bool          // nil or true = hash-check existing files; false = trust existing full-size files
	SeedUnverified bool           // true = mark all pieces have if files exist with expected sizes (no hashing)
	MaxOpenFiles   int            // > 0 caps simultaneously open file descriptors
	HashCheckOnly  bool           // true = verify existing files only without creating/allocating missing files
}

// OpenStorage initializes multi-file storage for meta under baseDir.
func OpenStorage(meta *Metainfo, baseDir string, allocMode string, selectFileSpec string) (*Storage, error) {
	return OpenStorageWithOptions(meta, baseDir, StorageOptions{
		AllocMode:  allocMode,
		SelectFile: selectFileSpec,
	})
}

// OpenStorageWithOptions initializes multi-file storage with full aria2c-compatible options.
func OpenStorageWithOptions(meta *Metainfo, baseDir string, opts StorageOptions) (*Storage, error) {
	if baseDir == "" {
		baseDir = "."
	}
	if err := os.MkdirAll(baseDir, 0o755); err != nil {
		return nil, fmt.Errorf("bt: mkdir %s: %w", baseDir, err)
	}
	sel, err := ParseSelectFile(opts.SelectFile, len(meta.Files))
	if err != nil {
		return nil, err
	}

	s := &Storage{
		meta:          meta,
		baseDir:       baseDir,
		allocMode:     opts.AllocMode,
		resumePath:    filepath.Join(baseDir, "."+meta.InfoHash.Hex()+".gdl.bt"),
		files:         make([]*os.File, len(meta.Files)),
		filePaths:     make([]string, len(meta.Files)),
		selected:      sel,
		have:          make([]bool, meta.NumPieces()),
		wantPiece:     make([]bool, meta.NumPieces()),
		fileCompleted: make([]int64, len(meta.Files)),
		maxOpenFiles:  opts.MaxOpenFiles,
	}

	for i, fs := range meta.Files {
		if custom, ok := opts.IndexOut[i+1]; ok && strings.TrimSpace(custom) != "" {
			if filepath.IsAbs(custom) {
				s.filePaths[i] = custom
			} else {
				s.filePaths[i] = filepath.Join(baseDir, custom)
			}
		} else {
			s.filePaths[i] = filepath.Join(append([]string{baseDir}, fs.Path...)...)
		}
	}
	s.recomputeWantPiecesLocked()

	skipHashCheck := opts.SeedUnverified || (opts.HashCheckSeed != nil && !*opts.HashCheckSeed)
	if opts.SeedUnverified {
		allExist := len(s.filePaths) > 0
		for i, p := range s.filePaths {
			st, err := os.Stat(p)
			if err != nil || st.Size() < meta.Files[i].Length {
				allExist = false
				break
			}
		}
		if allExist {
			for p := range s.have {
				s.have[p] = true
			}
		}
	} else if !s.loadResumeLocked() {
		// Check if any target files already exist on disk (e.g. seeding or resuming without .gdl.bt).
		anyExisting := false
		for i, p := range s.filePaths {
			if st, err := os.Stat(p); err == nil && st.Size() > 0 {
				if meta.Files[i].Length > 0 {
					anyExisting = true
					break
				}
			}
		}
		if anyExisting {
			if skipHashCheck {
				allFull := true
				for i, p := range s.filePaths {
					if st, err := os.Stat(p); err != nil || st.Size() < meta.Files[i].Length {
						allFull = false
						break
					}
				}
				if allFull {
					for p := range s.have {
						s.have[p] = true
					}
				} else {
					s.verifyExistingFilesLocked()
				}
			} else {
				s.verifyExistingFilesLocked()
			}
		}
	}

	// Open and preallocate selected files (unless hash-check-only).
	if !opts.HashCheckOnly {
		if err := s.ensureSelectedFilesOpenLocked(); err != nil {
			s.Close()
			return nil, err
		}
	}
	s.recomputeStatsLocked()
	return s, nil
}

func (s *Storage) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil
	}
	s.closed = true
	_ = s.saveResumeLocked(0)
	var firstErr error
	for i, f := range s.files {
		if f != nil {
			if err := f.Close(); err != nil && firstErr == nil {
				firstErr = err
			}
			s.files[i] = nil
		}
	}
	return firstErr
}

// PrimaryPath returns the root file path (single-file) or root directory path (multi-file).
func (s *Storage) PrimaryPath() string {
	if !s.meta.IsMultiFile && len(s.filePaths) > 0 {
		return s.filePaths[0]
	}
	return filepath.Join(s.baseDir, s.meta.Name)
}

func (s *Storage) ensureFileOpenLocked(idx int) (*os.File, error) {
	if s.files[idx] != nil {
		return s.files[idx], nil
	}
	if s.maxOpenFiles > 0 && len(s.openOrder) >= s.maxOpenFiles {
		evict := s.openOrder[0]
		s.openOrder = s.openOrder[1:]
		if old := s.files[evict]; old != nil {
			_ = old.Close()
			s.files[evict] = nil
		}
	}
	p := s.filePaths[idx]
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(p, os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return nil, err
	}
	targetLen := s.meta.Files[idx].Length
	if targetLen > 0 {
		if st, err := f.Stat(); err == nil && st.Size() < targetLen {
			mode := s.allocMode
			if mode == "" {
				mode = "prealloc"
			}
			if mode != "none" {
				_ = engine.PreallocateFile(f, targetLen, mode)
			}
		}
	}
	s.files[idx] = f
	if s.maxOpenFiles > 0 {
		s.openOrder = append(s.openOrder, idx)
	}
	return f, nil
}

func (s *Storage) ensureSelectedFilesOpenLocked() error {
	for i, sel := range s.selected {
		if !sel {
			continue
		}
		if _, err := s.ensureFileOpenLocked(i); err != nil {
			return err
		}
	}
	return nil
}

func (s *Storage) recomputeWantPiecesLocked() {
	numPieces := s.meta.NumPieces()
	pieceLen := s.meta.PieceLength
	for i := range s.wantPiece {
		s.wantPiece[i] = false
	}
	for fi, fs := range s.meta.Files {
		if !s.selected[fi] || fs.Length == 0 {
			continue
		}
		first := int(fs.Offset / pieceLen)
		last := int((fs.Offset + fs.Length - 1) / pieceLen)
		if last >= numPieces {
			last = numPieces - 1
		}
		for p := first; p <= last; p++ {
			s.wantPiece[p] = true
		}
	}
}

func (s *Storage) recomputeStatsLocked() {
	s.haveCount = 0
	s.haveWantedCount = 0
	s.wantCount = 0
	s.completedBytes = 0
	s.selectedBytes = 0
	for i := range s.fileCompleted {
		s.fileCompleted[i] = 0
	}
	for i, sel := range s.selected {
		if sel {
			s.selectedBytes += s.meta.Files[i].Length
		}
	}
	pieceLen := s.meta.PieceLength
	for p, h := range s.have {
		if s.wantPiece[p] {
			s.wantCount++
			if h {
				s.haveWantedCount++
			}
		}
		if h {
			s.haveCount++
			if s.wantPiece[p] {
				// Attribute completed bytes accurately to overlapping files.
				pStart := int64(p) * pieceLen
				pEnd := pStart + s.meta.PieceSize(p)
				for fi, fs := range s.meta.Files {
					fStart := fs.Offset
					fEnd := fStart + fs.Length
					if fEnd <= pStart {
						continue
					}
					if fStart >= pEnd {
						break
					}
					ovStart := max(pStart, fStart)
					ovEnd := min(pEnd, fEnd)
					if ovEnd > ovStart {
						s.fileCompleted[fi] += ovEnd - ovStart
						if s.selected[fi] {
							s.completedBytes += ovEnd - ovStart
						}
					}
				}
			}
		}
	}
}

// WritePiece verifies the SHA-1 hash of data for piece index and writes it to disk in a single pass.
func (s *Storage) WritePiece(index int, data []byte) error {
	expectedLen := s.meta.PieceSize(index)
	if int64(len(data)) != expectedLen {
		return fmt.Errorf("bt: piece %d length mismatch: got %d want %d", index, len(data), expectedLen)
	}
	sum := sha1.Sum(data)
	if sum != s.meta.Pieces[index] {
		return fmt.Errorf("bt: piece %d hash mismatch", index)
	}

	// Write piece bytes across the file(s) it spans.
	pieceStart := int64(index) * s.meta.PieceLength
	pieceEnd := pieceStart + expectedLen

	// Resolve open file handles under lock, then perform pwrite64 (WriteAt) lock-free in parallel!
	type writeOp struct {
		f       *os.File
		path    string
		slice   []byte
		fileOff int64
	}
	var opsBuf [4]writeOp
	ops := opsBuf[:0]

	s.mu.RLock()
	if s.closed {
		s.mu.RUnlock()
		return errors.New("bt: storage closed")
	}
	needOpen := false
	for fi, fs := range s.meta.Files {
		fStart := fs.Offset
		fEnd := fStart + fs.Length
		if fEnd <= pieceStart {
			continue
		}
		if fStart >= pieceEnd {
			break
		}
		ovStart := max(pieceStart, fStart)
		ovEnd := min(pieceEnd, fEnd)
		if ovEnd <= ovStart || !s.selected[fi] {
			continue
		}
		f := s.files[fi]
		if f == nil {
			needOpen = true
			break
		}
		bufOff := ovStart - pieceStart
		ops = append(ops, writeOp{
			f:       f,
			path:    s.filePaths[fi],
			slice:   data[bufOff : bufOff+(ovEnd-ovStart)],
			fileOff: ovStart - fStart,
		})
	}
	s.mu.RUnlock()

	if needOpen {
		ops = ops[:0]
		s.mu.Lock()
		if s.closed {
			s.mu.Unlock()
			return errors.New("bt: storage closed")
		}
		for fi, fs := range s.meta.Files {
			fStart := fs.Offset
			fEnd := fStart + fs.Length
			if fEnd <= pieceStart {
				continue
			}
			if fStart >= pieceEnd {
				break
			}
			ovStart := max(pieceStart, fStart)
			ovEnd := min(pieceEnd, fEnd)
			if ovEnd <= ovStart || !s.selected[fi] {
				continue
			}
			f, err := s.ensureFileOpenLocked(fi)
			if err != nil {
				s.mu.Unlock()
				return err
			}
			bufOff := ovStart - pieceStart
			ops = append(ops, writeOp{
				f:       f,
				path:    s.filePaths[fi],
				slice:   data[bufOff : bufOff+(ovEnd-ovStart)],
				fileOff: ovStart - fStart,
			})
		}
		s.mu.Unlock()
	}

	for _, op := range ops {
		if _, err := op.f.WriteAt(op.slice, op.fileOff); err != nil {
			return fmt.Errorf("bt: write piece %d to %s: %w", index, op.path, err)
		}
	}

	s.mu.Lock()
	if !s.closed && !s.have[index] {
		s.have[index] = true
		s.haveCount++
		if s.wantPiece[index] {
			s.haveWantedCount++
		}
		for fi, fs := range s.meta.Files {
			fStart := fs.Offset
			fEnd := fStart + fs.Length
			if fEnd <= pieceStart {
				continue
			}
			if fStart >= pieceEnd {
				break
			}
			ovStart := max(pieceStart, fStart)
			ovEnd := min(pieceEnd, fEnd)
			if ovEnd > ovStart {
				s.fileCompleted[fi] += ovEnd - ovStart
				if s.selected[fi] {
					s.completedBytes += ovEnd - ovStart
				}
			}
		}
	}
	s.mu.Unlock()
	return nil
}

// ReadBlock reads a sub-piece block from disk for serving upload requests to peers.
func (s *Storage) ReadBlock(index, begin, length int) ([]byte, error) {
	if index < 0 || index >= s.meta.NumPieces() {
		return nil, errors.New("bt: piece index out of range")
	}
	pieceSize := int(s.meta.PieceSize(index))
	if begin < 0 || length <= 0 || begin+length > pieceSize {
		return nil, errors.New("bt: block range out of bounds")
	}
	s.mu.RLock()
	if s.closed || !s.have[index] {
		s.mu.RUnlock()
		return nil, errors.New("bt: piece not available")
	}
	s.mu.RUnlock()

	out := make([]byte, length)
	absStart := int64(index)*s.meta.PieceLength + int64(begin)
	absEnd := absStart + int64(length)

	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil, errors.New("bt: storage closed")
	}

	for fi, fs := range s.meta.Files {
		fStart := fs.Offset
		fEnd := fStart + fs.Length
		if fEnd <= absStart {
			continue
		}
		if fStart >= absEnd {
			break
		}
		ovStart := max(absStart, fStart)
		ovEnd := min(absEnd, fEnd)
		if ovEnd <= ovStart {
			continue
		}
		f, err := s.ensureFileOpenLocked(fi)
		if err != nil {
			return nil, err
		}
		bufOff := ovStart - absStart
		fileOff := ovStart - fStart
		n, err := f.ReadAt(out[bufOff:bufOff+(ovEnd-ovStart)], fileOff)
		if err != nil && err != io.EOF {
			return nil, err
		}
		if int64(n) < ovEnd-ovStart {
			return nil, io.ErrUnexpectedEOF
		}
	}
	return out, nil
}

func (s *Storage) verifyExistingFilesLocked() {
	numPieces := s.meta.NumPieces()
	if numPieces == 0 {
		return
	}
	// Open existing files read-only for verification.
	opened := make([]*os.File, len(s.meta.Files))
	defer func() {
		for _, f := range opened {
			if f != nil {
				f.Close()
			}
		}
	}()
	for i, p := range s.filePaths {
		f, err := os.Open(p)
		if err == nil {
			opened[i] = f
		}
	}

	workers := runtime.NumCPU()
	if workers > 8 {
		workers = 8
	}
	if workers < 1 {
		workers = 1
	}
	jobs := make(chan int, workers*4)
	var wg sync.WaitGroup
	var resMu sync.Mutex

	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			buf := make([]byte, s.meta.PieceLength)
			for idx := range jobs {
				pSize := s.meta.PieceSize(idx)
				pStart := int64(idx) * s.meta.PieceLength
				pEnd := pStart + pSize
				ok := true
				for fi, fs := range s.meta.Files {
					fStart := fs.Offset
					fEnd := fStart + fs.Length
					if fEnd <= pStart {
						continue
					}
					if fStart >= pEnd {
						break
					}
					ovStart := max(pStart, fStart)
					ovEnd := min(pEnd, fEnd)
					if opened[fi] == nil {
						ok = false
						break
					}
					n, err := opened[fi].ReadAt(buf[ovStart-pStart:ovEnd-pStart], ovStart-fStart)
					if (err != nil && err != io.EOF) || int64(n) < ovEnd-ovStart {
						ok = false
						break
					}
				}
				if ok && sha1.Sum(buf[:pSize]) == s.meta.Pieces[idx] {
					resMu.Lock()
					s.have[idx] = true
					resMu.Unlock()
				}
			}
		}()
	}
	for p := 0; p < numPieces; p++ {
		jobs <- p
	}
	close(jobs)
	wg.Wait()
}

// HasPiece reports whether piece index is verified on disk.
func (s *Storage) HasPiece(index int) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if index < 0 || index >= len(s.have) {
		return false
	}
	return s.have[index]
}

// WantPiece reports whether piece index is needed (selected and not yet downloaded).
func (s *Storage) WantPiece(index int) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if index < 0 || index >= len(s.have) {
		return false
	}
	return s.wantPiece[index] && !s.have[index]
}

// IsComplete reports whether all wanted pieces have been verified (O(1)).
func (s *Storage) IsComplete() bool {
	s.mu.RLock()
	done := s.haveWantedCount >= s.wantCount
	s.mu.RUnlock()
	return done
}

// NeededPieces returns a slice of piece indices that are wanted and not yet verified.
func (s *Storage) NeededPieces() []int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]int, 0, max(0, s.wantCount-s.haveWantedCount))
	for i, want := range s.wantPiece {
		if want && !s.have[i] {
			out = append(out, i)
		}
	}
	return out
}

// BitfieldBytes returns the standard BEP 3 bitfield byte slice.
func (s *Storage) BitfieldBytes() []byte {
	s.mu.RLock()
	defer s.mu.RUnlock()
	n := (len(s.have) + 7) / 8
	bf := make([]byte, n)
	for i, h := range s.have {
		if h {
			bf[i/8] |= 1 << (7 - uint(i%8))
		}
	}
	return bf
}

// BitfieldHex returns the hex-encoded BEP 3 bitfield (used by aria2.tellStatus).
func (s *Storage) BitfieldHex() string {
	return hex.EncodeToString(s.BitfieldBytes())
}

// Progress returns completedBytes, selectedBytes, haveCount, wantCount.
func (s *Storage) Progress() (completed int64, total int64, havePieces int, wantPieces int) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.completedBytes, s.selectedBytes, s.haveCount, s.wantCount
}

// FilesProgress returns a snapshot of all files in the torrent.
func (s *Storage) FilesProgress() []FileProgress {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]FileProgress, len(s.meta.Files))
	for i, fs := range s.meta.Files {
		comp := s.fileCompleted[i]
		if comp > fs.Length {
			comp = fs.Length
		}
		out[i] = FileProgress{
			Index:           fs.Index,
			Path:            s.filePaths[i],
			Length:          fs.Length,
			CompletedLength: comp,
			Selected:        s.selected[i],
		}
	}
	return out
}

// SetSelectedFiles updates the selected file set dynamically (live selective download).
func (s *Storage) SetSelectedFiles(spec string) error {
	sel, err := ParseSelectFile(spec, len(s.meta.Files))
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.selected = sel
	s.recomputeWantPiecesLocked()
	if err := s.ensureSelectedFilesOpenLocked(); err != nil {
		return err
	}
	s.recomputeStatsLocked()
	_ = s.saveResumeLocked(0)
	return nil
}

// SaveResume persists the fast-resume bitfield and upload counter to disk.
func (s *Storage) SaveResume(uploaded int64) error {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.saveResumeLocked(uploaded)
}

const resumeMagic = "GDLBT01\n"

func (s *Storage) saveResumeLocked(uploaded int64) error {
	if s.resumePath == "" {
		return nil
	}
	bfLen := (len(s.have) + 7) / 8
	selLen := (len(s.selected) + 7) / 8
	buf := make([]byte, 8+20+8+4+bfLen+4+selLen)
	copy(buf[0:8], resumeMagic)
	copy(buf[8:28], s.meta.InfoHash[:])
	binary.BigEndian.PutUint64(buf[28:36], uint64(uploaded))
	binary.BigEndian.PutUint32(buf[36:40], uint32(len(s.have)))
	for i, h := range s.have {
		if h {
			buf[40+i/8] |= 1 << (7 - uint(i%8))
		}
	}
	off := 40 + bfLen
	binary.BigEndian.PutUint32(buf[off:off+4], uint32(len(s.selected)))
	off += 4
	for i, sel := range s.selected {
		if sel {
			buf[off+i/8] |= 1 << (7 - uint(i%8))
		}
	}
	tmp := s.resumePath + ".tmp"
	if err := os.WriteFile(tmp, buf, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, s.resumePath)
}

func (s *Storage) loadResumeLocked() bool {
	data, err := os.ReadFile(s.resumePath)
	if err != nil || len(data) < 44 {
		return false
	}
	if string(data[0:8]) != resumeMagic {
		return false
	}
	var ih InfoHash
	copy(ih[:], data[8:28])
	if ih != s.meta.InfoHash {
		return false
	}
	numPieces := int(binary.BigEndian.Uint32(data[36:40]))
	if numPieces != len(s.have) {
		return false
	}
	bfLen := (numPieces + 7) / 8
	if len(data) < 40+bfLen+4 {
		return false
	}
	for i := 0; i < numPieces; i++ {
		if data[40+i/8]&(1<<(7-uint(i%8))) != 0 {
			s.have[i] = true
		}
	}
	// Verify at least one selected file still exists on disk if we claim to have pieces.
	hasAny := false
	for _, h := range s.have {
		if h {
			hasAny = true
			break
		}
	}
	if hasAny {
		foundFile := false
		for _, p := range s.filePaths {
			if _, err := os.Stat(p); err == nil {
				foundFile = true
				break
			}
		}
		if !foundFile {
			for i := range s.have {
				s.have[i] = false
			}
			return false
		}
	}
	return true
}

// RemoveResume deletes the fast-resume file (called when download is completely done and not seeding).
func (s *Storage) RemoveResume() {
	_ = os.Remove(s.resumePath)
}
// RemoveUnselectedFiles deletes any unselected torrent files that exist on disk.
func (s *Storage) RemoveUnselectedFiles() {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i, sel := range s.selected {
		if sel {
			continue
		}
		if f := s.files[i]; f != nil {
			_ = f.Close()
			s.files[i] = nil
		}
		if p := s.filePaths[i]; p != "" {
			_ = os.Remove(p)
		}
	}
}
