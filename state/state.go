package state

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"time"
)

const (
	// Aria2ControlVersion is the binary version number used by aria2c (.aria2 v1).
	Aria2ControlVersion uint16 = 1
	// DefaultPieceLength matches aria2c's default 1 MiB piece length.
	DefaultPieceLength int64 = 1 << 20
	// SubBlockSize matches aria2c's 16 KiB in-flight piece block length.
	SubBlockSize int64 = 16 << 10
	// DefaultControlExt is the default sidecar control-file extension written by gdl.
	DefaultControlExt = ".gdl"
	// Aria2ControlExt is the aria2c sidecar control-file extension also supported on resume.
	Aria2ControlExt = ".aria2"
	// MaxControlFileSize bounds control file reads to prevent accidental OOM if passed a non-control file.
	MaxControlFileSize int64 = 16 << 20
)

// Range represents an inclusive-exclusive byte range [Start, End).
type Range struct {
	Start int64
	End   int64
}

// ControlFile stores atomic resume state for an in-progress download.
// Save writes aria2c's native binary v1 bitfield control-file format (defaulting
// to the .gdl sidecar extension, while also loading .aria2 sidecar files).
type ControlFile struct {
	Version      int
	URIs         []string
	OutPath      string
	PieceLength  int64
	TotalSize    int64
	ETag         string
	LastModified string
	Completed    []Range
	UpdatedAt    time.Time
}

// ControlPath returns the default sidecar control file path (<outPath>.gdl).
func ControlPath(outPath string) string {
	return outPath + DefaultControlExt
}

// Aria2ControlPath returns the aria2c sidecar control file path (<outPath>.aria2).
func Aria2ControlPath(outPath string) string {
	return outPath + Aria2ControlExt
}

// LoadFor loads the control file for outPath, checking <outPath>.gdl first and
// falling back to <outPath>.aria2. It returns the parsed control file and the
// matched control file path, or os.ErrNotExist if neither file exists.
func LoadFor(outPath string) (*ControlFile, string, error) {
	gdlPath := ControlPath(outPath)
	cf, err := Load(gdlPath)
	if err == nil {
		return cf, gdlPath, nil
	}
	if !os.IsNotExist(err) {
		return nil, gdlPath, err
	}
	aria2Path := Aria2ControlPath(outPath)
	cf, err = Load(aria2Path)
	if err == nil {
		return cf, aria2Path, nil
	}
	if !os.IsNotExist(err) {
		return nil, aria2Path, err
	}
	return nil, "", os.ErrNotExist
}

// Load reads and parses an aria2c binary v1 bitfield control file (.gdl or .aria2).
// Returns os.ErrNotExist if absent.
func Load(path string) (*ControlFile, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if info.Size() > MaxControlFileSize {
		return nil, fmt.Errorf("control file %s exceeds maximum allowed size (%d bytes)", path, MaxControlFileSize)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	if len(data) == 0 {
		return nil, fmt.Errorf("empty control file %s", path)
	}
	return DecodeAria2Binary(data)
}

// Save atomically writes the control file in aria2c's native binary v1 bitfield format via temp file + rename.
func Save(path string, cf *ControlFile) error {
	if cf.PieceLength <= 0 {
		cf.PieceLength = DefaultPieceLength
	}
	cf.Version = int(Aria2ControlVersion)
	cf.UpdatedAt = time.Now().UTC()
	cf.Completed = MergeRanges(cf.Completed)

	data, err := EncodeAria2Binary(cf)
	if err != nil {
		return err
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp := fmt.Sprintf("%s.tmp.%d", path, time.Now().UnixNano())
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

// EncodeAria2Binary encodes ControlFile into aria2c's exact binary v1 (.aria2) format:
//
//	VERSION (2B) | EXT (4B) | INFO_HASH_LEN (4B) | INFO_HASH |
//	PIECE_LENGTH (4B) | TOTAL_LENGTH (8B) | UPLOAD_LENGTH (8B) |
//	BITFIELD_LEN (4B) | BITFIELD | NUM_INFLIGHT_PIECES (4B) |
//	[INDEX (4B) | LENGTH (4B) | SUB_BITFIELD_LEN (4B) | SUB_BITFIELD]...
func EncodeAria2Binary(cf *ControlFile) ([]byte, error) {
	if cf.TotalSize < 0 {
		return nil, fmt.Errorf("invalid negative total size: %d", cf.TotalSize)
	}
	pieceLen := cf.PieceLength
	if pieceLen <= 0 {
		pieceLen = DefaultPieceLength
	}
	completed := MergeRanges(cf.Completed)

	var numPieces int64
	if cf.TotalSize > 0 {
		numPieces = (cf.TotalSize + pieceLen - 1) / pieceLen
	}
	bfLen := int((numPieces + 7) / 8)
	bitfield := make([]byte, bfLen)

	type inflightPiece struct {
		index  uint32
		length uint32
		bf     []byte
	}
	var inflight []inflightPiece

	for i := int64(0); i < numPieces; i++ {
		pStart := i * pieceLen
		pEnd := pStart + pieceLen
		if pEnd > cf.TotalSize {
			pEnd = cf.TotalSize
		}
		if rangeFullyCovered(completed, pStart, pEnd) {
			bitfield[i/8] |= 0x80 >> uint(i%8)
			continue
		}
		if !rangeOverlapsAny(completed, pStart, pEnd) {
			continue
		}
		// Partial piece: encode 16 KiB sub-blocks as an aria2c in-flight piece.
		pLen := pEnd - pStart
		numBlocks := (pLen + SubBlockSize - 1) / SubBlockSize
		subBF := make([]byte, (numBlocks+7)/8)
		anySet := false
		for b := int64(0); b < numBlocks; b++ {
			bStart := pStart + b*SubBlockSize
			bEnd := bStart + SubBlockSize
			if bEnd > pEnd {
				bEnd = pEnd
			}
			if rangeFullyCovered(completed, bStart, bEnd) {
				subBF[b/8] |= 0x80 >> uint(b%8)
				anySet = true
			}
		}
		if anySet {
			inflight = append(inflight, inflightPiece{
				index:  uint32(i),
				length: uint32(pLen),
				bf:     subBF,
			})
		}
	}

	var buf bytes.Buffer
	_ = binary.Write(&buf, binary.BigEndian, Aria2ControlVersion)
	_ = binary.Write(&buf, binary.BigEndian, uint32(0)) // EXT
	_ = binary.Write(&buf, binary.BigEndian, uint32(0)) // INFO_HASH_LEN (non-BT)
	_ = binary.Write(&buf, binary.BigEndian, uint32(pieceLen))
	_ = binary.Write(&buf, binary.BigEndian, uint64(cf.TotalSize))
	_ = binary.Write(&buf, binary.BigEndian, uint64(0)) // UPLOAD_LENGTH
	_ = binary.Write(&buf, binary.BigEndian, uint32(len(bitfield)))
	buf.Write(bitfield)
	_ = binary.Write(&buf, binary.BigEndian, uint32(len(inflight)))
	for _, inf := range inflight {
		_ = binary.Write(&buf, binary.BigEndian, inf.index)
		_ = binary.Write(&buf, binary.BigEndian, inf.length)
		_ = binary.Write(&buf, binary.BigEndian, uint32(len(inf.bf)))
		buf.Write(inf.bf)
	}
	return buf.Bytes(), nil
}

// DecodeAria2Binary parses aria2c's binary v1 (.aria2) control file into a ControlFile.
func DecodeAria2Binary(data []byte) (*ControlFile, error) {
	r := bytes.NewReader(data)
	var ver uint16
	var ext, infoHashLen uint32
	if err := binary.Read(r, binary.BigEndian, &ver); err != nil {
		return nil, fmt.Errorf("read version: %w", err)
	}
	if ver != Aria2ControlVersion {
		return nil, fmt.Errorf("unsupported aria2 control file version: %d", ver)
	}
	if err := binary.Read(r, binary.BigEndian, &ext); err != nil {
		return nil, fmt.Errorf("read ext: %w", err)
	}
	if err := binary.Read(r, binary.BigEndian, &infoHashLen); err != nil {
		return nil, fmt.Errorf("read info_hash_len: %w", err)
	}
	if infoHashLen > 0 {
		if _, err := io.CopyN(io.Discard, r, int64(infoHashLen)); err != nil {
			return nil, fmt.Errorf("skip info_hash: %w", err)
		}
	}

	var pieceLen uint32
	var totalLen, uploadLen uint64
	var bfLen uint32
	if err := binary.Read(r, binary.BigEndian, &pieceLen); err != nil {
		return nil, fmt.Errorf("read piece_length: %w", err)
	}
	if err := binary.Read(r, binary.BigEndian, &totalLen); err != nil {
		return nil, fmt.Errorf("read total_length: %w", err)
	}
	if err := binary.Read(r, binary.BigEndian, &uploadLen); err != nil {
		return nil, fmt.Errorf("read upload_length: %w", err)
	}
	if err := binary.Read(r, binary.BigEndian, &bfLen); err != nil {
		return nil, fmt.Errorf("read bitfield_len: %w", err)
	}
	if pieceLen == 0 {
		return nil, fmt.Errorf("invalid piece_length 0")
	}
	if int64(bfLen) > int64(r.Len()) {
		return nil, fmt.Errorf("bitfield_len %d exceeds file size", bfLen)
	}
	bitfield := make([]byte, bfLen)
	if _, err := io.ReadFull(r, bitfield); err != nil {
		return nil, fmt.Errorf("read bitfield: %w", err)
	}

	pLen := int64(pieceLen)
	tLen := int64(totalLen)
	numPieces := int64(0)
	if tLen > 0 {
		numPieces = (tLen + pLen - 1) / pLen
	}

	var completed []Range
	for i := int64(0); i < numPieces && int(i/8) < len(bitfield); i++ {
		if (bitfield[i/8] & (0x80 >> uint(i%8))) != 0 {
			start := i * pLen
			end := start + pLen
			if end > tLen {
				end = tLen
			}
			completed = append(completed, Range{Start: start, End: end})
		}
	}

	var numInflight uint32
	if err := binary.Read(r, binary.BigEndian, &numInflight); err != nil && err != io.EOF {
		return nil, fmt.Errorf("read num_inflight: %w", err)
	}
	for k := uint32(0); k < numInflight; k++ {
		var idx, length, subBFLen uint32
		if err := binary.Read(r, binary.BigEndian, &idx); err != nil {
			return nil, fmt.Errorf("read inflight index: %w", err)
		}
		if err := binary.Read(r, binary.BigEndian, &length); err != nil {
			return nil, fmt.Errorf("read inflight length: %w", err)
		}
		if err := binary.Read(r, binary.BigEndian, &subBFLen); err != nil {
			return nil, fmt.Errorf("read inflight bitfield_len: %w", err)
		}
		if int64(subBFLen) > int64(r.Len()) {
			return nil, fmt.Errorf("inflight bitfield_len %d exceeds file size", subBFLen)
		}
		subBF := make([]byte, subBFLen)
		if _, err := io.ReadFull(r, subBF); err != nil {
			return nil, fmt.Errorf("read inflight bitfield: %w", err)
		}
		pStart := int64(idx) * pLen
		pEnd := pStart + int64(length)
		if pEnd > tLen {
			pEnd = tLen
		}
		numBlocks := (pEnd - pStart + SubBlockSize - 1) / SubBlockSize
		for b := int64(0); b < numBlocks && int(b/8) < len(subBF); b++ {
			if (subBF[b/8] & (0x80 >> uint(b%8))) != 0 {
				bStart := pStart + b*SubBlockSize
				bEnd := bStart + SubBlockSize
				if bEnd > pEnd {
					bEnd = pEnd
				}
				completed = append(completed, Range{Start: bStart, End: bEnd})
			}
		}
	}

	return &ControlFile{
		Version:     int(ver),
		PieceLength: pLen,
		TotalSize:   tLen,
		Completed:   MergeRanges(completed),
	}, nil
}

func rangeFullyCovered(merged []Range, start, end int64) bool {
	for _, r := range merged {
		if r.Start <= start && r.End >= end {
			return true
		}
		if r.Start > start {
			return false
		}
	}
	return false
}

func rangeOverlapsAny(merged []Range, start, end int64) bool {
	for _, r := range merged {
		if r.End > start && r.Start < end {
			return true
		}
		if r.Start >= end {
			return false
		}
	}
	return false
}

// Remove deletes the control file at path if present.
func Remove(path string) error {
	err := os.Remove(path)
	if os.IsNotExist(err) {
		return nil
	}
	return err
}

// RemoveAll deletes both .gdl and .aria2 sidecar control files for outPath if present.
func RemoveAll(outPath string) error {
	err1 := Remove(ControlPath(outPath))
	err2 := Remove(Aria2ControlPath(outPath))
	if err1 != nil {
		return err1
	}
	return err2
}

// MergeRanges sorts and merges overlapping or adjacent byte ranges.
func MergeRanges(ranges []Range) []Range {
	if len(ranges) <= 1 {
		if len(ranges) == 1 && ranges[0].End <= ranges[0].Start {
			return nil
		}
		return ranges
	}
	valid := make([]Range, 0, len(ranges))
	for _, r := range ranges {
		if r.End > r.Start {
			valid = append(valid, r)
		}
	}
	if len(valid) == 0 {
		return nil
	}
	sort.Slice(valid, func(i, j int) bool {
		if valid[i].Start == valid[j].Start {
			return valid[i].End < valid[j].End
		}
		return valid[i].Start < valid[j].Start
	})
	merged := valid[:1]
	for _, r := range valid[1:] {
		last := &merged[len(merged)-1]
		if r.Start <= last.End {
			if r.End > last.End {
				last.End = r.End
			}
		} else {
			merged = append(merged, r)
		}
	}
	return merged
}

// MissingRanges returns the uncompleted byte ranges in [0, totalSize).
func MissingRanges(totalSize int64, completed []Range) []Range {
	if totalSize <= 0 {
		return nil
	}
	merged := MergeRanges(completed)
	var missing []Range
	var cur int64
	for _, r := range merged {
		if r.Start > cur {
			end := r.Start
			if end > totalSize {
				end = totalSize
			}
			if end > cur {
				missing = append(missing, Range{Start: cur, End: end})
			}
		}
		if r.End > cur {
			cur = r.End
		}
		if cur >= totalSize {
			break
		}
	}
	if cur < totalSize {
		missing = append(missing, Range{Start: cur, End: totalSize})
	}
	return missing
}

// CompletedBytes returns the total number of bytes covered by merged ranges.
func CompletedBytes(completed []Range) int64 {
	var total int64
	for _, r := range MergeRanges(completed) {
		total += r.End - r.Start
	}
	return total
}
