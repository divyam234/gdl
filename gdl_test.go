package gdl_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/divyam234/gdl"
	"github.com/divyam234/gdl/engine"
	"github.com/divyam234/gdl/protocol"
	"github.com/divyam234/gdl/state"
)

func makePayload(t *testing.T, size int) ([]byte, string) {
	t.Helper()
	data := make([]byte, size)
	if _, err := rand.Read(data); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(data)
	return data, hex.EncodeToString(sum[:])
}

func serveBytes(data []byte) *httptest.Server {
	modTime := time.Now().UTC().Truncate(time.Second)
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.ServeContent(w, r, "payload.bin", modTime, bytes.NewReader(data))
	}))
}

func TestDownloadMultiSegmentAndChecksum(t *testing.T) {
	data, sum := makePayload(t, 8<<20) // 8 MiB
	srv := serveBytes(data)
	defer srv.Close()

	dir := t.TempDir()
	dest := filepath.Join(dir, "out.bin")

	var progressCalls atomic.Int32
	res, err := gdl.Download(context.Background(), srv.URL+"/payload.bin", dest,
		gdl.WithConnections(8),
		gdl.WithMinSplitSize(512<<10),
		gdl.WithChecksum("sha-256="+sum),
		gdl.WithProgressFunc(func(p gdl.Progress) {
			progressCalls.Add(1)
		}),
	)
	if err != nil {
		t.Fatalf("Download failed: %v", err)
	}
	if res.TotalBytes != int64(len(data)) {
		t.Fatalf("expected %d bytes, got %d", len(data), res.TotalBytes)
	}
	got, err := os.ReadFile(dest)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, data) {
		t.Fatal("downloaded bytes do not match payload")
	}
}

func TestDownloadResumeFromPartial(t *testing.T) {
	data, sum := makePayload(t, 6<<20) // 6 MiB
	srv := serveBytes(data)
	defer srv.Close()

	dir := t.TempDir()
	dest := filepath.Join(dir, "resume.bin")

	// Write first 3 MiB + control file.
	half := len(data) / 2
	if err := os.WriteFile(dest, data[:half], 0o644); err != nil {
		t.Fatal(err)
	}
	if err := state.Save(state.ControlPath(dest), &state.ControlFile{
		URIs:      []string{srv.URL + "/payload.bin"},
		OutPath:   dest,
		TotalSize: int64(len(data)),
		Completed: []state.Range{{Start: 0, End: int64(half)}},
	}); err != nil {
		t.Fatal(err)
	}

	res, err := gdl.Download(context.Background(), srv.URL+"/payload.bin", dest,
		gdl.WithContinue(true),
		gdl.WithConnections(4),
		gdl.WithMinSplitSize(512<<10),
		gdl.WithChecksum("sha-256="+sum),
	)
	if err != nil {
		t.Fatalf("Resume failed: %v", err)
	}
	if !res.Resumed {
		t.Fatal("expected Resumed=true")
	}
	if res.Downloaded != int64(len(data)-half) {
		t.Fatalf("expected %d newly downloaded bytes, got %d", len(data)-half, res.Downloaded)
	}
	got, err := os.ReadFile(dest)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, data) {
		t.Fatal("resumed file bytes mismatch")
	}
	if _, err := os.Stat(state.ControlPath(dest)); !os.IsNotExist(err) {
		t.Fatal("expected control file to be removed after completion")
	}
}

func TestDownloadMirrorsAdaptiveWithSlowMirror(t *testing.T) {
	data, sum := makePayload(t, 4<<20) // 4 MiB
	modTime := time.Now().UTC().Truncate(time.Second)

	fastSrv := serveBytes(data)
	defer fastSrv.Close()

	slowSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(150 * time.Millisecond)
		http.ServeContent(w, r, "payload.bin", modTime, bytes.NewReader(data))
	}))
	defer slowSrv.Close()

	dir := t.TempDir()
	dest := filepath.Join(dir, "mirror.bin")

	res, err := gdl.DownloadMirrors(context.Background(),
		[]string{slowSrv.URL + "/payload.bin", fastSrv.URL + "/payload.bin"},
		dest,
		gdl.WithConnections(6),
		gdl.WithMinSplitSize(256<<10),
		gdl.WithURISelector("adaptive"),
		gdl.WithChecksum("sha-256="+sum),
	)
	if err != nil {
		t.Fatalf("DownloadMirrors failed: %v", err)
	}
	if res.TotalBytes != int64(len(data)) {
		t.Fatalf("unexpected total bytes: %d", res.TotalBytes)
	}
}

func TestInvalidMagnetAndTorrentErrors(t *testing.T) {
	// BitTorrent is natively supported; invalid magnet URIs return a BT parse error rather than ErrTorrentUnsupported.
	_, err := gdl.Download(context.Background(), "magnet:?xt=urn:btih:12345", filepath.Join(t.TempDir(), "x"))
	if err == nil || errors.Is(err, engine.ErrTorrentUnsupported) {
		t.Fatalf("expected BT parse error for malformed magnet, got %v", err)
	}
	_, err = gdl.Download(context.Background(), filepath.Join(t.TempDir(), "missing.torrent"), filepath.Join(t.TempDir(), "x"))
	if err == nil || errors.Is(err, engine.ErrTorrentUnsupported) {
		t.Fatalf("expected file-not-found error for missing .torrent, got %v", err)
	}
}

func TestManagerQueueAndOpenStream(t *testing.T) {
	data, sum := makePayload(t, 1<<20)
	srv := serveBytes(data)
	defer srv.Close()

	client, err := gdl.NewClient(gdl.DefaultConfig())
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()

	// Test OpenStream
	st, err := client.OpenStream(context.Background(), srv.URL+"/payload.bin")
	if err != nil {
		t.Fatal(err)
	}
	streamed, err := io.ReadAll(st)
	st.Close()
	if err != nil || !bytes.Equal(streamed, data) {
		t.Fatalf("OpenStream mismatch: err=%v len=%d", err, len(streamed))
	}

	// Test Manager queue
	mgr := gdl.NewManager(client)
	defer mgr.Shutdown()

	dir := t.TempDir()
	t1, err := mgr.AddURL(srv.URL+"/payload.bin", gdl.WithDir(dir), gdl.WithOutput("a.bin"), gdl.WithChecksum("sha-256="+sum))
	if err != nil {
		t.Fatal(err)
	}
	t2, err := mgr.AddURL(srv.URL+"/payload.bin", gdl.WithDir(dir), gdl.WithOutput("b.bin"), gdl.WithChecksum("sha-256="+sum))
	if err != nil {
		t.Fatal(err)
	}

	if _, err := t1.Wait(context.Background()); err != nil {
		t.Fatalf("t1 failed: %v", err)
	}
	if _, err := t2.Wait(context.Background()); err != nil {
		t.Fatalf("t2 failed: %v", err)
	}
	if got := len(mgr.ListByStatus(gdl.StatusComplete)); got != 2 {
		t.Fatalf("expected 2 complete tasks, got %d", got)
	}
}

func TestMetalinkParserSkipsTorrents(t *testing.T) {
	xmlData := `<?xml version="1.0" encoding="UTF-8"?>
<metalink xmlns="urn:ietf:params:xml:ns:metalink">
  <file name="ubuntu.iso">
    <size>1024</size>
    <hash type="sha-256">e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855</hash>
    <url priority="1">https://mirror1.example.com/ubuntu.iso</url>
    <url priority="2">magnet:?xt=urn:btih:deadbeef</url>
    <url priority="3">http://mirror2.example.com/ubuntu.iso</url>
  </file>
</metalink>`
	entries, err := protocol.ParseMetalink([]byte(xmlData))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || len(entries[0].URIs) != 2 {
		t.Fatalf("unexpected metalink entries: %+v", entries)
	}
}

func TestManagerPauseUnpauseResumesWithoutRestart(t *testing.T) {
	const size = 4 << 20 // 4 MiB
	data, sum := makePayload(t, size)
	srv := serveBytes(data)
	defer srv.Close()

	dir := t.TempDir()
	client, err := gdl.NewClient(gdl.DefaultConfig())
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()

	mgr := gdl.NewManager(client)
	defer mgr.Shutdown()

	pausedCh := make(chan struct{}, 1)
	var pausedOnce atomic.Bool

	task, err := mgr.Add(gdl.Request{
		URIs:         []string{srv.URL + "/payload.bin"},
		Dir:          dir,
		Split:        4,
		MinSplitSize: 512 << 10,
		RateLimit:    2 << 20, // ~2 MiB/s so we reliably pause mid-download
		ProgressTick: 20 * time.Millisecond,
		OnProgress: func(p gdl.Progress) {
			if p.CompletedBytes >= 1<<20 && pausedOnce.CompareAndSwap(false, true) {
				select {
				case pausedCh <- struct{}{}:
				default:
				}
			}
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	select {
	case <-pausedCh:
	case <-time.After(10 * time.Second):
		t.Fatal("timed out waiting for download progress before pause")
	}

	// Pause and immediately Unpause back-to-back to exercise the checkpoint race.
	if err := mgr.Pause(task.GID); err != nil {
		t.Fatalf("Pause failed: %v", err)
	}
	if err := mgr.Unpause(task.GID); err != nil {
		t.Fatalf("Unpause failed: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	res, err := task.Wait(ctx)
	if err != nil {
		t.Fatalf("task failed after pause/unpause: %v", err)
	}
	if !res.Resumed {
		t.Fatalf("expected Resumed=true after Pause->Unpause, got false (Downloaded=%d, Total=%d)", res.Downloaded, res.TotalBytes)
	}
	if res.Downloaded >= res.TotalBytes {
		t.Fatalf("expected resumed download to fetch fewer bytes than total: Downloaded=%d Total=%d", res.Downloaded, res.TotalBytes)
	}
	got, err := os.ReadFile(res.OutPath)
	if err != nil {
		t.Fatal(err)
	}
	gotSum := sha256.Sum256(got)
	if hex.EncodeToString(gotSum[:]) != sum {
		t.Fatalf("checksum mismatch after pause/unpause")
	}
}

func TestManagerPauseUnpauseContentDispositionResumes(t *testing.T) {
	const size = 4 << 20 // 4 MiB
	data, sum := makePayload(t, size)
	modTime := time.Now().UTC().Truncate(time.Second)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Disposition", `attachment; filename="resolved-archive.bin"`)
		http.ServeContent(w, r, "resolved-archive.bin", modTime, bytes.NewReader(data))
	}))
	defer srv.Close()

	dir := t.TempDir()
	client, err := gdl.NewClient(gdl.DefaultConfig())
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()

	mgr := gdl.NewManager(client)
	defer mgr.Shutdown()

	pausedCh := make(chan struct{}, 1)
	var pausedOnce atomic.Bool

	task, err := mgr.Add(gdl.Request{
		URIs:         []string{srv.URL + "/download?id=42"},
		Dir:          dir,
		Split:        4,
		MinSplitSize: 512 << 10,
		RateLimit:    2 << 20,
		ProgressTick: 20 * time.Millisecond,
		OnProgress: func(p gdl.Progress) {
			if p.CompletedBytes >= 1<<20 && pausedOnce.CompareAndSwap(false, true) {
				select {
				case pausedCh <- struct{}{}:
				default:
				}
			}
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	select {
	case <-pausedCh:
	case <-time.After(10 * time.Second):
		t.Fatal("timed out waiting for Content-Disposition download progress")
	}

	if err := mgr.Pause(task.GID); err != nil {
		t.Fatalf("Pause failed: %v", err)
	}
	if err := mgr.Unpause(task.GID); err != nil {
		t.Fatalf("Unpause failed: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	res, err := task.Wait(ctx)
	if err != nil {
		t.Fatalf("task failed after Content-Disposition pause/unpause: %v", err)
	}
	if filepath.Base(res.OutPath) != "resolved-archive.bin" {
		t.Fatalf("OutPath = %q, want resolved-archive.bin", res.OutPath)
	}
	if !res.Resumed {
		t.Fatalf("expected Resumed=true for Content-Disposition download, got false")
	}
	if res.Downloaded >= res.TotalBytes {
		t.Fatalf("expected resumed Content-Disposition download to fetch fewer bytes than total: Downloaded=%d Total=%d", res.Downloaded, res.TotalBytes)
	}
	got, err := os.ReadFile(res.OutPath)
	if err != nil {
		t.Fatal(err)
	}
	gotSum := sha256.Sum256(got)
	if hex.EncodeToString(gotSum[:]) != sum {
		t.Fatalf("checksum mismatch after Content-Disposition pause/unpause")
	}
}
