package bt

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/binary"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"testing"
	"time"
)

func TestStorageResumePreservesUploadedAndSelectedAndCleanup(t *testing.T) {
	a := bytes.Repeat([]byte("A"), 16384)
	b := bytes.Repeat([]byte("B"), 16384)
	meta, _ := makeMultiFileTestTorrent(t, 16384, map[string][]byte{
		"a.bin": a,
		"b.bin": b,
	})
	dir := t.TempDir()

	st, err := OpenStorageWithOptions(meta, dir, StorageOptions{
		AllocMode:  "none",
		SelectFile: "2",
	})
	if err != nil {
		t.Fatalf("OpenStorageWithOptions: %v", err)
	}
	if err := st.WritePiece(1, b); err != nil {
		t.Fatalf("WritePiece(1): %v", err)
	}
	const wantUploaded int64 = 1234567
	if err := st.SaveResume(wantUploaded); err != nil {
		t.Fatalf("SaveResume: %v", err)
	}
	// Close MUST NOT overwrite resumeUploaded with 0!
	if err := st.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	// Re-open without explicit SelectFile: must restore uploaded and selected bitfield.
	st2, err := OpenStorageWithOptions(meta, dir, StorageOptions{
		AllocMode: "none",
	})
	if err != nil {
		t.Fatalf("reopen OpenStorageWithOptions: %v", err)
	}
	if got := st2.UploadedBytes(); got != wantUploaded {
		t.Fatalf("UploadedBytes = %d, want %d", got, wantUploaded)
	}
	files := st2.FilesProgress()
	if files[0].Selected || !files[1].Selected {
		t.Fatalf("selected flags not restored: %+v", files)
	}
	if files[0].RelPath != "pkg/a.bin" || files[1].RelPath != "pkg/b.bin" {
		t.Fatalf("unexpected RelPath values: %+v", files)
	}
	if files[0].Path != filepath.Join(dir, "pkg", "a.bin") || files[1].Path != filepath.Join(dir, "pkg", "b.bin") {
		t.Fatalf("expected full disk Path preserved: %+v", files)
	}
	if !st2.HasPiece(1) || st2.HasPiece(0) {
		t.Fatalf("expected only piece 1 have after reload")
	}

	// RemoveResume followed by Close MUST NOT recreate .gdl.bt.
	st2.RemoveResume()
	if err := st2.Close(); err != nil {
		t.Fatalf("Close after RemoveResume: %v", err)
	}
	if _, err := os.Stat(ResumePath(dir, meta.InfoHash.Hex())); !os.IsNotExist(err) {
		t.Fatalf("expected .gdl.bt removed and not recreated by Close(), stat err=%v", err)
	}

	// HashCheckOnly followed by Close MUST NOT create .gdl.bt.
	st3, err := OpenStorageWithOptions(meta, dir, StorageOptions{
		AllocMode:     "none",
		HashCheckOnly: true,
	})
	if err != nil {
		t.Fatalf("HashCheckOnly open: %v", err)
	}
	if err := st3.Close(); err != nil {
		t.Fatalf("HashCheckOnly close: %v", err)
	}
	if _, err := os.Stat(ResumePath(dir, meta.InfoHash.Hex())); !os.IsNotExist(err) {
		t.Fatalf("expected HashCheckOnly Close() not to create .gdl.bt, stat err=%v", err)
	}
}

func TestStorageResumeInvalidatesOnlyDeletedOrTruncatedSelectedFiles(t *testing.T) {
	// Create 3 files where a.bin and b.bin share a boundary piece (pieceLen = 16384):
	// a.bin = 10000 bytes (piece 0)
	// b.bin = 22768 bytes (rest of piece 0 + piece 1)
	// c.bin = 16384 bytes (piece 2, unselected)
	a := bytes.Repeat([]byte("A"), 10000)
	b := bytes.Repeat([]byte("B"), 22768)
	c := bytes.Repeat([]byte("C"), 16384)
	meta, _ := makeMultiFileTestTorrent(t, 16384, map[string][]byte{
		"a.bin": a,
		"b.bin": b,
		"c.bin": c,
	})
	dir := t.TempDir()

	// Write all 3 pieces using full selection first.
	st, err := OpenStorageWithOptions(meta, dir, StorageOptions{AllocMode: "none"})
	if err != nil {
		t.Fatal(err)
	}
	p0 := append(append([]byte(nil), a...), b[:6384]...)
	p1 := b[6384:]
	if err := st.WritePiece(0, p0); err != nil {
		t.Fatal(err)
	}
	if err := st.WritePiece(1, p1); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveResume(4096); err != nil {
		t.Fatal(err)
	}
	_ = st.Close()

	// Delete a.bin while leaving b.bin intact.
	aPath := filepath.Join(dir, "pkg", "a.bin")
	if err := os.Remove(aPath); err != nil {
		t.Fatal(err)
	}

	// Offline inspection with both a.bin and b.bin selected must flag missing and drop piece 0 only.
	snap, missing := InspectOfflineSnapshot(meta, dir, "", "1,2", nil, 0, false)
	if !missing {
		t.Fatal("expected filesMissing=true when selected a.bin was deleted")
	}
	if snap.Files[0].RelPath != "pkg/a.bin" || snap.Files[1].RelPath != "pkg/b.bin" || snap.Files[2].RelPath != "pkg/c.bin" {
		t.Fatalf("unexpected offline RelPath values: %+v", snap.Files)
	}
	if snap.Files[0].Path != filepath.Join(dir, "pkg", "a.bin") {
		t.Fatalf("expected full disk Path in offline snapshot, got %q", snap.Files[0].Path)
	}
	if snap.Completed != int64(len(p1)) {
		t.Fatalf("expected piece 1 (%d bytes) preserved, got completed=%d", len(p1), snap.Completed)
	}

	// Boundary piece shared with UNSELECTED file (piece 0 overlaps a.bin + b.bin; select only 2):
	// Deleting a.bin (unselected) must NOT invalidate piece 0 when b.bin is full-size!
	// (Run before st2.Close() rewrites .gdl.bt without piece 0.)
	snapSel2, missingSel2 := InspectOfflineSnapshot(meta, dir, "", "2", nil, 0, false)
	if missingSel2 {
		t.Fatal("expected filesMissing=false when deleted a.bin is unselected")
	}
	if snapSel2.Completed != int64(len(b)) {
		t.Fatalf("expected full b.bin (%d bytes) valid when a.bin is unselected, got %d", len(b), snapSel2.Completed)
	}

	// Reopening storage with 1,2 selected must invalidate piece 0 (overlaps deleted a.bin)
	// and preserve piece 1 (only overlaps intact b.bin).
	st2, err := OpenStorageWithOptions(meta, dir, StorageOptions{AllocMode: "none", SelectFile: "1,2"})
	if err != nil {
		t.Fatal(err)
	}
	if st2.HasPiece(0) {
		t.Fatal("expected piece 0 invalidated after a.bin deletion")
	}
	if !st2.HasPiece(1) {
		t.Fatal("expected piece 1 preserved when b.bin is intact")
	}
	_ = st2.Close()

	// Single-file truncation invalidates pieces past the truncated length.
	singleData := bytes.Repeat([]byte("S"), 3*16384)
	sMeta, _ := makeMultiFileTestTorrent(t, 16384, map[string][]byte{"one.bin": singleData})
	sMeta.IsMultiFile = false
	sDir := t.TempDir()
	sSt, err := OpenStorageWithOptions(sMeta, sDir, StorageOptions{AllocMode: "none"})
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 3; i++ {
		if err := sSt.WritePiece(i, singleData[i*16384:(i+1)*16384]); err != nil {
			t.Fatal(err)
		}
	}
	_ = sSt.SaveResume(0)
	_ = sSt.Close()

	singlePath := filepath.Join(sDir, "pkg", "one.bin")
	if err := os.Truncate(singlePath, 16384); err != nil {
		t.Fatal(err)
	}
	sSt2, err := OpenStorageWithOptions(sMeta, sDir, StorageOptions{AllocMode: "none"})
	if err != nil {
		t.Fatal(err)
	}
	if !sSt2.HasPiece(0) || sSt2.HasPiece(1) || sSt2.HasPiece(2) {
		t.Fatalf("expected only piece 0 valid after truncation to 16384, got p0=%v p1=%v p2=%v",
			sSt2.HasPiece(0), sSt2.HasPiece(1), sSt2.HasPiece(2))
	}
	_ = sSt2.Close()
}

func TestStorageOutOverrideSingleAndMultiFile(t *testing.T) {
	// Single-file -o override
	sDir := t.TempDir()
	sData := bytes.Repeat([]byte("Z"), 16384)
	sSrc := filepath.Join(t.TempDir(), "orig.bin")
	if err := os.WriteFile(sSrc, sData, 0o644); err != nil {
		t.Fatal(err)
	}
	_, sMeta, err := BuildTorrent(sSrc, 16384, nil, "")
	if err != nil {
		t.Fatal(err)
	}
	st, err := OpenStorageWithOptions(sMeta, sDir, StorageOptions{Out: "custom.bin", AllocMode: "none"})
	if err != nil {
		t.Fatal(err)
	}
	wantSingle := filepath.Join(sDir, "custom.bin")
	if st.PrimaryPath() != wantSingle {
		t.Fatalf("single PrimaryPath = %q, want %q", st.PrimaryPath(), wantSingle)
	}
	if err := st.WritePiece(0, sData); err != nil {
		t.Fatal(err)
	}
	_ = st.SaveResume(0)
	_ = st.Close()
	if _, err := os.Stat(wantSingle); err != nil {
		t.Fatalf("expected overridden single file at %s: %v", wantSingle, err)
	}

	// Multi-file -o override
	mDir := t.TempDir()
	mMeta, _ := makeMultiFileTestTorrent(t, 16384, map[string][]byte{
		"x.bin": bytes.Repeat([]byte("X"), 16384),
		"y.bin": bytes.Repeat([]byte("Y"), 16384),
	})
	mSt, err := OpenStorageWithOptions(mMeta, mDir, StorageOptions{Out: "renamed_root", AllocMode: "none"})
	if err != nil {
		t.Fatal(err)
	}
	wantMulti := filepath.Join(mDir, "renamed_root")
	if mSt.PrimaryPath() != wantMulti {
		t.Fatalf("multi PrimaryPath = %q, want %q", mSt.PrimaryPath(), wantMulti)
	}
	_ = mSt.Close()
	if _, err := os.Stat(filepath.Join(wantMulti, "x.bin")); err != nil {
		t.Fatalf("expected multi-file x.bin under %s: %v", wantMulti, err)
	}
}

func TestSessionDynamicRateLimitsAndOnMetadata(t *testing.T) {
	seedRoot := t.TempDir()
	payload := make([]byte, 128*1024)
	_, _ = rand.Read(payload)
	srcPath := filepath.Join(seedRoot, "meta.bin")
	if err := os.WriteFile(srcPath, payload, 0o644); err != nil {
		t.Fatal(err)
	}
	_, meta, err := BuildTorrent(srcPath, 32*1024, nil, "")
	if err != nil {
		t.Fatal(err)
	}

	seedCtx, seedCancel := context.WithCancel(context.Background())
	seeder, err := NewSessionFromMetainfo(meta, Config{
		Dir:        seedRoot,
		SeedOnly:   true,
		ListenPort: "0",
	})
	if err != nil {
		seedCancel()
		t.Fatal(err)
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
		t.Fatal("seeder listen port not ready")
	}

	// Confirm dynamic rate limiter updates are race-free under -race.
	seeder.SetMaxDownloadSpeed(1 << 20)
	seeder.SetMaxUploadSpeed(2 << 20)
	seeder.SetMaxDownloadSpeed(0)
	seeder.SetMaxUploadSpeed(0)

	magURI := "magnet:?xt=urn:btih:" + meta.InfoHash.Hex() + "&x.pe=" + net.JoinHostPort("127.0.0.1", strconv.Itoa(int(port)))
	mag, err := ParseMagnet(magURI)
	if err != nil {
		t.Fatal(err)
	}

	metaCh := make(chan []byte, 1)
	leechDir := t.TempDir()
	leecher, err := NewSessionFromMagnet(mag, Config{
		Dir:        leechDir,
		SeedRatio:  0,
		ListenPort: "0",
		OnMetadata: func(b []byte) {
			select {
			case metaCh <- append([]byte(nil), b...):
			default:
			}
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if _, err := leecher.Run(ctx); err != nil {
		t.Fatalf("leecher.Run: %v", err)
	}
	select {
	case raw := <-metaCh:
		parsed, err := ParseMetainfo(raw)
		if err != nil {
			t.Fatalf("OnMetadata produced invalid torrent bytes: %v", err)
		}
		if parsed.InfoHash != meta.InfoHash {
			t.Fatalf("OnMetadata InfoHash = %s, want %s", parsed.InfoHash.Hex(), meta.InfoHash.Hex())
		}
	default:
		t.Fatal("expected OnMetadata callback to fire")
	}

	// Touch binary import guard in case future edits reference it.
	_ = binary.BigEndian
}

func TestStorageMaxOpenFilesConcurrentWrites(t *testing.T) {
	const numFiles = 10
	const pieceLen = 16384
	files := make(map[string][]byte, numFiles)
	for i := 0; i < numFiles; i++ {
		name := fmt.Sprintf("f%02d.bin", i)
		buf := make([]byte, pieceLen)
		if _, err := rand.Read(buf); err != nil {
			t.Fatal(err)
		}
		files[name] = buf
	}
	meta, _ := makeMultiFileTestTorrent(t, pieceLen, files)
	dir := t.TempDir()

	st, err := OpenStorageWithOptions(meta, dir, StorageOptions{
		AllocMode:    "none",
		MaxOpenFiles: 2,
	})
	if err != nil {
		t.Fatalf("OpenStorageWithOptions: %v", err)
	}

	// Build expected payload per piece index matching meta.Files ordering.
	pieceData := make([][]byte, meta.NumPieces())
	for idx, f := range meta.Files {
		name := f.Path[len(f.Path)-1]
		pieceData[idx] = files[name]
	}

	// Write all 10 pieces concurrently across 8 workers with MaxOpenFiles=2.
	jobs := make(chan int, len(pieceData))
	for i := range pieceData {
		jobs <- i
	}
	close(jobs)

	var wg sync.WaitGroup
	errCh := make(chan error, len(pieceData))
	for w := 0; w < 8; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for idx := range jobs {
				if werr := st.WritePiece(idx, pieceData[idx]); werr != nil {
					errCh <- fmt.Errorf("WritePiece(%d): %w", idx, werr)
				}
			}
		}()
	}
	wg.Wait()
	close(errCh)
	for werr := range errCh {
		t.Fatalf("concurrent write failed: %v", werr)
	}

	// Verify concurrent ReadBlock while handles are still subject to eviction.
	for i, want := range pieceData {
		got, err := st.ReadBlock(i, 0, len(want))
		if err != nil {
			t.Fatalf("ReadBlock(%d): %v", i, err)
		}
		if !bytes.Equal(got, want) {
			t.Fatalf("piece %d mismatch via ReadBlock", i)
		}
	}

	if err := st.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	for i, f := range meta.Files {
		name := f.Path[len(f.Path)-1]
		diskPath := filepath.Join(dir, filepath.Join(f.Path...))
		got, err := os.ReadFile(diskPath)
		if err != nil {
			t.Fatalf("ReadFile(%s): %v", diskPath, err)
		}
		if !bytes.Equal(got, files[name]) {
			t.Fatalf("piece %d (%s) mismatch on disk", i, name)
		}
	}
}

func TestSessionTrackerStoppedAndPeerAgentAndKnownPeersCap(t *testing.T) {
	// 1. Verify knownPeers is capped at maxKnownPeers without dialing.
	bare := newBaseSession(InfoHash{1, 2, 3}, "cap-test", Config{Dir: t.TempDir()})
	addrs := make([]PeerAddr, maxKnownPeers+200)
	for i := range addrs {
		addrs[i] = PeerAddr{
			IP:   net.IPv4(198, 51, byte(i/250), byte(i%250+1)),
			Port: uint16(10000 + (i % 50000)),
		}
	}
	bare.addPeers(addrs)
	bare.peersMu.RLock()
	gotCap := len(bare.knownPeers)
	bare.peersMu.RUnlock()
	if gotCap > maxKnownPeers {
		t.Fatalf("knownPeers grew to %d, want <= %d", gotCap, maxKnownPeers)
	}
	if gotCap != maxKnownPeers {
		t.Fatalf("knownPeers = %d, want %d", gotCap, maxKnownPeers)
	}

	// 2. Verify custom PeerAgent in tracker User-Agent, SetSequential live update, and event=stopped on shutdown.
	type announceHit struct {
		event     string
		userAgent string
	}
	var trMu sync.Mutex
	var hits []announceHit
	startedCh := make(chan struct{}, 1)
	stoppedCh := make(chan struct{}, 1)
	tracker := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ev := r.URL.Query().Get("event")
		ua := r.Header.Get("User-Agent")
		trMu.Lock()
		hits = append(hits, announceHit{event: ev, userAgent: ua})
		trMu.Unlock()
		if ev == "started" {
			select {
			case startedCh <- struct{}{}:
			default:
			}
		}
		if ev == "stopped" {
			select {
			case stoppedCh <- struct{}{}:
			default:
			}
		}
		resp, _ := Encode(map[string]any{
			"interval":   int64(60),
			"complete":   int64(0),
			"incomplete": int64(1),
			"peers":      "",
		})
		_, _ = w.Write(resp)
	}))
	defer tracker.Close()

	src := filepath.Join(t.TempDir(), "tracked.bin")
	if err := os.WriteFile(src, bytes.Repeat([]byte("T"), 32*1024), 0o644); err != nil {
		t.Fatal(err)
	}
	_, meta, err := BuildTorrent(src, 16*1024, []string{tracker.URL + "/announce"}, "")
	if err != nil {
		t.Fatal(err)
	}

	const wantAgent = "custom-gdl-agent/9.9"
	sess, err := NewSessionFromMetainfo(meta, Config{
		Dir:        t.TempDir(),
		ListenPort: "0",
		PeerAgent:  wantAgent,
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = sess.Run(ctx)
	}()

	select {
	case <-startedCh:
	case <-time.After(5 * time.Second):
		cancel()
		<-done
		t.Fatal("timed out waiting for event=started announce")
	}

	// Wait until trackerLoop marks tracker status as "working".
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		sess.mu.RLock()
		ts := sess.trackerStates[tracker.URL+"/announce"]
		working := ts != nil && ts.Status == "working"
		sess.mu.RUnlock()
		if working {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	// Verify SetSequential updates both session config and live scheduler.
	sess.SetSequential(true)
	sess.mu.RLock()
	cfgSeq := sess.cfg.Sequential
	sched := sess.scheduler
	sess.mu.RUnlock()
	if !cfgSeq {
		t.Fatal("expected sess.cfg.Sequential == true")
	}
	if sched == nil {
		t.Fatal("expected live scheduler")
	}
	sched.mu.Lock()
	schedSeq := sched.sequential
	sched.mu.Unlock()
	if !schedSeq {
		t.Fatal("expected live scheduler.sequential == true")
	}
	sess.SetSequential(false)
	sched.mu.Lock()
	schedSeqAfter := sched.sequential
	sched.mu.Unlock()
	if schedSeqAfter {
		t.Fatal("expected live scheduler.sequential == false after update")
	}

	// Cancel session (incomplete) and verify event=stopped is sent with wantAgent.
	cancel()
	<-done

	select {
	case <-stoppedCh:
	default:
		t.Fatal("expected event=stopped announce on incomplete session shutdown")
	}

	trMu.Lock()
	defer trMu.Unlock()
	var sawStarted, sawStopped bool
	for _, h := range hits {
		if h.userAgent != wantAgent {
			t.Fatalf("tracker User-Agent = %q, want %q (event=%q)", h.userAgent, wantAgent, h.event)
		}
		if h.event == "started" {
			sawStarted = true
		}
		if h.event == "stopped" {
			sawStopped = true
		}
	}
	if !sawStarted || !sawStopped {
		t.Fatalf("expected both started and stopped announces, got %+v", hits)
	}
}
