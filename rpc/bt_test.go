package rpc_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/divyam234/gdl"
	"github.com/divyam234/gdl/bt"
	"github.com/divyam234/gdl/rpc"
)

func TestRPCBitTorrentAddTorrentAndStatus(t *testing.T) {
	seedDir := t.TempDir()
	leechDir := t.TempDir()

	// Create 2 MiB payload file.
	payload := make([]byte, 2<<20)
	if _, err := rand.Read(payload); err != nil {
		t.Fatal(err)
	}
	wantSum := sha256.Sum256(payload)
	srcPath := filepath.Join(seedDir, "rpc-bt.bin")
	if err := os.WriteFile(srcPath, payload, 0o644); err != nil {
		t.Fatal(err)
	}

	// Minimal in-memory compact HTTP tracker.
	var mu sync.Mutex
	var swarmPeers []uint16
	tracker := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var port uint16
		fmt.Sscanf(r.URL.Query().Get("port"), "%d", &port)
		mu.Lock()
		if port > 0 {
			found := false
			for _, p := range swarmPeers {
				if p == port {
					found = true
					break
				}
			}
			if !found {
				swarmPeers = append(swarmPeers, port)
			}
		}
		var compact []byte
		ip := net.IPv4(127, 0, 0, 1).To4()
		for _, p := range swarmPeers {
			if p == port {
				continue
			}
			var entry [6]byte
			copy(entry[:4], ip)
			binary.BigEndian.PutUint16(entry[4:], p)
			compact = append(compact, entry[:]...)
		}
		mu.Unlock()
		resp, _ := bt.Encode(map[string]any{
			"interval":   int64(5),
			"complete":   int64(1),
			"incomplete": int64(1),
			"peers":      string(compact),
		})
		_, _ = w.Write(resp)
	}))
	defer tracker.Close()

	torrentBytes, meta, err := bt.BuildTorrent(srcPath, 128<<10, []string{tracker.URL + "/announce"}, "")
	if err != nil {
		t.Fatalf("BuildTorrent: %v", err)
	}

	// Start local seeder session.
	seedCtx, seedCancel := context.WithCancel(context.Background())
	defer seedCancel()
	seeder, err := bt.NewSessionFromMetainfo(meta, bt.Config{
		Dir:        seedDir,
		ListenPort: "0",
		SeedOnly:   true,
	})
	if err != nil {
		t.Fatalf("NewSessionFromMetainfo: %v", err)
	}
	go func() { _, _ = seeder.Run(seedCtx) }()
	time.Sleep(100 * time.Millisecond)

	// Start RPC server.
	cfg := gdl.DefaultConfig()
	cfg.Dir = leechDir
	cfg.EnableDHT = false
	cfg.EnableLPD = false
	cfg.ListenPort = "0"
	client, err := gdl.NewClient(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	mgr := gdl.NewManager(client)
	defer mgr.Shutdown()
	srv := httptest.NewServer(rpc.NewServer(mgr, rpc.Options{AllowOriginAll: true, Version: "test"}))
	defer srv.Close()

	callRPC := func(method string, params ...any) map[string]any {
		t.Helper()
		body, _ := json.Marshal(map[string]any{
			"jsonrpc": "2.0",
			"id":      "1",
			"method":  method,
			"params":  params,
		})
		resp, err := http.Post(srv.URL+"/jsonrpc", "application/json", bytes.NewReader(body))
		if err != nil {
			t.Fatalf("RPC %s: %v", method, err)
		}
		defer resp.Body.Close()
		var out map[string]any
		if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
			t.Fatalf("decode %s: %v", method, err)
		}
		if out["error"] != nil {
			t.Fatalf("RPC %s error: %v", method, out["error"])
		}
		return out
	}

	// Verify aria2.getVersion includes BitTorrent.
	ver := callRPC("aria2.getVersion")
	feats := ver["result"].(map[string]any)["enabledFeatures"].([]any)
	hasBT := false
	for _, f := range feats {
		if f == "BitTorrent" {
			hasBT = true
		}
	}
	if !hasBT {
		t.Fatalf("expected BitTorrent in enabledFeatures, got %v", feats)
	}

	// Add torrent via aria2.addTorrent.
	b64 := base64.StdEncoding.EncodeToString(torrentBytes)
	addResp := callRPC("aria2.addTorrent", b64, []string{}, map[string]any{
		"dir":        leechDir,
		"seed-ratio": "0",
		"enable-dht": "false",
	})
	gid := addResp["result"].(string)
	if gid == "" {
		t.Fatal("empty GID from aria2.addTorrent")
	}

	// Poll until complete.
	deadline := time.Now().Add(15 * time.Second)
	var statusMap map[string]any
	for time.Now().Before(deadline) {
		st := callRPC("aria2.tellStatus", gid)
		statusMap = st["result"].(map[string]any)
		if statusMap["status"] == "complete" {
			break
		}
		if statusMap["status"] == "error" {
			t.Fatalf("torrent download errored: %v", statusMap["errorMessage"])
		}
		time.Sleep(50 * time.Millisecond)
	}
	if statusMap["status"] != "complete" {
		t.Fatalf("torrent did not complete in time, last status: %v", statusMap)
	}
	if statusMap["infoHash"] != meta.InfoHash.Hex() {
		t.Fatalf("infoHash mismatch: got %v want %s", statusMap["infoHash"], meta.InfoHash.Hex())
	}

	// Verify gdl.tellTaskDetail returns torrent fields.
	detailResp := callRPC("gdl.tellTaskDetail", gid)
	detail := detailResp["result"].(map[string]any)
	if detail["isTorrent"] != true || detail["infoHash"] != meta.InfoHash.Hex() {
		t.Fatalf("unexpected tellTaskDetail: %v", detail)
	}

	// Verify aria2.getPeers succeeds.
	_ = callRPC("aria2.getPeers", gid)

	// Verify downloaded file SHA-256 matches original.
	gotBytes, err := os.ReadFile(filepath.Join(leechDir, "rpc-bt.bin"))
	if err != nil {
		t.Fatalf("read downloaded file: %v", err)
	}
	if sha256.Sum256(gotBytes) != wantSum {
		t.Fatalf("SHA-256 mismatch on RPC torrent download")
	}
}

func TestRPCInspectTorrentMultiFileAndURL(t *testing.T) {
	root := filepath.Join(t.TempDir(), "Season1")
	if err := os.MkdirAll(filepath.Join(root, "Subs"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "ep01.mkv"), bytes.Repeat([]byte("a"), 2048), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "Subs", "ep01.srt"), bytes.Repeat([]byte("b"), 512), 0o644); err != nil {
		t.Fatal(err)
	}

	torrentBytes, meta, err := bt.BuildTorrent(root, 16<<10, []string{"http://tracker.example/announce"}, "test-comment")
	if err != nil {
		t.Fatalf("BuildTorrent: %v", err)
	}

	torrentSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/x-bittorrent")
		_, _ = w.Write(torrentBytes)
	}))
	defer torrentSrv.Close()

	cfg := gdl.DefaultConfig()
	cfg.Dir = t.TempDir()
	client, err := gdl.NewClient(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	mgr := gdl.NewManager(client)
	defer mgr.Shutdown()
	srv := httptest.NewServer(rpc.NewServer(mgr, rpc.Options{AllowOriginAll: true, Version: "test"}))
	defer srv.Close()

	callInspect := func(src string) map[string]any {
		t.Helper()
		body, _ := json.Marshal(map[string]any{
			"jsonrpc": "2.0",
			"id":      "1",
			"method":  "gdl.inspectTorrent",
			"params":  []any{src},
		})
		resp, err := http.Post(srv.URL+"/jsonrpc", "application/json", bytes.NewReader(body))
		if err != nil {
			t.Fatalf("inspectTorrent HTTP: %v", err)
		}
		defer resp.Body.Close()
		var out map[string]any
		if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
			t.Fatalf("decode: %v", err)
		}
		if out["error"] != nil {
			t.Fatalf("inspectTorrent error: %v", out["error"])
		}
		return out["result"].(map[string]any)
	}

	// 1. Base64 inspection
	resB64 := callInspect(base64.StdEncoding.EncodeToString(torrentBytes))
	if resB64["name"] != "Season1" {
		t.Fatalf("name = %v, want Season1", resB64["name"])
	}
	if resB64["infoHash"] != meta.InfoHash.Hex() {
		t.Fatalf("infoHash = %v, want %s", resB64["infoHash"], meta.InfoHash.Hex())
	}
	if resB64["isMultiFile"] != true {
		t.Fatalf("isMultiFile = %v, want true", resB64["isMultiFile"])
	}
	files := resB64["files"].([]any)
	if len(files) != 2 {
		t.Fatalf("files len = %d, want 2", len(files))
	}

	// 2. Remote .torrent URL inspection
	resURL := callInspect(torrentSrv.URL + "/Season1.torrent")
	if resURL["infoHash"] != meta.InfoHash.Hex() {
		t.Fatalf("URL inspect infoHash = %v, want %s", resURL["infoHash"], meta.InfoHash.Hex())
	}
	if len(resURL["files"].([]any)) != 2 {
		t.Fatalf("URL inspect files len = %d, want 2", len(resURL["files"].([]any)))
	}
}
