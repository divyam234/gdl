package bt

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"sync/atomic"
	"testing"
	"time"
)

func TestBencodeRoundtripAndRawInfo(t *testing.T) {
	orig := map[string]any{
		"announce": "http://tracker.example/announce",
		"info": map[string]any{
			"length":       int64(1024),
			"name":         "test.bin",
			"piece length": int64(256),
			"pieces":       string(make([]byte, 80)),
		},
	}
	raw, err := Encode(orig)
	if err != nil {
		t.Fatalf("Encode: %v", err)
	}
	dict, rawInfo, err := DecodeDictWithRawInfo(raw)
	if err != nil {
		t.Fatalf("DecodeDictWithRawInfo: %v", err)
	}
	if asString(dict["announce"]) != "http://tracker.example/announce" {
		t.Fatalf("unexpected announce: %v", dict["announce"])
	}
	if len(rawInfo) == 0 {
		t.Fatalf("expected rawInfo bytes")
	}
	meta, err := ParseMetainfo(raw)
	if err != nil {
		t.Fatalf("ParseMetainfo: %v", err)
	}
	if meta.Name != "test.bin" || meta.TotalLength != 1024 || meta.NumPieces() != 4 {
		t.Fatalf("unexpected meta: %+v", meta)
	}
}

func TestParseMagnet(t *testing.T) {
	uri := "magnet:?xt=urn:btih:0123456789abcdef0123456789abcdef01234567&dn=Ubuntu+ISO&tr=http%3A%2F%2Ftracker.test%2Fannounce&x.pe=127.0.0.1:6881"
	m, err := ParseMagnet(uri)
	if err != nil {
		t.Fatalf("ParseMagnet: %v", err)
	}
	if m.InfoHash.Hex() != "0123456789abcdef0123456789abcdef01234567" {
		t.Fatalf("wrong hash: %s", m.InfoHash.Hex())
	}
	if m.DisplayName != "Ubuntu ISO" {
		t.Fatalf("wrong dn: %q", m.DisplayName)
	}
	if len(m.Trackers) != 1 || m.Trackers[0] != "http://tracker.test/announce" {
		t.Fatalf("wrong trackers: %v", m.Trackers)
	}
	if len(m.Peers) != 1 || m.Peers[0] != "127.0.0.1:6881" {
		t.Fatalf("wrong x.pe: %v", m.Peers)
	}
}

func TestParseSelectFile(t *testing.T) {
	sel, err := ParseSelectFile("1,3-5", 6)
	if err != nil {
		t.Fatalf("ParseSelectFile: %v", err)
	}
	want := []bool{true, false, true, true, true, false}
	for i := range want {
		if sel[i] != want[i] {
			t.Fatalf("index %d: got %v want %v", i, sel[i], want[i])
		}
	}
}

func TestEndToEndSwarmAndHTTPTracker(t *testing.T) {
	seedDir := t.TempDir()
	leechDir := t.TempDir()

	// Generate 8 MiB random payload.
	payload := make([]byte, 8*1024*1024)
	_, _ = rand.Read(payload)
	wantHash := sha256.Sum256(payload)

	seedFile := filepath.Join(seedDir, "payload.bin")
	if err := os.WriteFile(seedFile, payload, 0o644); err != nil {
		t.Fatalf("write seed file: %v", err)
	}

	// Start a minimal in-memory HTTP tracker.
	var seederPort atomic.Uint32
	trackerSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var peers []byte
		if sp := uint16(seederPort.Load()); sp > 0 {
			var p [6]byte
			copy(p[0:4], net.IPv4(127, 0, 0, 1).To4())
			binary.BigEndian.PutUint16(p[4:6], sp)
			peers = p[:]
		}
		resp, _ := Encode(map[string]any{
			"interval":   int64(60),
			"complete":   int64(1),
			"incomplete": int64(1),
			"peers":      string(peers),
		})
		_, _ = w.Write(resp)
	}))
	defer trackerSrv.Close()

	_, meta, err := BuildTorrent(seedFile, 256*1024, []string{trackerSrv.URL}, "test torrent")
	if err != nil {
		t.Fatalf("BuildTorrent: %v", err)
	}

	seedCtx, seedCancel := context.WithCancel(context.Background())
	defer seedCancel()

	seeder, err := NewSessionFromMetainfo(meta, Config{
		Dir:        seedDir,
		SeedOnly:   true,
		ListenPort: "0",
	})
	if err != nil {
		t.Fatalf("NewSessionFromMetainfo seeder: %v", err)
	}
	seedDone := make(chan error, 1)
	go func() {
		_, err := seeder.Run(seedCtx)
		seedDone <- err
	}()

	// Wait for seeder listener port.
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if lp := seeder.ListenPort(); lp > 0 {
			seederPort.Store(uint32(lp))
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if seederPort.Load() == 0 {
		t.Fatalf("seeder did not bind listen port")
	}

	// Run leecher with SeedRatio=0 (stop immediately after download).
	leechCtx, leechCancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer leechCancel()

	leecher, err := NewSessionFromMetainfo(meta, Config{
		Dir:        leechDir,
		SeedRatio:  0,
		ListenPort: "0",
	})
	if err != nil {
		t.Fatalf("NewSessionFromMetainfo leecher: %v", err)
	}
	res, err := leecher.Run(leechCtx)
	if err != nil {
		t.Fatalf("leecher.Run: %v", err)
	}
	if res.Downloaded != int64(len(payload)) {
		t.Fatalf("downloaded %d != %d", res.Downloaded, len(payload))
	}
	got, err := os.ReadFile(filepath.Join(leechDir, "payload.bin"))
	if err != nil {
		t.Fatalf("read downloaded file: %v", err)
	}
	if sha256.Sum256(got) != wantHash {
		t.Fatalf("SHA-256 mismatch on downloaded torrent file")
	}
	seedCancel()
	<-seedDone
}

func TestMagnetBEP9MetadataAndMultiFileSelective(t *testing.T) {
	seedRoot := t.TempDir()
	albumDir := filepath.Join(seedRoot, "bundle")
	if err := os.MkdirAll(albumDir, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	file1 := make([]byte, 300*1024)
	file2 := make([]byte, 512*1024)
	_, _ = rand.Read(file1)
	_, _ = rand.Read(file2)
	if err := os.WriteFile(filepath.Join(albumDir, "a.bin"), file1, 0o644); err != nil {
		t.Fatalf("write a.bin: %v", err)
	}
	if err := os.WriteFile(filepath.Join(albumDir, "b.bin"), file2, 0o644); err != nil {
		t.Fatalf("write b.bin: %v", err)
	}

	_, meta, err := BuildTorrent(albumDir, 64*1024, nil, "multi-file")
	if err != nil {
		t.Fatalf("BuildTorrent: %v", err)
	}

	seedCtx, seedCancel := context.WithCancel(context.Background())
	seeder, err := NewSessionFromMetainfo(meta, Config{
		Dir:        seedRoot,
		SeedOnly:   true,
		ListenPort: "0",
	})
	if err != nil {
		seedCancel()
		t.Fatalf("seeder: %v", err)
	}
	seedDone := make(chan struct{})
	go func() {
		defer close(seedDone)
		_, _ = seeder.Run(seedCtx)
	}()
	defer func() {
		seedCancel()
		<-seedDone
	}()

	var port uint16
	for i := 0; i < 100; i++ {
		if port = seeder.ListenPort(); port > 0 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if port == 0 {
		t.Fatalf("seeder port not ready")
	}

	// Build magnet URI with x.pe pointing to local seeder!
	magURI := fmt.Sprintf("magnet:?xt=urn:btih:%s&dn=bundle&x.pe=127.0.0.1:%s",
		meta.InfoHash.Hex(), strconv.Itoa(int(port)))
	mag, err := ParseMagnet(magURI)
	if err != nil {
		t.Fatalf("ParseMagnet: %v", err)
	}

	leechDir := t.TempDir()
	leechCtx, leechCancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer leechCancel()

	// Select only file 2 (b.bin)!
	leecher, err := NewSessionFromMagnet(mag, Config{
		Dir:        leechDir,
		SelectFile: "2",
		SeedRatio:  0,
		ListenPort: "0",
	})
	if err != nil {
		t.Fatalf("leecher magnet: %v", err)
	}
	res, err := leecher.Run(leechCtx)
	if err != nil {
		t.Fatalf("leecher.Run magnet: %v", err)
	}
	if res.Name != "bundle" {
		t.Fatalf("expected name bundle, got %q", res.Name)
	}
	gotB, err := os.ReadFile(filepath.Join(leechDir, "bundle", "b.bin"))
	if err != nil {
		t.Fatalf("read b.bin: %v", err)
	}
	if !bytes.Equal(gotB, file2) {
		t.Fatalf("b.bin content mismatch")
	}
	if _, err := os.Stat(filepath.Join(leechDir, "bundle", "a.bin")); err == nil {
		t.Fatalf("a.bin should not have been created when SelectFile=2")
	}
}
