package bt

import (
	"bytes"
	"crypto/sha1"
	"os"
	"path/filepath"
	"testing"
)

func TestFilterTrackers(t *testing.T) {
	got := filterTrackers(
		[]string{"http://a.example/announce", "http://b.example/announce"},
		[]string{"udp://c.example:6969", "http://a.example/announce"},
		[]string{"http://b.example/announce"},
	)
	if len(got) != 2 || got[0] != "http://a.example/announce" || got[1] != "udp://c.example:6969" {
		t.Fatalf("filterTrackers = %v", got)
	}
	gotAll := filterTrackers([]string{"http://a.example/announce"}, nil, []string{"*"})
	if len(gotAll) != 0 {
		t.Fatalf("filterTrackers(*) = %v, want empty", gotAll)
	}
}

func makeMultiFileTestTorrent(t *testing.T, pieceLen int, files map[string][]byte) (*Metainfo, []byte) {
	t.Helper()
	var order []string
	for name := range files {
		order = append(order, name)
	}
	for i := 0; i < len(order); i++ {
		for j := i + 1; j < len(order); j++ {
			if order[j] < order[i] {
				order[i], order[j] = order[j], order[i]
			}
		}
	}
	var all []byte
	var fileList []any
	for _, name := range order {
		data := files[name]
		all = append(all, data...)
		fileList = append(fileList, map[string]any{
			"length": int64(len(data)),
			"path":   []any{name},
		})
	}
	var pieces []byte
	for off := 0; off < len(all); off += pieceLen {
		end := off + pieceLen
		if end > len(all) {
			end = len(all)
		}
		h := sha1.Sum(all[off:end])
		pieces = append(pieces, h[:]...)
	}
	info := map[string]any{
		"name":         "pkg",
		"piece length": int64(pieceLen),
		"pieces":       string(pieces),
		"files":        fileList,
	}
	root := map[string]any{"info": info}
	raw, err := Encode(root)
	if err != nil {
		t.Fatalf("Encode: %v", err)
	}
	meta, err := ParseMetainfo(raw)
	if err != nil {
		t.Fatalf("ParseMetainfo: %v", err)
	}
	return meta, raw
}

func TestPrioritizePieceHeadAndTail(t *testing.T) {
	// 10 pieces of 16 KiB each = 160 KiB
	payload := bytes.Repeat([]byte("X"), 10*16384)
	meta, _ := makeMultiFileTestTorrent(t, 16384, map[string][]byte{"video.mp4": payload})
	dir := t.TempDir()
	st, err := OpenStorageWithOptions(meta, dir, StorageOptions{AllocMode: "none"})
	if err != nil {
		t.Fatalf("OpenStorage: %v", err)
	}
	defer st.Close()

	sched := NewScheduler(meta, st, false)
	sched.SetPrioritizePiece("head=16K,tail=16K")

	allHave := make([]bool, meta.NumPieces())
	for i := range allHave {
		allHave[i] = true
	}
	// First two blocks must be piece 0 (head) and piece 9 (tail).
	reqs := sched.NextBlocks("peer1", allHave, 2)
	if len(reqs) != 2 {
		t.Fatalf("expected 2 block requests, got %d", len(reqs))
	}
	p1, p2 := reqs[0].Index, reqs[1].Index
	if !((p1 == 0 && p2 == 9) || (p1 == 9 && p2 == 0)) {
		t.Fatalf("expected head(0) and tail(9) prioritized first, got %d and %d", p1, p2)
	}
}

func TestIndexOutHashCheckOnlyAndRemoveUnselected(t *testing.T) {
	a := bytes.Repeat([]byte("A"), 16384)
	b := bytes.Repeat([]byte("B"), 16384)
	meta, raw := makeMultiFileTestTorrent(t, 16384, map[string][]byte{
		"a.bin": a,
		"b.bin": b,
	})
	dir := t.TempDir()

	// Pre-populate file 1 at custom --index-out path and file 2 at default path.
	customPath := filepath.Join(dir, "renamed_a.bin")
	if err := os.WriteFile(customPath, a, 0o644); err != nil {
		t.Fatal(err)
	}
	unselectedPath := filepath.Join(dir, "pkg", "b.bin")
	if err := os.MkdirAll(filepath.Dir(unselectedPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(unselectedPath, b, 0o644); err != nil {
		t.Fatal(err)
	}

	st, err := OpenStorageWithOptions(meta, dir, StorageOptions{
		AllocMode:     "none",
		SelectFile:    "1",
		IndexOut:      map[int]string{1: "renamed_a.bin"},
		HashCheckOnly: true,
	})
	if err != nil {
		t.Fatalf("OpenStorageWithOptions: %v", err)
	}
	if _, _, havePieces, _ := st.Progress(); havePieces < 1 {
		t.Fatalf("expected piece 0 verified at IndexOut path, havePieces=%d", havePieces)
	}
	st.RemoveUnselectedFiles()
	st.Close()
	if _, err := os.Stat(unselectedPath); !os.IsNotExist(err) {
		t.Fatalf("expected unselected file %s to be removed", unselectedPath)
	}
	if _, err := os.Stat(customPath); err != nil {
		t.Fatalf("expected selected IndexOut file %s to remain", customPath)
	}

	// Test LoadSavedMetadata in NewSessionFromMagnet.
	savedTorrent := filepath.Join(dir, meta.InfoHash.Hex()+".torrent")
	if err := os.WriteFile(savedTorrent, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	mag, err := ParseMagnet("magnet:?xt=urn:btih:" + meta.InfoHash.Hex())
	if err != nil {
		t.Fatal(err)
	}
	sess, err := NewSessionFromMagnet(mag, Config{
		Dir:               dir,
		AllocMode:         "none",
		LoadSavedMetadata: true,
	})
	if err != nil {
		t.Fatalf("NewSessionFromMagnet: %v", err)
	}
	snap := sess.Snapshot()
	if !snap.MetadataReady || snap.Name != "pkg" {
		t.Fatalf("expected saved metadata loaded immediately, got ready=%v name=%q", snap.MetadataReady, snap.Name)
	}
}
