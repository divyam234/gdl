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
	"github.com/divyam234/gdl/state"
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
	seeder, err := bt.NewSessionFromMetainfo(meta, bt.Config{
		Dir:        seedDir,
		ListenPort: "0",
		SeedOnly:   true,
	})
	if err != nil {
		seedCancel()
		t.Fatalf("NewSessionFromMetainfo: %v", err)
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

func TestRPCPausedTorrentRegressionsAndHTTPDetailPath(t *testing.T) {
	// Use a relative download dir inside a temp cwd to catch double-joined dir/dir/name bugs.
	workDir := t.TempDir()
	origWD, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(workDir); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(origWD) })

	relDir := "downloads"
	if err := os.MkdirAll(relDir, 0o755); err != nil {
		t.Fatal(err)
	}

	// Build a multi-file torrent (2 files: a.bin and sub/b.bin).
	seedRoot := t.TempDir()
	bundleDir := filepath.Join(seedRoot, "MyBundle")
	if err := os.MkdirAll(filepath.Join(bundleDir, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	fileA := make([]byte, 256*1024)
	fileB := make([]byte, 256*1024)
	_, _ = rand.Read(fileA)
	_, _ = rand.Read(fileB)
	if err := os.WriteFile(filepath.Join(bundleDir, "a.bin"), fileA, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bundleDir, "sub", "b.bin"), fileB, 0o644); err != nil {
		t.Fatal(err)
	}
	multiTorrent, multiMeta, err := bt.BuildTorrent(bundleDir, 64*1024, nil, "")
	if err != nil {
		t.Fatal(err)
	}

	// Build a single-file torrent.
	singleSrc := filepath.Join(seedRoot, "single.bin")
	singleData := make([]byte, 128*1024)
	_, _ = rand.Read(singleData)
	if err := os.WriteFile(singleSrc, singleData, 0o644); err != nil {
		t.Fatal(err)
	}
	singleTorrent, singleMeta, err := bt.BuildTorrent(singleSrc, 32*1024, nil, "")
	if err != nil {
		t.Fatal(err)
	}

	cfg := gdl.DefaultConfig()
	cfg.Dir = relDir
	cfg.EnableDHT = false
	cfg.EnableLPD = false
	cfg.ListenPort = "0"
	cfg.RPCSaveUploadMetadata = true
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

	// 1. "Add Paused" multi-file .torrent upload populates infoHash, totalLength, torrentFiles immediately.
	multiB64 := base64.StdEncoding.EncodeToString(multiTorrent)
	mGID := callRPC("aria2.addTorrent", multiB64, []string{}, map[string]any{
		"dir":   relDir,
		"pause": "true",
	})["result"].(string)

	detail := callRPC("gdl.tellTaskDetail", mGID)["result"].(map[string]any)
	if detail["infoHash"] != multiMeta.InfoHash.Hex() {
		t.Fatalf("Add Paused infoHash = %v, want %s", detail["infoHash"], multiMeta.InfoHash.Hex())
	}
	if int64(detail["totalLength"].(float64)) != int64(len(fileA)+len(fileB)) {
		t.Fatalf("Add Paused totalLength = %v, want %d", detail["totalLength"], len(fileA)+len(fileB))
	}
	tfiles := detail["torrentFiles"].([]any)
	if len(tfiles) != 2 {
		t.Fatalf("Add Paused torrentFiles len = %d, want 2", len(tfiles))
	}
	tf0Map := tfiles[0].(map[string]any)
	tf1Map := tfiles[1].(map[string]any)
	if tf0Map["relPath"] != "MyBundle/a.bin" || tf1Map["relPath"] != "MyBundle/sub/b.bin" {
		t.Fatalf("expected torrent-relative relPath values, got %+v %+v", tf0Map["relPath"], tf1Map["relPath"])
	}
	if tf0Map["path"] != filepath.Join(relDir, "MyBundle", "a.bin") || tf1Map["path"] != filepath.Join(relDir, "MyBundle", "sub", "b.bin") {
		t.Fatalf("expected full disk path values preserved, got %+v %+v", tf0Map["path"], tf1Map["path"])
	}

	// 2. gdl.selectFiles while paused immediately updates selected flags & totalLength.
	callRPC("gdl.selectFiles", mGID, "2")
	detailSel := callRPC("gdl.tellTaskDetail", mGID)["result"].(map[string]any)
	if int64(detailSel["totalLength"].(float64)) != int64(len(fileB)) {
		t.Fatalf("after selectFiles(2) totalLength = %v, want %d", detailSel["totalLength"], len(fileB))
	}
	tf2 := detailSel["torrentFiles"].([]any)
	if tf2[0].(map[string]any)["selected"] != false || tf2[1].(map[string]any)["selected"] != true {
		t.Fatalf("after selectFiles(2) wrong selected flags: %+v", tf2)
	}
	opts := callRPC("aria2.getOption", mGID)["result"].(map[string]any)
	if opts["select-file"] != "2" {
		t.Fatalf("aria2.getOption select-file = %v, want 2", opts["select-file"])
	}

	// 3. gdl.editTask on paused .torrent upload (empty URIs) succeeds updating category, download & upload limits.
	callRPC("gdl.editTask", mGID, map[string]any{
		"category":         "Programs",
		"maxDownloadLimit": "2M",
		"maxUploadLimit":   "500K",
	})
	detailEdited := callRPC("gdl.tellTaskDetail", mGID)["result"].(map[string]any)
	if detailEdited["category"] != "Programs" || int64(detailEdited["rateLimit"].(float64)) != 2*1024*1024 || int64(detailEdited["uploadLimit"].(float64)) != 500*1024 {
		t.Fatalf("edited torrent detail mismatch: %+v", detailEdited)
	}
	optsEdited := callRPC("aria2.getOption", mGID)["result"].(map[string]any)
	if optsEdited["max-upload-limit"] != "512000" {
		t.Fatalf("aria2.getOption max-upload-limit = %v, want 512000", optsEdited["max-upload-limit"])
	}

	// 4. Write partial piece 0 for multi-file torrent in relative dir and confirm fileMissing=false & no double-join.
	callRPC("gdl.selectFiles", mGID, "1,2")
	stM, err := bt.OpenStorageWithOptions(multiMeta, relDir, bt.StorageOptions{AllocMode: "none"})
	if err != nil {
		t.Fatal(err)
	}
	if err := stM.WritePiece(0, fileA[:64*1024]); err != nil {
		t.Fatal(err)
	}
	_ = stM.SaveResume(1234)
	_ = stM.Close()
	// Refresh offline snapshot via selectFiles so task has completed bytes in relative dir.
	callRPC("gdl.selectFiles", mGID, "1,2")
	dM := callRPC("gdl.tellTaskDetail", mGID)["result"].(map[string]any)
	if dM["fileMissing"] == true {
		t.Fatalf("expected fileMissing=false for intact multi-file paused torrent in relative dir, got %+v", dM)
	}
	if dM["outPath"] != filepath.Join(relDir, "MyBundle") {
		t.Fatalf("outPath = %q, want %q", dM["outPath"], filepath.Join(relDir, "MyBundle"))
	}

	// 5. Delete one file (a.bin) of paused multi-file torrent -> fileMissing=true and PruneMissing reconciles without leaking .gdl.bt.
	if err := os.Remove(filepath.Join(relDir, "MyBundle", "a.bin")); err != nil {
		t.Fatal(err)
	}
	dMissing := callRPC("gdl.tellTaskDetail", mGID)["result"].(map[string]any)
	if dMissing["fileMissing"] != true {
		t.Fatalf("expected fileMissing=true after deleting a.bin, got %+v", dMissing)
	}
	callRPC("gdl.pruneMissing")
	if _, err := os.Stat(bt.ResumePath(relDir, multiMeta.InfoHash.Hex())); !os.IsNotExist(err) {
		t.Fatalf("expected .gdl.bt cleaned after PruneMissing invalidated all pieces, err=%v", err)
	}

	// 6. Recreate files and test DeleteTask(gid, true) deletes all files, empty subdirs, root dir, .gdl.bt, and saved .torrent while keeping relDir.
	stM2, err := bt.OpenStorageWithOptions(multiMeta, relDir, bt.StorageOptions{AllocMode: "none"})
	if err != nil {
		t.Fatal(err)
	}
	_ = stM2.SaveResume(0)
	_ = stM2.Close()
	callRPC("gdl.deleteTask", mGID, map[string]any{"deleteFiles": true})
	for _, gone := range []string{
		filepath.Join(relDir, "MyBundle", "a.bin"),
		filepath.Join(relDir, "MyBundle", "sub", "b.bin"),
		filepath.Join(relDir, "MyBundle", "sub"),
		filepath.Join(relDir, "MyBundle"),
		bt.ResumePath(relDir, multiMeta.InfoHash.Hex()),
		filepath.Join(relDir, multiMeta.InfoHash.Hex()+".torrent"),
	} {
		if _, err := os.Stat(gone); !os.IsNotExist(err) {
			t.Fatalf("expected %s deleted by deleteTask, stat err=%v", gone, err)
		}
	}
	if fi, err := os.Stat(relDir); err != nil || !fi.IsDir() {
		t.Fatalf("expected download dir %s preserved, err=%v", relDir, err)
	}

	// 7. Single-file torrent with explicit -o override in relative dir -> writes to override path, fileMissing=false.
	sGID := callRPC("aria2.addTorrent", base64.StdEncoding.EncodeToString(singleTorrent), []string{}, map[string]any{
		"dir":   relDir,
		"out":   "renamed.bin",
		"pause": "true",
	})["result"].(string)
	stS, err := bt.OpenStorageWithOptions(singleMeta, relDir, bt.StorageOptions{Out: "renamed.bin", AllocMode: "none"})
	if err != nil {
		t.Fatal(err)
	}
	if err := stS.WritePiece(0, singleData[:32*1024]); err != nil {
		t.Fatal(err)
	}
	_ = stS.SaveResume(0)
	_ = stS.Close()
	callRPC("gdl.selectFiles", sGID, "1")
	dS := callRPC("gdl.tellTaskDetail", sGID)["result"].(map[string]any)
	if dS["fileMissing"] == true {
		t.Fatalf("expected fileMissing=false for single-file torrent with -o override, got %+v", dS)
	}
	if dS["outPath"] != filepath.Join(relDir, "renamed.bin") {
		t.Fatalf("single-file outPath = %q, want %q", dS["outPath"], filepath.Join(relDir, "renamed.bin"))
	}
	sFiles := dS["torrentFiles"].([]any)
	sFile0 := sFiles[0].(map[string]any)
	if sFile0["relPath"] != "single.bin" || sFile0["path"] != filepath.Join(relDir, "renamed.bin") {
		t.Fatalf("single-file relPath/path mismatch: relPath=%v path=%v", sFile0["relPath"], sFile0["path"])
	}

	// 8. HTTP download in non-CWD dir: tellTaskDetail returns full outPath and loads real .gdl segment blocks.
	httpDir := t.TempDir()
	httpFile := filepath.Join(httpDir, "seg.bin")
	const totalHTTP int64 = 4 << 20
	if err := os.WriteFile(httpFile, make([]byte, 1<<20), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := state.Save(state.ControlPath(httpFile), &state.ControlFile{
		TotalSize: totalHTTP,
		Completed: []state.Range{{Start: 0, End: 1 << 20}},
	}); err != nil {
		t.Fatal(err)
	}
	hGID := callRPC("aria2.addUri", []string{"http://example.invalid/seg.bin"}, map[string]any{
		"dir":   httpDir,
		"out":   "seg.bin",
		"pause": "true",
		"split": "4",
	})["result"].(string)
	hDetail := callRPC("gdl.tellTaskDetail", hGID)["result"].(map[string]any)
	if hDetail["outPath"] != httpFile {
		t.Fatalf("HTTP detail outPath = %q, want %q", hDetail["outPath"], httpFile)
	}
	segs := hDetail["segments"].([]any)
	firstSeg := segs[0].(map[string]any)
	if firstSeg["status"] != "completed" {
		t.Fatalf("expected segment 0 completed from real .gdl sidecar in %s, got %+v", httpDir, firstSeg)
	}
}

func TestRPCMagnetNoDNAndDifferingDNNotPoisoned(t *testing.T) {
	seedRoot := t.TempDir()
	payload := make([]byte, 128*1024)
	_, _ = rand.Read(payload)
	srcPath := filepath.Join(seedRoot, "ActualName.bin")
	if err := os.WriteFile(srcPath, payload, 0o644); err != nil {
		t.Fatal(err)
	}
	_, meta, err := bt.BuildTorrent(srcPath, 32*1024, nil, "")
	if err != nil {
		t.Fatal(err)
	}

	seedCtx, seedCancel := context.WithCancel(context.Background())
	seeder, err := bt.NewSessionFromMetainfo(meta, bt.Config{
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

	leechBase := t.TempDir()
	origWD, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(leechBase); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(origWD) })
	relDir := "dl"

	cfg := gdl.DefaultConfig()
	cfg.Dir = relDir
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

	cases := []struct {
		name   string
		magnet string
	}{
		{"no dn", fmt.Sprintf("magnet:?xt=urn:btih:%s&x.pe=127.0.0.1:%d", meta.InfoHash.Hex(), port)},
		{"differing dn", fmt.Sprintf("magnet:?xt=urn:btih:%s&dn=WrongDisplayName&x.pe=127.0.0.1:%d", meta.InfoHash.Hex(), port)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			task, err := mgr.Add(gdl.Request{
				URIs: []string{tc.magnet},
				Dir:  relDir,
			})
			if err != nil {
				t.Fatal(err)
			}
			// Wait for completion (or metadata + download) with SeedRatio=0.
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			if _, err := task.Wait(ctx); err != nil {
				t.Fatalf("magnet download failed: %v", err)
			}
			snap, ok := mgr.Get(task.GID)
			if !ok {
				t.Fatal("task missing")
			}
			if snap.Out != "" {
				t.Fatalf("expected magnet task.Out to stay empty (not poisoned), got %q", snap.Out)
			}
			if snap.FileMissing {
				t.Fatalf("expected FileMissing=false for completed magnet in relative dir")
			}
			if got := mgr.ResolveOutPath(snap); got != filepath.Join(relDir, "ActualName.bin") {
				t.Fatalf("ResolveOutPath = %q, want %q", got, filepath.Join(relDir, "ActualName.bin"))
			}
			// Clean up downloaded file before next subtest.
			_ = mgr.DeleteTask(task.GID, true)
		})
	}
}

func TestRPCRetryTorrentUploadEmptyURIs(t *testing.T) {
	seedDir := t.TempDir()
	leechDir := t.TempDir()

	payload := make([]byte, 256*1024)
	if _, err := rand.Read(payload); err != nil {
		t.Fatal(err)
	}
	wantSum := sha256.Sum256(payload)
	srcPath := filepath.Join(seedDir, "retry-bt.bin")
	if err := os.WriteFile(srcPath, payload, 0o644); err != nil {
		t.Fatal(err)
	}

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

	torrentBytes, meta, err := bt.BuildTorrent(srcPath, 64*1024, []string{tracker.URL + "/announce"}, "")
	if err != nil {
		t.Fatal(err)
	}

	seedCtx, seedCancel := context.WithCancel(context.Background())
	seeder, err := bt.NewSessionFromMetainfo(meta, bt.Config{
		Dir:        seedDir,
		ListenPort: "0",
		SeedOnly:   true,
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
	for i := 0; i < 100 && seeder.ListenPort() == 0; i++ {
		time.Sleep(10 * time.Millisecond)
	}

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
		body, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": "1", "method": method, "params": params})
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

	waitComplete := func(gid string) {
		t.Helper()
		deadline := time.Now().Add(15 * time.Second)
		for time.Now().Before(deadline) {
			st := callRPC("aria2.tellStatus", gid)["result"].(map[string]any)
			if st["status"] == "complete" {
				return
			}
			if st["status"] == "error" {
				t.Fatalf("torrent %s errored: %v", gid, st["errorMessage"])
			}
			time.Sleep(50 * time.Millisecond)
		}
		t.Fatalf("timed out waiting for torrent %s to complete", gid)
	}

	b64 := base64.StdEncoding.EncodeToString(torrentBytes)
	origGID := callRPC("aria2.addTorrent", b64, []string{}, map[string]any{
		"dir":                leechDir,
		"seed-ratio":         "0",
		"enable-dht":         "false",
		"max-download-limit": "10M",
		"bt-sequential":      "true",
	})["result"].(string)
	waitComplete(origGID)

	// Delete the completed file so retry genuinely re-downloads from the .torrent upload data.
	outFile := filepath.Join(leechDir, "retry-bt.bin")
	if err := os.Remove(outFile); err != nil {
		t.Fatal(err)
	}

	retryGID := callRPC("gdl.retryTask", origGID)["result"].(string)
	if retryGID == "" || retryGID == origGID {
		t.Fatalf("expected distinct retryGID, got %q (orig=%q)", retryGID, origGID)
	}
	waitComplete(retryGID)

	got, err := os.ReadFile(outFile)
	if err != nil {
		t.Fatalf("read retried file: %v", err)
	}
	if sha256.Sum256(got) != wantSum {
		t.Fatal("SHA-256 mismatch on retried .torrent upload")
	}

	opts := callRPC("aria2.getOption", retryGID)["result"].(map[string]any)
	if opts["max-download-limit"] != "10485760" || opts["bt-sequential"] != "true" || opts["seed-ratio"] != "0" {
		t.Fatalf("expected copied options on retried task, got %+v", opts)
	}
}

func TestRPCMagnetPauseResumePreservesXPEPeers(t *testing.T) {
	seedDir := t.TempDir()
	leechDir := t.TempDir()

	payload := make([]byte, 1<<20)
	if _, err := rand.Read(payload); err != nil {
		t.Fatal(err)
	}
	wantSum := sha256.Sum256(payload)
	srcPath := filepath.Join(seedDir, "magnet-resume.bin")
	if err := os.WriteFile(srcPath, payload, 0o644); err != nil {
		t.Fatal(err)
	}
	_, meta, err := bt.BuildTorrent(srcPath, 32*1024, nil, "")
	if err != nil {
		t.Fatal(err)
	}

	seedCtx, seedCancel := context.WithCancel(context.Background())
	seeder, err := bt.NewSessionFromMetainfo(meta, bt.Config{
		Dir:            seedDir,
		ListenPort:     "0",
		SeedOnly:       true,
		MaxUploadSpeed: 384 << 10,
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
	for i := 0; i < 100 && seeder.ListenPort() == 0; i++ {
		time.Sleep(10 * time.Millisecond)
	}
	if seeder.ListenPort() == 0 {
		t.Fatal("seeder listen port not ready")
	}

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
		body, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": "1", "method": method, "params": params})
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

	magnet := fmt.Sprintf("magnet:?xt=urn:btih:%s&dn=WrongName&x.pe=127.0.0.1:%d", meta.InfoHash.Hex(), seeder.ListenPort())
	gid := callRPC("aria2.addUri", []string{magnet}, map[string]any{
		"dir":        leechDir,
		"seed-ratio": "0",
	})["result"].(string)

	deadline := time.Now().Add(15 * time.Second)
	var gotPartial bool
	for time.Now().Before(deadline) {
		det := callRPC("gdl.tellTaskDetail", gid)["result"].(map[string]any)
		if det["status"] == "error" {
			t.Fatalf("magnet errored before pause: %v", det["errorMessage"])
		}
		tfs, _ := det["torrentFiles"].([]any)
		comp, _ := det["completedLength"].(float64)
		if len(tfs) > 0 && comp >= 128*1024 {
			gotPartial = true
			break
		}
		if det["status"] == "complete" {
			t.Fatal("magnet completed before we could pause")
		}
		time.Sleep(25 * time.Millisecond)
	}
	if !gotPartial {
		t.Fatal("timed out waiting for magnet metadata and >=128 KiB partial progress")
	}

	callRPC("aria2.pause", gid)
	var pausedDet map[string]any
	deadline = time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		pausedDet = callRPC("gdl.tellTaskDetail", gid)["result"].(map[string]any)
		if pausedDet["status"] == "paused" {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if pausedDet["status"] != "paused" {
		t.Fatalf("expected paused status, got %+v", pausedDet)
	}
	if pausedDet["fileMissing"] == true {
		t.Fatalf("expected fileMissing=false on paused magnet, got %+v", pausedDet)
	}
	if pausedDet["out"] != "" {
		t.Fatalf("expected out==\"\" on magnet (not poisoned), got %q", pausedDet["out"])
	}

	seeder.SetMaxUploadSpeed(0)
	callRPC("aria2.unpause", gid)

	deadline = time.Now().Add(15 * time.Second)
	var finalDet map[string]any
	for time.Now().Before(deadline) {
		finalDet = callRPC("gdl.tellTaskDetail", gid)["result"].(map[string]any)
		if finalDet["status"] == "complete" {
			break
		}
		if finalDet["status"] == "error" {
			t.Fatalf("resumed magnet errored: %v", finalDet["errorMessage"])
		}
		time.Sleep(50 * time.Millisecond)
	}
	if finalDet["status"] != "complete" {
		t.Fatalf("resumed magnet did not complete in time (x.pe peer lost?): %+v", finalDet)
	}

	got, err := os.ReadFile(filepath.Join(leechDir, "magnet-resume.bin"))
	if err != nil {
		t.Fatalf("read resumed magnet file: %v", err)
	}
	if sha256.Sum256(got) != wantSum {
		t.Fatal("SHA-256 mismatch on resumed magnet download")
	}
}
