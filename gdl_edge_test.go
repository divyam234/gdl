package gdl

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/divyam234/gdl/engine"
)

func TestFunctionalOptionsAndClientEdgeCases(t *testing.T) {
	payload := []byte("gdl root package test payload")
	sum := sha256.Sum256(payload)
	specStr := "sha-256=" + hex.EncodeToString(sum[:])

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/ok", "/m2":
			if r.URL.Path == "/ok" && r.Header.Get("X-One") == "1" {
				w.Header().Set("X-Seen", "yes")
			}
			w.Header().Set("Content-Type", "application/octet-stream")
			_, _ = w.Write(payload)
		case "/auth":
			u, p, ok := r.BasicAuth()
			if !ok || u != "u1" || p != "p1" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			_, _ = w.Write(payload)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	// Exercise all With* options on a Request
	req := Request{URIs: []string{srv.URL + "/ok"}}
	for _, opt := range []Option{
		WithDir(t.TempDir()),
		WithOutput("opt.bin"),
		WithMirrors(srv.URL + "/m2"),
		WithSplit(4),
		WithConnections(6),
		WithMinSplitSize(256 << 10),
		WithFileAllocation("none"),
		WithContinue(true),
		WithAllowOverwrite(true),
		WithAutoFileRename(false),
		WithChecksum(specStr),
		WithHeader("X-One", "1"),
		WithHeaders(http.Header{"X-Two": {"2"}}),
		WithUserAgent("custom-ua"),
		WithReferer("https://ref.example"),
		WithBasicAuth("u1", "p1"),
		WithRateLimit(5 << 20),
		WithRetryPolicy(3, 5*time.Millisecond),
		WithTimeout(10 * time.Second),
		WithLowestSpeedLimit(100),
		WithURISelector("inorder"),
		WithRemoteTime(true),
		WithConditionalGet(false),
		WithDryRun(false),
		WithProgressFunc(func(Progress) {}),
		WithHTTP2(false),
	} {
		opt(&req)
	}
	if req.Split != 6 || req.MaxConnPerServer != 6 || len(req.URIs) != 2 || req.Headers.Get("X-One") != "1" || req.Headers.Get("X-Two") != "2" {
		t.Fatalf("With* options did not apply as expected: %+v", req)
	}

	// Download & DownloadMirrors convenience helpers
	dest1 := filepath.Join(t.TempDir(), "one.bin")
	if res, err := Download(context.Background(), srv.URL+"/ok", dest1, WithChecksum(specStr)); err != nil || res.TotalBytes != int64(len(payload)) {
		t.Fatalf("Download = %+v, %v", res, err)
	}
	dest2 := filepath.Join(t.TempDir(), "mir.bin")
	if res, err := DownloadMirrors(context.Background(), []string{srv.URL + "/404", srv.URL + "/m2"}, dest2, WithRetryPolicy(2, 5*time.Millisecond)); err != nil || res.TotalBytes != int64(len(payload)) {
		t.Fatalf("DownloadMirrors = %+v, %v", res, err)
	}

	// NewClient error cases
	if _, err := NewClient(Config{LoadCookiesPath: "/nonexistent/path/cookies.txt"}); err == nil {
		t.Fatal("expected error for missing cookies path")
	}
	if _, err := NewClient(Config{CACertPath: "/nonexistent/path/ca.pem"}); err == nil {
		t.Fatal("expected error for missing CA cert")
	}

	// Client methods: SetGlobalRateLimit, ConfigSnapshot, Do validation, OpenStream, Close idempotency
	cfg := DefaultConfig()
	cfg.UseHTTP2Batch = true
	client, err := NewClient(cfg)
	if err != nil {
		t.Fatal(err)
	}
	client.SetGlobalRateLimit(2 << 20)
	client.SetGlobalRateLimit(0)
	if snap := client.ConfigSnapshot(); snap.Split != cfg.Split {
		t.Fatalf("ConfigSnapshot mismatch: %+v", snap)
	}
	if _, err := client.Do(context.Background(), Request{}); err == nil {
		t.Fatal("expected error for empty URIs")
	}
	if _, err := client.Do(context.Background(), Request{URIs: []string{"magnet:?xt=urn:btih:123"}}); err == nil || errors.Is(err, engine.ErrTorrentUnsupported) {
		t.Fatalf("expected BT parse error for malformed magnet, got %v", err)
	}

	// OpenStream success & error
	st, err := client.OpenStream(context.Background(), srv.URL+"/auth", WithBasicAuth("u1", "p1"), WithHeader("X-One", "1"))
	if err != nil {
		t.Fatalf("OpenStream error: %v", err)
	}
	got, _ := io.ReadAll(st)
	_ = st.Close()
	if !bytes.Equal(got, payload) {
		t.Fatalf("OpenStream body mismatch")
	}
	if _, err := client.OpenStream(context.Background(), srv.URL+"/404"); err == nil {
		t.Fatal("OpenStream 404 expected error")
	}

	client.Close()
	client.Close() // idempotent
}

func TestManagerLifecycleHooksAndSession(t *testing.T) {
	dir := t.TempDir()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/fast":
			_, _ = w.Write([]byte("fast-data"))
		case "/slow":
			time.Sleep(250 * time.Millisecond)
			_, _ = w.Write([]byte("slow-data"))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	var started, paused, stopped, completed, errored atomic.Int32
	cfg := DefaultConfig()
	cfg.Dir = dir
	cfg.MaxTries = 1
	cfg.Hooks = Hooks{
		OnStart:    func(gid string, req *Request) { started.Add(1) },
		OnPause:    func(gid string) { paused.Add(1) },
		OnStop:     func(gid string) { stopped.Add(1) },
		OnComplete: func(gid string, res *Result) { completed.Add(1) },
		OnError:    func(gid string, err error) { errored.Add(1) },
	}
	client, err := NewClient(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()

	mgr := NewManager(client)
	defer mgr.Shutdown()

	if mgr.Client() != client {
		t.Fatal("mgr.Client() mismatch")
	}
	if _, err := mgr.Add(Request{}); err == nil {
		t.Fatal("expected error for empty URIs in Manager.Add")
	}

	// Add paused task, update option, unpause, wait
	t1, err := mgr.Add(Request{URIs: []string{srv.URL + "/fast"}, GID: "custom-gid-1", Out: "f1.bin", Paused: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := mgr.Get("custom-gid-1"); !ok {
		t.Fatal("Get(custom-gid-1) not found")
	}
	if err := mgr.UpdateTaskOption("custom-gid-1", func(r *Request) { r.Out = "f1-renamed.bin" }); err != nil {
		t.Fatalf("UpdateTaskOption error: %v", err)
	}
	if err := mgr.Unpause("custom-gid-1"); err != nil {
		t.Fatalf("Unpause error: %v", err)
	}
	if _, err := t1.Wait(context.Background()); err != nil {
		t.Fatalf("t1.Wait error: %v", err)
	}

	// Add failing task
	t2, err := mgr.AddURL(srv.URL+"/404", WithOutput("err.bin"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := t2.Wait(context.Background()); err == nil {
		t.Fatal("expected 404 error for t2")
	}

	// Add slow task -> pause -> save session -> remove
	t3, err := mgr.AddURL(srv.URL+"/slow", WithOutput("slow.bin"))
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(30 * time.Millisecond)
	_ = mgr.Pause(t3.GID)
	sessPath := filepath.Join(dir, "sess.txt")
	if err := mgr.SaveSession(sessPath); err != nil {
		t.Fatalf("SaveSession error: %v", err)
	}
	sessData, _ := os.ReadFile(sessPath)
	if !strings.Contains(string(sessData), "/404") {
		t.Fatalf("session file missing failed task: %s", string(sessData))
	}

	if err := mgr.Remove(t3.GID); err != nil {
		t.Fatalf("Remove error: %v", err)
	}
	mgr.WaitAll()

	stat := mgr.GlobalStat()
	if stat.NumStopped < 2 {
		t.Fatalf("GlobalStat = %+v", stat)
	}
	if len(mgr.ListByStatus(StatusComplete, StatusError, StatusRemoved)) < 3 {
		t.Fatal("ListByStatus count mismatch")
	}

	if err := mgr.RemoveResult(t1.GID); err != nil {
		t.Fatalf("RemoveResult error: %v", err)
	}
	if err := mgr.RemoveResult("missing-gid"); err == nil {
		t.Fatal("RemoveResult(missing) expected error")
	}
	mgr.PurgeStopped()
	if len(mgr.ListByStatus(StatusComplete, StatusError, StatusRemoved)) != 0 {
		t.Fatal("PurgeStopped did not clear stopped tasks")
	}

	if started.Load() < 2 || completed.Load() < 1 || errored.Load() < 1 {
		t.Fatalf("hooks counts: started=%d paused=%d stopped=%d completed=%d errored=%d",
			started.Load(), paused.Load(), stopped.Load(), completed.Load(), errored.Load())
	}
}
