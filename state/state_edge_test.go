package state

import (
	"bytes"
	"encoding/binary"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestControlPathAndRemove(t *testing.T) {
	if got := ControlPath("/tmp/foo.bin"); got != "/tmp/foo.bin.gdl" {
		t.Fatalf("ControlPath = %q, want /tmp/foo.bin.gdl", got)
	}
	if got := Aria2ControlPath("/tmp/foo.bin"); got != "/tmp/foo.bin.aria2" {
		t.Fatalf("Aria2ControlPath = %q, want /tmp/foo.bin.aria2", got)
	}
	dir := t.TempDir()
	missing := filepath.Join(dir, "nope.gdl")
	if err := Remove(missing); err != nil {
		t.Fatalf("Remove(missing) = %v, want nil", err)
	}
	existing := filepath.Join(dir, "ok.gdl")
	if err := os.WriteFile(existing, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := Remove(existing); err != nil {
		t.Fatalf("Remove(existing) = %v", err)
	}
	if _, err := os.Stat(existing); !os.IsNotExist(err) {
		t.Fatalf("file still exists after Remove")
	}

	// RemoveAll removes both .gdl and .aria2 sidecars.
	outPath := filepath.Join(dir, "both.bin")
	if err := os.WriteFile(ControlPath(outPath), []byte("g"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(Aria2ControlPath(outPath), []byte("a"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := RemoveAll(outPath); err != nil {
		t.Fatalf("RemoveAll = %v", err)
	}
	if _, err := os.Stat(ControlPath(outPath)); !os.IsNotExist(err) {
		t.Fatal(".gdl still exists after RemoveAll")
	}
	if _, err := os.Stat(Aria2ControlPath(outPath)); !os.IsNotExist(err) {
		t.Fatal(".aria2 still exists after RemoveAll")
	}
}

func TestLoadForPrecedenceAndFallback(t *testing.T) {
	dir := t.TempDir()
	outPath := filepath.Join(dir, "sample.bin")

	// Neither exists -> os.ErrNotExist.
	if _, _, err := LoadFor(outPath); !os.IsNotExist(err) {
		t.Fatalf("LoadFor(none) err = %v, want os.ErrNotExist", err)
	}

	// Only .aria2 exists -> loads .aria2.
	aria2CF := &ControlFile{
		TotalSize: 2 * DefaultPieceLength,
		Completed: []Range{{Start: 0, End: DefaultPieceLength}},
	}
	if err := Save(Aria2ControlPath(outPath), aria2CF); err != nil {
		t.Fatal(err)
	}
	loaded, matched, err := LoadFor(outPath)
	if err != nil {
		t.Fatalf("LoadFor(.aria2 fallback) err = %v", err)
	}
	if matched != Aria2ControlPath(outPath) || CompletedBytes(loaded.Completed) != DefaultPieceLength {
		t.Fatalf("LoadFor(.aria2) matched=%q completed=%d", matched, CompletedBytes(loaded.Completed))
	}

	// When both .gdl and .aria2 exist, .gdl takes precedence.
	gdlCF := &ControlFile{
		TotalSize: 2 * DefaultPieceLength,
		Completed: []Range{{Start: 0, End: 2 * DefaultPieceLength}},
	}
	if err := Save(ControlPath(outPath), gdlCF); err != nil {
		t.Fatal(err)
	}
	loaded, matched, err = LoadFor(outPath)
	if err != nil {
		t.Fatalf("LoadFor(.gdl precedence) err = %v", err)
	}
	if matched != ControlPath(outPath) || CompletedBytes(loaded.Completed) != 2*DefaultPieceLength {
		t.Fatalf("LoadFor(.gdl) matched=%q completed=%d", matched, CompletedBytes(loaded.Completed))
	}
}

func TestLoadEdgeCases(t *testing.T) {
	dir := t.TempDir()

	// Missing file returns os.ErrNotExist
	_, err := Load(filepath.Join(dir, "absent.gdl"))
	if !os.IsNotExist(err) {
		t.Fatalf("Load(missing) err = %v, want os.ErrNotExist", err)
	}

	// Empty file
	emptyPath := filepath.Join(dir, "empty.gdl")
	if err := os.WriteFile(emptyPath, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(emptyPath); err == nil || !strings.Contains(err.Error(), "empty control file") {
		t.Fatalf("Load(empty) err = %v", err)
	}

	// Legacy JSON format is rejected (binary v1 bitfield only)
	jsonPath := filepath.Join(dir, "legacy.gdl")
	if err := os.WriteFile(jsonPath, []byte(`{"version":1,"total_size":100,"completed":[{"s":0,"e":50}]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(jsonPath); err == nil {
		t.Fatal("expected error for legacy JSON control file")
	}
}

func TestSaveErrorsAndNestedDir(t *testing.T) {
	dir := t.TempDir()
	nested := filepath.Join(dir, "sub", "dir", "file.bin.gdl")

	// Negative total size rejected
	if err := Save(nested, &ControlFile{TotalSize: -5}); err == nil {
		t.Fatal("expected error for negative TotalSize")
	}

	// Auto-creates parent directory, defaults PieceLength, leaves no .tmp.* files
	cf := &ControlFile{
		TotalSize: 2 * DefaultPieceLength,
		Completed: []Range{{Start: 0, End: DefaultPieceLength}},
	}
	if err := Save(nested, cf); err != nil {
		t.Fatalf("Save(nested) error: %v", err)
	}
	if cf.PieceLength != DefaultPieceLength {
		t.Fatalf("PieceLength = %d, want %d", cf.PieceLength, DefaultPieceLength)
	}
	entries, err := os.ReadDir(filepath.Dir(nested))
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.Contains(e.Name(), ".tmp.") {
			t.Fatalf("leftover temp file: %s", e.Name())
		}
	}
}

func TestEncodeDecodeAria2BinaryEdgeCases(t *testing.T) {
	t.Run("zero byte file", func(t *testing.T) {
		raw, err := EncodeAria2Binary(&ControlFile{TotalSize: 0})
		if err != nil {
			t.Fatalf("Encode 0-byte: %v", err)
		}
		dec, err := DecodeAria2Binary(raw)
		if err != nil {
			t.Fatalf("Decode 0-byte: %v", err)
		}
		if dec.TotalSize != 0 || len(dec.Completed) != 0 {
			t.Fatalf("decoded 0-byte = %+v", dec)
		}
	})

	t.Run("multi-byte bitfield and non-aligned tail piece and sub-block", func(t *testing.T) {
		// 10 pieces of 64 KiB + 5000 byte tail piece = 660,360 bytes
		pieceLen := int64(64 << 10)
		totalSize := 10*pieceLen + 5000
		cf := &ControlFile{
			PieceLength: pieceLen,
			TotalSize:   totalSize,
			Completed: []Range{
				{Start: 0, End: pieceLen},                     // piece 0 full
				{Start: 8 * pieceLen, End: 9 * pieceLen},      // piece 8 full (2nd bitfield byte!)
				{Start: 9 * pieceLen, End: 9*pieceLen + 1000}, // <16 KiB partial sub-block -> ignored by 16KiB granularity
				{Start: 2 * pieceLen, End: 2*pieceLen + 32768}, // piece 2 first 2 sub-blocks (32 KiB)
				{Start: 10 * pieceLen, End: totalSize},         // non-aligned tail piece full
			},
		}
		raw, err := EncodeAria2Binary(cf)
		if err != nil {
			t.Fatalf("Encode: %v", err)
		}
		dec, err := DecodeAria2Binary(raw)
		if err != nil {
			t.Fatalf("Decode: %v", err)
		}
		want := []Range{
			{Start: 0, End: pieceLen},
			{Start: 2 * pieceLen, End: 2*pieceLen + 32768},
			{Start: 8 * pieceLen, End: 9 * pieceLen},
			{Start: 10 * pieceLen, End: totalSize},
		}
		if len(dec.Completed) != len(want) {
			t.Fatalf("decoded completed = %+v, want %+v", dec.Completed, want)
		}
		for i := range want {
			if dec.Completed[i] != want[i] {
				t.Fatalf("completed[%d] = %+v, want %+v", i, dec.Completed[i], want[i])
			}
		}
	})

	t.Run("non-zero info_hash is skipped cleanly", func(t *testing.T) {
		var buf bytes.Buffer
		_ = binary.Write(&buf, binary.BigEndian, uint16(1))
		_ = binary.Write(&buf, binary.BigEndian, uint32(0))
		_ = binary.Write(&buf, binary.BigEndian, uint32(20)) // 20-byte info_hash
		buf.Write(bytes.Repeat([]byte{0xAB}, 20))
		_ = binary.Write(&buf, binary.BigEndian, uint32(65536))
		_ = binary.Write(&buf, binary.BigEndian, uint64(65536))
		_ = binary.Write(&buf, binary.BigEndian, uint64(0))
		_ = binary.Write(&buf, binary.BigEndian, uint32(1))
		buf.WriteByte(0x80)
		// Omit numInflight (EOF is allowed)

		dec, err := DecodeAria2Binary(buf.Bytes())
		if err != nil {
			t.Fatalf("Decode with info_hash + EOF numInflight failed: %v", err)
		}
		if len(dec.Completed) != 1 || dec.Completed[0] != (Range{Start: 0, End: 65536}) {
			t.Fatalf("decoded = %+v", dec)
		}
	})

	t.Run("corrupt and truncated streams", func(t *testing.T) {
		valid, err := EncodeAria2Binary(&ControlFile{
			PieceLength: 65536,
			TotalSize:   200000,
			Completed:   []Range{{Start: 0, End: 32768}}, // has 1 inflight piece
		})
		if err != nil {
			t.Fatal(err)
		}
		// Truncate at every byte boundary before the full payload (except exact end of bitfield where numInflight EOF is valid)
		for cut := 0; cut < len(valid); cut++ {
			if cut == 35 { // exact end of bitfield right before numInflight (4B) -> EOF allowed
				continue
			}
			if _, err := DecodeAria2Binary(valid[:cut]); err == nil {
				t.Errorf("DecodeAria2Binary(truncated at %d/%d) expected error, got nil", cut, len(valid))
			}
		}

		// Unsupported version
		badVer := append([]byte(nil), valid...)
		binary.BigEndian.PutUint16(badVer[0:2], 2)
		if _, err := DecodeAria2Binary(badVer); err == nil {
			t.Error("expected error for version 2")
		}

		// piece_length == 0
		zeroPiece := append([]byte(nil), valid...)
		binary.BigEndian.PutUint32(zeroPiece[10:14], 0)
		if _, err := DecodeAria2Binary(zeroPiece); err == nil {
			t.Error("expected error for piece_length=0")
		}

		// bfLen exceeds remaining bytes
		badBFLen := append([]byte(nil), valid...)
		binary.BigEndian.PutUint32(badBFLen[30:34], 999999)
		if _, err := DecodeAria2Binary(badBFLen); err == nil {
			t.Error("expected error for oversized bitfield_len")
		}

		// inflight subBFLen exceeds remaining bytes
		badSubBF := append([]byte(nil), valid...)
		// offset of subBFLen: 34 + 1 (bitfield) + 4 (numInflight) + 4 (idx) + 4 (length) = 47
		binary.BigEndian.PutUint32(badSubBF[47:51], 999999)
		if _, err := DecodeAria2Binary(badSubBF); err == nil {
			t.Error("expected error for oversized subBFLen")
		}
	})
}

func TestMergeMissingCompletedRangesEdgeCases(t *testing.T) {
	if got := MergeRanges(nil); len(got) != 0 {
		t.Fatalf("MergeRanges(nil) = %+v", got)
	}
	if got := MergeRanges([]Range{{Start: 5, End: 5}}); len(got) != 0 {
		t.Fatalf("MergeRanges(degenerate single) = %+v", got)
	}
	if got := MergeRanges([]Range{{Start: 10, End: 5}, {Start: 3, End: 3}}); len(got) != 0 {
		t.Fatalf("MergeRanges(all invalid) = %+v", got)
	}
	// Contained sub-range, identical starts, adjacent, unsorted
	merged := MergeRanges([]Range{
		{Start: 10, End: 50},
		{Start: 10, End: 20},
		{Start: 25, End: 30},
		{Start: 50, End: 60},
		{Start: 0, End: 5},
		{Start: 5, End: 5}, // invalid
	})
	wantMerged := []Range{{Start: 0, End: 5}, {Start: 10, End: 60}}
	if len(merged) != len(wantMerged) || merged[0] != wantMerged[0] || merged[1] != wantMerged[1] {
		t.Fatalf("MergeRanges = %+v, want %+v", merged, wantMerged)
	}

	if got := MissingRanges(0, merged); got != nil {
		t.Fatalf("MissingRanges(0) = %+v", got)
	}
	if got := MissingRanges(-10, merged); got != nil {
		t.Fatalf("MissingRanges(-10) = %+v", got)
	}
	// Completed exceeding totalSize
	miss := MissingRanges(55, []Range{{Start: 10, End: 100}})
	if len(miss) != 1 || miss[0] != (Range{Start: 0, End: 10}) {
		t.Fatalf("MissingRanges(exceeding) = %+v", miss)
	}
	// Full coverage
	if got := MissingRanges(100, []Range{{Start: 0, End: 100}}); len(got) != 0 {
		t.Fatalf("MissingRanges(full) = %+v", got)
	}

	if got := CompletedBytes([]Range{{Start: 0, End: 20}, {Start: 10, End: 30}, {Start: 50, End: 60}}); got != 40 {
		t.Fatalf("CompletedBytes = %d, want 40", got)
	}
}
