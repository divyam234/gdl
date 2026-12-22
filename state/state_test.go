package state_test

import (
	"encoding/hex"
	"path/filepath"
	"testing"

	"github.com/divyam234/gdl/state"
)

func TestAria2BinaryRoundTripAndInflightSubBlocks(t *testing.T) {
	total := int64(4*1024*1024 + 123456) // 4 MiB + partial tail piece
	orig := &state.ControlFile{
		PieceLength: state.DefaultPieceLength, // 1 MiB
		TotalSize:   total,
		Completed: []state.Range{
			{Start: 0, End: 1 << 20},                        // Piece 0 complete
			{Start: 2 << 20, End: (2 << 20) + 13*(16<<10)},  // Piece 2 partial: 13 sub-blocks (208 KiB)
			{Start: 4 << 20, End: total},                    // Tail piece 4 complete
		},
	}

	path := filepath.Join(t.TempDir(), "file.bin.gdl")
	if err := state.Save(path, orig); err != nil {
		t.Fatalf("Save failed: %v", err)
	}
	loaded, err := state.Load(path)
	if err != nil {
		t.Fatalf("Load failed: %v", err)
	}
	if loaded.Version != 1 || loaded.PieceLength != state.DefaultPieceLength || loaded.TotalSize != total {
		t.Fatalf("metadata mismatch: %+v", loaded)
	}
	if len(loaded.Completed) != len(orig.Completed) {
		t.Fatalf("completed ranges mismatch: got %+v want %+v", loaded.Completed, orig.Completed)
	}
	for i := range orig.Completed {
		if loaded.Completed[i] != orig.Completed[i] {
			t.Fatalf("range[%d] mismatch: got %+v want %+v", i, loaded.Completed[i], orig.Completed[i])
		}
	}
}

func TestDecodeRealAria2ControlFileBytes(t *testing.T) {
	// Real 79-byte .aria2 v1 file captured from aria2c 1.37.0 (4 MiB file, piece 0 done, piece 2 has 13x16KiB blocks done).
	rawHex := "0001000000000000000000100000000000000040000000000000000000000000000180000000020000000100100000000000080000000000000000000000020010000000000008fff8000000000000"
	raw, err := hex.DecodeString(rawHex)
	if err != nil {
		t.Fatal(err)
	}
	cf, err := state.DecodeAria2Binary(raw)
	if err != nil {
		t.Fatalf("DecodeAria2Binary failed: %v", err)
	}
	if cf.TotalSize != 4<<20 || cf.PieceLength != 1<<20 {
		t.Fatalf("unexpected sizes: total=%d piece=%d", cf.TotalSize, cf.PieceLength)
	}
	want := []state.Range{
		{Start: 0, End: 1 << 20},
		{Start: 2 << 20, End: (2 << 20) + 13*(16<<10)},
	}
	if len(cf.Completed) != len(want) || cf.Completed[0] != want[0] || cf.Completed[1] != want[1] {
		t.Fatalf("unexpected decoded ranges: got %+v want %+v", cf.Completed, want)
	}
}
