package rpc_test

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/divyam234/gdl"
	"github.com/divyam234/gdl/rpc"
	"github.com/divyam234/gdl/state"
)

func TestJSONRPCAddURIAndTellStatus(t *testing.T) {
	payload := bytes.Repeat([]byte("hello-gdl-rpc-"), 4096)
	fileSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.ServeContent(w, r, "test.bin", time.Now(), bytes.NewReader(payload))
	}))
	defer fileSrv.Close()

	client, err := gdl.NewClient(gdl.DefaultConfig())
	if err != nil {
		t.Fatal(err)
	}
	mgr := gdl.NewManager(client)
	defer mgr.Shutdown()

	rpcSrv := httptest.NewServer(rpc.NewServer(mgr, rpc.Options{Secret: "s3cr3t", AllowOriginAll: true}))
	defer rpcSrv.Close()

	dir := t.TempDir()
	addBody, _ := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"id":      "1",
		"method":  "aria2.addUri",
		"params": []any{
			"token:s3cr3t",
			[]string{fileSrv.URL + "/test.bin"},
			map[string]any{"dir": dir, "out": "rpc_out.bin"},
		},
	})
	resp, err := http.Post(rpcSrv.URL+"/jsonrpc", "application/json", bytes.NewReader(addBody))
	if err != nil {
		t.Fatal(err)
	}
	var addRes struct {
		Result string `json:"result"`
		Error  any    `json:"error"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&addRes); err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if addRes.Error != nil || addRes.Result == "" {
		t.Fatalf("addUri failed: %+v", addRes)
	}

	mgr.WaitAll()

	tellBody, _ := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"id":      "2",
		"method":  "aria2.tellStatus",
		"params":  []any{"token:s3cr3t", addRes.Result},
	})
	resp2, err := http.Post(rpcSrv.URL+"/jsonrpc", "application/json", bytes.NewReader(tellBody))
	if err != nil {
		t.Fatal(err)
	}
	var tellRes struct {
		Result map[string]any `json:"result"`
	}
	if err := json.NewDecoder(resp2.Body).Decode(&tellRes); err != nil {
		t.Fatal(err)
	}
	resp2.Body.Close()
	if tellRes.Result["status"] != "complete" {
		t.Fatalf("expected complete status, got %+v", tellRes.Result)
	}
	if _, err := filepath.Abs(filepath.Join(dir, "rpc_out.bin")); err != nil {
		t.Fatal(err)
	}
}

func TestJSONRPCExtendedMethods(t *testing.T) {
	payload := bytes.Repeat([]byte("rpc-extended-"), 1024)
	fileSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.ServeContent(w, r, "ext.bin", time.Now(), bytes.NewReader(payload))
	}))
	defer fileSrv.Close()

	client, err := gdl.NewClient(gdl.DefaultConfig())
	if err != nil {
		t.Fatal(err)
	}
	mgr := gdl.NewManager(client)
	defer mgr.Shutdown()

	sessPath := filepath.Join(t.TempDir(), "session.txt")
	rpcSrv := httptest.NewServer(rpc.NewServer(mgr, rpc.Options{
		Secret:          "tok",
		SaveSessionPath: sessPath,
	}))
	defer rpcSrv.Close()

	call := func(method string, params ...any) map[string]any {
		t.Helper()
		p := append([]any{"token:tok"}, params...)
		if method == "system.listMethods" || method == "system.listNotifications" {
			p = nil
		}
		body, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": "1", "method": method, "params": p})
		resp, err := http.Post(rpcSrv.URL+"/jsonrpc", "application/json", bytes.NewReader(body))
		if err != nil {
			t.Fatalf("%s failed: %v", method, err)
		}
		defer resp.Body.Close()
		var out map[string]any
		if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
			t.Fatalf("%s decode failed: %v", method, err)
		}
		if out["error"] != nil {
			t.Fatalf("%s returned error: %v", method, out["error"])
		}
		return out
	}

	out := call("aria2.addUri", []string{fileSrv.URL + "/ext.bin"}, map[string]any{"dir": t.TempDir(), "out": "ext.bin"})
	gid := out["result"].(string)
	mgr.WaitAll()

	uris := call("aria2.getUris", gid)["result"].([]any)
	if len(uris) != 1 {
		t.Fatalf("expected 1 uri, got %v", uris)
	}
	files := call("aria2.getFiles", gid)["result"].([]any)
	if len(files) != 1 {
		t.Fatalf("expected 1 file, got %v", files)
	}
	opt := call("aria2.getOption", gid)["result"].(map[string]any)
	if opt["out"] != "ext.bin" {
		t.Fatalf("unexpected option: %v", opt)
	}
	if call("aria2.changeOption", gid, map[string]string{"max-download-limit": "1M"})["result"] != "OK" {
		t.Fatal("changeOption failed")
	}
	gopt := call("aria2.getGlobalOption")["result"].(map[string]any)
	if gopt["split"] == "" {
		t.Fatalf("unexpected global option: %v", gopt)
	}
	if call("aria2.pauseAll")["result"] != "OK" || call("aria2.unpauseAll")["result"] != "OK" {
		t.Fatal("pauseAll/unpauseAll failed")
	}
	sess := call("aria2.getSessionInfo")["result"].(map[string]any)
	if sess["sessionId"] == "" {
		t.Fatalf("missing sessionId: %v", sess)
	}
	if call("aria2.saveSession")["result"] != "OK" {
		t.Fatal("saveSession failed")
	}
	if call("aria2.removeDownloadResult", gid)["result"] != "OK" {
		t.Fatal("removeDownloadResult failed")
	}
	notifs := call("system.listNotifications")["result"].([]any)
	if len(notifs) == 0 {
		t.Fatal("expected notifications list")
	}
}

func TestContentDispositionTaskListFilenameAndAutoCategory(t *testing.T) {
	payload := bytes.Repeat([]byte("zip-payload-data"), 16384) // 256 KiB
	releaseBody := make(chan struct{})
	fileSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Disposition", `attachment; filename="release.zip"`)
		w.Header().Set("Content-Length", "262144")
		w.Header().Set("Accept-Ranges", "bytes")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(payload[:4096])
		if fl, ok := w.(http.Flusher); ok {
			fl.Flush()
		}
		<-releaseBody
		_, _ = w.Write(payload[4096:])
	}))
	defer fileSrv.Close()

	client, err := gdl.NewClient(gdl.DefaultConfig())
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	mgr := gdl.NewManager(client)
	defer mgr.Shutdown()

	rpcSrv := httptest.NewServer(rpc.NewServer(mgr, rpc.Options{AllowOriginAll: true}))
	defer rpcSrv.Close()

	call := func(method string, params ...any) map[string]any {
		body, _ := json.Marshal(map[string]any{
			"jsonrpc": "2.0",
			"id":      "1",
			"method":  method,
			"params":  params,
		})
		resp, err := http.Post(rpcSrv.URL+"/jsonrpc", "application/json", bytes.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var out map[string]any
		if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
			t.Fatal(err)
		}
		return out
	}

	dir := t.TempDir()
	addRes := call("aria2.addUri", []string{fileSrv.URL + "/download?id=99"}, map[string]string{
		"dir":   dir,
		"split": "1",
	})
	gid, ok := addRes["result"].(string)
	if !ok || gid == "" {
		t.Fatalf("unexpected addUri response: %+v", addRes)
	}

	// Poll tellActive (used by the task list) while the download is still in flight.
	deadline := time.Now().Add(5 * time.Second)
	var seenActiveFilename, seenActiveCategory bool
	for time.Now().Before(deadline) {
		res := call("aria2.tellActive")
		items, _ := res["result"].([]any)
		if len(items) == 1 {
			item, _ := items[0].(map[string]any)
			files, _ := item["files"].([]any)
			if len(files) > 0 {
				f0, _ := files[0].(map[string]any)
				if p, _ := f0["path"].(string); filepath.Base(p) == "release.zip" {
					seenActiveFilename = true
				}
			}
			if cat, _ := item["category"].(string); cat == "Compressed" {
				seenActiveCategory = true
			}
			if seenActiveFilename && seenActiveCategory {
				break
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	close(releaseBody)

	if !seenActiveFilename {
		t.Fatal("expected tellActive files[0].path to expose Content-Disposition filename release.zip while active")
	}
	if !seenActiveCategory {
		t.Fatal("expected tellActive category to auto-assign Compressed from Content-Disposition filename while active")
	}

	// Wait for completion and verify tellStopped as well.
	deadline = time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		res := call("aria2.tellStopped", 0, 10)
		items, _ := res["result"].([]any)
		if len(items) == 1 {
			item, _ := items[0].(map[string]any)
			files, _ := item["files"].([]any)
			f0, _ := files[0].(map[string]any)
			if p, _ := f0["path"].(string); filepath.Base(p) != "release.zip" {
				t.Fatalf("tellStopped files[0].path = %q, want basename release.zip", p)
			}
			if cat, _ := item["category"].(string); cat != "Compressed" {
				t.Fatalf("tellStopped category = %q, want Compressed", cat)
			}
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("timed out waiting for task to appear in tellStopped")
}

func TestDeleteTaskCleansFilesOnDisk(t *testing.T) {
	payload := bytes.Repeat([]byte("delete-test-payload-"), 16384) // 320 KiB
	releaseBody := make(chan struct{})
	fileSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/slow.bin" {
			w.Header().Set("Content-Length", "327680")
			w.Header().Set("Accept-Ranges", "bytes")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(payload[:8192])
			if fl, ok := w.(http.Flusher); ok {
				fl.Flush()
			}
			select {
			case <-releaseBody:
			case <-r.Context().Done():
				return
			}
			_, _ = w.Write(payload[8192:])
			return
		}
		http.ServeContent(w, r, "fast.bin", time.Now(), bytes.NewReader(payload))
	}))
	defer func() {
		close(releaseBody)
		fileSrv.Close()
	}()

	client, err := gdl.NewClient(gdl.DefaultConfig())
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	mgr := gdl.NewManager(client)
	defer mgr.Shutdown()

	rpcSrv := httptest.NewServer(rpc.NewServer(mgr, rpc.Options{AllowOriginAll: true}))
	defer rpcSrv.Close()

	call := func(method string, params ...any) map[string]any {
		t.Helper()
		body, _ := json.Marshal(map[string]any{
			"jsonrpc": "2.0",
			"id":      "1",
			"method":  method,
			"params":  params,
		})
		resp, err := http.Post(rpcSrv.URL+"/jsonrpc", "application/json", bytes.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var out map[string]any
		if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
			t.Fatal(err)
		}
		if out["error"] != nil {
			t.Fatalf("%s returned error: %v", method, out["error"])
		}
		return out
	}

	dir := t.TempDir()

	// 1. Active download deleted with deleteFiles: true cleans partial file + .gdl sidecar.
	activePath := filepath.Join(dir, "slow.bin")
	addActive := call("aria2.addUri", []string{fileSrv.URL + "/slow.bin"}, map[string]string{
		"dir":   dir,
		"out":   "slow.bin",
		"split": "1",
	})
	activeGID := addActive["result"].(string)

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if st, err := os.Stat(activePath); err == nil && st.Size() > 0 {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}

	if res := call("gdl.deleteTask", activeGID, map[string]any{"deleteFiles": true})["result"]; res != "OK" {
		t.Fatalf("deleteTask(active) result = %v, want OK", res)
	}
	if _, err := os.Stat(activePath); !os.IsNotExist(err) {
		t.Fatalf("expected active partial file %s to be deleted, stat err=%v", activePath, err)
	}
	if _, err := os.Stat(activePath + ".gdl"); !os.IsNotExist(err) {
		t.Fatalf("expected active .gdl sidecar to be deleted, stat err=%v", err)
	}
	if items := call("aria2.tellActive")["result"].([]any); len(items) != 0 {
		t.Fatalf("expected 0 active tasks after delete, got %d", len(items))
	}

	// 2. Completed download deleted with deleteFiles: false keeps file on disk.
	keepPath := filepath.Join(dir, "keep.bin")
	keepGID := call("aria2.addUri", []string{fileSrv.URL + "/fast.bin"}, map[string]string{
		"dir": dir,
		"out": "keep.bin",
	})["result"].(string)
	mgr.WaitAll()

	call("gdl.deleteTask", keepGID, map[string]any{"deleteFiles": false})
	if _, err := os.Stat(keepPath); err != nil {
		t.Fatalf("expected completed file %s to remain on disk when deleteFiles=false, err=%v", keepPath, err)
	}

	// 3. Completed download deleted with deleteFiles: true removes file from disk.
	dropPath := filepath.Join(dir, "drop.bin")
	dropGID := call("aria2.addUri", []string{fileSrv.URL + "/fast.bin"}, map[string]string{
		"dir": dir,
		"out": "drop.bin",
	})["result"].(string)
	mgr.WaitAll()

	call("gdl.deleteTask", dropGID, map[string]any{"deleteFiles": true})
	if _, err := os.Stat(dropPath); !os.IsNotExist(err) {
		t.Fatalf("expected completed file %s to be deleted when deleteFiles=true, err=%v", dropPath, err)
	}
}

type memStore struct {
	mu    sync.Mutex
	tasks map[string]gdl.TaskRecord
}

func (s *memStore) SaveTask(rec gdl.TaskRecord) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.tasks[rec.GID] = rec
	return nil
}
func (s *memStore) DeleteTask(gid string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.tasks, gid)
	return nil
}
func (s *memStore) PurgeStopped() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for gid, rec := range s.tasks {
		if rec.Status == gdl.StatusComplete || rec.Status == gdl.StatusError || rec.Status == gdl.StatusRemoved {
			delete(s.tasks, gid)
		}
	}
	return nil
}
func (s *memStore) ListTasks() ([]gdl.TaskRecord, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]gdl.TaskRecord, 0, len(s.tasks))
	for _, rec := range s.tasks {
		out = append(out, rec)
	}
	return out, nil
}
func (s *memStore) GetOptions() (map[string]string, error)  { return nil, nil }
func (s *memStore) SetOptions(map[string]string) error      { return nil }
func (s *memStore) ListCategories() ([]gdl.Category, error) { return nil, nil }
func (s *memStore) SaveCategory(gdl.Category) error         { return nil }
func (s *memStore) DeleteCategory(string) error             { return nil }
func (s *memStore) Close() error                            { return nil }

func TestDiskSyncFileMissingAndPruneMissing(t *testing.T) {
	payload := bytes.Repeat([]byte("disk-sync-test-"), 2048)
	fileSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.ServeContent(w, r, "asset.bin", time.Now(), bytes.NewReader(payload))
	}))
	defer fileSrv.Close()

	client, err := gdl.NewClient(gdl.DefaultConfig())
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()

	st := &memStore{tasks: make(map[string]gdl.TaskRecord)}
	mgr := gdl.NewManager(client)
	mgr.SetStore(st)
	defer mgr.Shutdown()

	rpcSrv := httptest.NewServer(rpc.NewServer(mgr, rpc.Options{AllowOriginAll: true}))
	defer rpcSrv.Close()

	call := func(method string, params ...any) map[string]any {
		t.Helper()
		body, _ := json.Marshal(map[string]any{
			"jsonrpc": "2.0",
			"id":      "1",
			"method":  method,
			"params":  params,
		})
		resp, err := http.Post(rpcSrv.URL+"/jsonrpc", "application/json", bytes.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var out map[string]any
		if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
			t.Fatal(err)
		}
		if out["error"] != nil {
			t.Fatalf("%s returned error: %v", method, out["error"])
		}
		return out
	}

	dir := t.TempDir()
	keepPath := filepath.Join(dir, "intact.bin")
	gonePath := filepath.Join(dir, "deleted_outside.bin")

	keepGID := call("aria2.addUri", []string{fileSrv.URL + "/asset.bin"}, map[string]string{"dir": dir, "out": "intact.bin"})["result"].(string)
	goneGID := call("aria2.addUri", []string{fileSrv.URL + "/asset.bin"}, map[string]string{"dir": dir, "out": "deleted_outside.bin"})["result"].(string)
	mgr.WaitAll()

	// Delete one file directly from disk outside gdl.
	if err := os.Remove(gonePath); err != nil {
		t.Fatal(err)
	}

	// 1. aria2.tellStopped and gdl.tellTaskDetail should flag fileMissing=true only for the deleted file.
	stopped := call("aria2.tellStopped", 0, 10)["result"].([]any)
	if len(stopped) != 2 {
		t.Fatalf("expected 2 stopped tasks, got %d", len(stopped))
	}
	for _, raw := range stopped {
		item := raw.(map[string]any)
		gid := item["gid"].(string)
		missing, _ := item["fileMissing"].(bool)
		if gid == goneGID && !missing {
			t.Fatalf("expected fileMissing=true for externally deleted file %s", goneGID)
		}
		if gid == keepGID && missing {
			t.Fatalf("expected fileMissing=false for intact file %s", keepGID)
		}
	}
	detail := call("gdl.tellTaskDetail", goneGID)["result"].(map[string]any)
	if missing, _ := detail["fileMissing"].(bool); !missing {
		t.Fatalf("expected tellTaskDetail fileMissing=true, got %+v", detail)
	}

	// 2. gdl.pruneMissing should remove only the missing record from memory and store.
	pruneRes := call("gdl.pruneMissing")["result"].(map[string]any)
	if removed, _ := pruneRes["removed"].(float64); int(removed) != 1 {
		t.Fatalf("expected removed=1, got %+v", pruneRes)
	}
	stoppedAfter := call("aria2.tellStopped", 0, 10)["result"].([]any)
	if len(stoppedAfter) != 1 || stoppedAfter[0].(map[string]any)["gid"] != keepGID {
		t.Fatalf("expected only %s to remain after pruneMissing, got %+v", keepGID, stoppedAfter)
	}
	if _, exists := st.tasks[goneGID]; exists {
		t.Fatalf("expected %s to be deleted from store after pruneMissing", goneGID)
	}
	if _, err := os.Stat(keepPath); err != nil {
		t.Fatalf("expected intact file to remain on disk: %v", err)
	}

	// 3. RestoreFromStore reconciles a paused task whose partial file was deleted from disk.
	partialPath := filepath.Join(dir, "partial.bin")
	if err := os.WriteFile(partialPath+".gdl", []byte(`{"version":1}`), 0o644); err != nil {
		t.Fatal(err)
	}
	st2 := &memStore{
		tasks: map[string]gdl.TaskRecord{
			"paused-missing": {
				GID:            "paused-missing",
				URIs:           []string{fileSrv.URL + "/asset.bin"},
				Dir:            dir,
				Out:            "partial.bin",
				OutPath:        partialPath,
				Status:         gdl.StatusPaused,
				TotalBytes:     int64(len(payload)),
				CompletedBytes: 4096,
			},
		},
	}
	mgr2 := gdl.NewManager(client)
	mgr2.SetStore(st2)
	defer mgr2.Shutdown()
	if err := mgr2.RestoreFromStore(); err != nil {
		t.Fatal(err)
	}
	snap, ok := mgr2.Get("paused-missing")
	if !ok {
		t.Fatal("expected paused-missing task to be restored")
	}
	if snap.Progress.CompletedBytes != 0 {
		t.Fatalf("expected reconciled CompletedBytes=0, got %d", snap.Progress.CompletedBytes)
	}
	if st2.tasks["paused-missing"].CompletedBytes != 0 {
		t.Fatalf("expected reconciled CompletedBytes=0 persisted to store, got %d", st2.tasks["paused-missing"].CompletedBytes)
	}
	if _, err := os.Stat(state.ControlPath(partialPath)); !os.IsNotExist(err) {
		t.Fatalf("expected orphaned .gdl control file to be removed, stat err=%v", err)
	}
}

func TestAddURIContinueAndOptionOverrides(t *testing.T) {
	payload := make([]byte, 64*1024)
	for i := range payload {
		payload[i] = byte(i % 251)
	}
	var gotHeader string
	var gotRange bool
	fileSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if h := r.Header.Get("X-Custom-Test"); h != "" {
			gotHeader = h
		}
		if r.Header.Get("Range") != "" {
			gotRange = true
		}
		http.ServeContent(w, r, "partial.bin", time.Now(), bytes.NewReader(payload))
	}))
	defer fileSrv.Close()

	// 1. Global continue=false, per-download continue=true + custom header + dir override -> must resume!
	cfg := gdl.DefaultConfig()
	cfg.Continue = false
	cfg.Dir = t.TempDir()
	client, err := gdl.NewClient(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()

	mgr := gdl.NewManager(client)
	defer mgr.Shutdown()

	rpcSrv := httptest.NewServer(rpc.NewServer(mgr, rpc.Options{AllowOriginAll: true}))
	defer rpcSrv.Close()

	call := func(method string, params ...any) map[string]any {
		t.Helper()
		body, _ := json.Marshal(map[string]any{
			"jsonrpc": "2.0",
			"id":      "1",
			"method":  method,
			"params":  params,
		})
		resp, err := http.Post(rpcSrv.URL+"/jsonrpc", "application/json", bytes.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var out map[string]any
		if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
			t.Fatal(err)
		}
		if out["error"] != nil {
			t.Fatalf("%s returned error: %v", method, out["error"])
		}
		return out
	}

	overrideDir := t.TempDir()
	partialPath := filepath.Join(overrideDir, "partial.bin")
	if err := os.WriteFile(partialPath, payload[:32*1024], 0o644); err != nil {
		t.Fatal(err)
	}

	call("aria2.addUri", []string{fileSrv.URL + "/partial.bin"}, map[string]any{
		"dir":      overrideDir,
		"out":      "partial.bin",
		"continue": "true",
		"header":   []string{"X-Custom-Test: override-ok"},
	})
	mgr.WaitAll()

	if !gotRange {
		t.Fatal("expected resumed download to send Range header when per-download continue=true overrides global continue=false")
	}
	if gotHeader != "override-ok" {
		t.Fatalf("expected custom RPC header override-ok, got %q", gotHeader)
	}
	gotBytes, err := os.ReadFile(partialPath)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(gotBytes, payload) {
		t.Fatalf("resumed file content mismatch: got %d bytes, want %d", len(gotBytes), len(payload))
	}
	if _, err := os.Stat(filepath.Join(overrideDir, "partial.1.bin")); !os.IsNotExist(err) {
		t.Fatal("expected resume in-place, not auto-renamed partial.1.bin")
	}

	// 2. Global continue=true (default), per-download continue=false -> must auto-rename instead of resuming.
	call("aria2.changeGlobalOption", map[string]string{"continue": "true"})
	call("aria2.addUri", []string{fileSrv.URL + "/partial.bin"}, map[string]any{
		"dir":      overrideDir,
		"out":      "partial.bin",
		"continue": "false",
	})
	mgr.WaitAll()

	renamedBytes, err := os.ReadFile(filepath.Join(overrideDir, "partial.1.bin"))
	if err != nil {
		t.Fatalf("expected per-download continue=false to auto-rename to partial.1.bin: %v", err)
	}
	if !bytes.Equal(renamedBytes, payload) {
		t.Fatalf("renamed file content mismatch: got %d bytes, want %d", len(renamedBytes), len(payload))
	}
}

func TestPaginationAndGlobalStatStoppedTotal(t *testing.T) {
	payload := bytes.Repeat([]byte("page-"), 128)
	fileSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.ServeContent(w, r, "item.bin", time.Now(), bytes.NewReader(payload))
	}))
	defer fileSrv.Close()

	cfg := gdl.DefaultConfig()
	cfg.Dir = t.TempDir()
	client, err := gdl.NewClient(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	mgr := gdl.NewManager(client)
	defer mgr.Shutdown()

	rpcSrv := httptest.NewServer(rpc.NewServer(mgr, rpc.Options{AllowOriginAll: true}))
	defer rpcSrv.Close()

	call := func(method string, params ...any) map[string]any {
		t.Helper()
		body, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": "1", "method": method, "params": params})
		resp, err := http.Post(rpcSrv.URL+"/jsonrpc", "application/json", bytes.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var out map[string]any
		if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
			t.Fatal(err)
		}
		if out["error"] != nil {
			t.Fatalf("%s error: %v", method, out["error"])
		}
		return out
	}

	// Add 4 paused tasks and 4 completed tasks.
	for i := 0; i < 4; i++ {
		call("aria2.addUri", []string{fileSrv.URL + "/p.bin"}, map[string]any{"out": "p" + string(rune('0'+i)) + ".bin", "pause": "true"})
		call("aria2.addUri", []string{fileSrv.URL + "/c.bin"}, map[string]any{"out": "c" + string(rune('0'+i)) + ".bin"})
	}
	mgr.WaitAll()

	allWaiting := call("aria2.tellWaiting", 0, 10)["result"].([]any)
	allStopped := call("aria2.tellStopped", 0, 10)["result"].([]any)
	if len(allWaiting) != 4 || len(allStopped) != 4 {
		t.Fatalf("expected 4 waiting and 4 stopped, got waiting=%d stopped=%d", len(allWaiting), len(allStopped))
	}

	gidsOf := func(items []any) []string {
		out := make([]string, len(items))
		for i, raw := range items {
			out[i] = raw.(map[string]any)["gid"].(string)
		}
		return out
	}
	wantWait := gidsOf(allWaiting)
	wantStop := gidsOf(allStopped)

	checkSlice := func(method string, want []string, offset, num int, expected []string) {
		t.Helper()
		got := gidsOf(call(method, offset, num)["result"].([]any))
		if len(got) != len(expected) {
			t.Fatalf("%s(%d,%d) len=%d (%v), want %d (%v) [full=%v]", method, offset, num, len(got), got, len(expected), expected, want)
		}
		for i := range got {
			if got[i] != expected[i] {
				t.Fatalf("%s(%d,%d)[%d]=%s, want %s", method, offset, num, i, got[i], expected[i])
			}
		}
	}

	checkSlice("aria2.tellWaiting", wantWait, 0, 2, wantWait[0:2])
	checkSlice("aria2.tellWaiting", wantWait, 1, 2, wantWait[1:3])
	checkSlice("aria2.tellWaiting", wantWait, -2, 2, wantWait[2:4])
	checkSlice("aria2.tellWaiting", wantWait, 10, 5, nil)
	checkSlice("aria2.tellWaiting", wantWait, 0, 0, nil)

	checkSlice("aria2.tellStopped", wantStop, 0, 2, wantStop[0:2])
	checkSlice("aria2.tellStopped", wantStop, 1, 2, wantStop[1:3])
	checkSlice("aria2.tellStopped", wantStop, -2, 2, wantStop[2:4])
	checkSlice("aria2.tellStopped", wantStop, 10, 5, nil)
	checkSlice("aria2.tellStopped", wantStop, 0, 0, nil)

	gs := call("aria2.getGlobalStat")["result"].(map[string]any)
	if gs["numStopped"] != "4" || gs["numStoppedTotal"] != "4" || gs["numWaiting"] != "4" {
		t.Fatalf("unexpected getGlobalStat: %+v", gs)
	}
}

func dialTestWS(t *testing.T, serverURL string) (net.Conn, *bufio.Reader) {
	t.Helper()
	u, err := url.Parse(serverURL)
	if err != nil {
		t.Fatal(err)
	}
	conn, err := net.DialTimeout("tcp", u.Host, 3*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	req := "GET /jsonrpc HTTP/1.1\r\n" +
		"Host: " + u.Host + "\r\n" +
		"Upgrade: websocket\r\n" +
		"Connection: Upgrade\r\n" +
		"Sec-WebSocket-Key: dGhlIHNhbXBsZSBub25jZQ==\r\n" +
		"Sec-WebSocket-Version: 13\r\n\r\n"
	if _, err := conn.Write([]byte(req)); err != nil {
		_ = conn.Close()
		t.Fatal(err)
	}
	br := bufio.NewReader(conn)
	resp, err := http.ReadResponse(br, nil)
	if err != nil {
		_ = conn.Close()
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusSwitchingProtocols {
		_ = conn.Close()
		t.Fatalf("expected 101 Switching Protocols, got %d", resp.StatusCode)
	}
	return conn, br
}

func readTestWSFrame(br *bufio.Reader) ([]byte, error) {
	var hdr [2]byte
	if _, err := io.ReadFull(br, hdr[:]); err != nil {
		return nil, err
	}
	length := uint64(hdr[1] & 0x7F)
	switch length {
	case 126:
		var ext uint16
		if err := binary.Read(br, binary.BigEndian, &ext); err != nil {
			return nil, err
		}
		length = uint64(ext)
	case 127:
		if err := binary.Read(br, binary.BigEndian, &length); err != nil {
			return nil, err
		}
	}
	buf := make([]byte, length)
	if _, err := io.ReadFull(br, buf); err != nil {
		return nil, err
	}
	return buf, nil
}

func TestWebSocketNotificationsAndOversizedFrame(t *testing.T) {
	payload := bytes.Repeat([]byte("ws-notify-"), 128)
	fileSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.ServeContent(w, r, "ws.bin", time.Now(), bytes.NewReader(payload))
	}))
	defer fileSrv.Close()

	cfg := gdl.DefaultConfig()
	cfg.Dir = t.TempDir()
	client, err := gdl.NewClient(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	mgr := gdl.NewManager(client)
	defer mgr.Shutdown()

	rpcSrv := httptest.NewServer(rpc.NewServer(mgr, rpc.Options{AllowOriginAll: true}))
	defer rpcSrv.Close()

	// 1. Live WebSocket notifications for start & complete.
	wsConn, wsReader := dialTestWS(t, rpcSrv.URL)
	defer wsConn.Close()
	_ = wsConn.SetReadDeadline(time.Now().Add(5 * time.Second))

	body, _ := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"id":      "1",
		"method":  "aria2.addUri",
		"params":  []any{[]string{fileSrv.URL + "/ws.bin"}, map[string]any{"out": "ws.bin"}},
	})
	resp, err := http.Post(rpcSrv.URL+"/jsonrpc", "application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	var addOut struct {
		Result string `json:"result"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&addOut); err != nil {
		resp.Body.Close()
		t.Fatal(err)
	}
	resp.Body.Close()
	gid := addOut.Result

	var sawStart, sawComplete bool
	for !(sawStart && sawComplete) {
		frame, rerr := readTestWSFrame(wsReader)
		if rerr != nil {
			t.Fatalf("read ws notification failed (start=%v complete=%v): %v", sawStart, sawComplete, rerr)
		}
		var notif struct {
			Method string              `json:"method"`
			Params []map[string]string `json:"params"`
		}
		if err := json.Unmarshal(frame, &notif); err != nil {
			t.Fatalf("decode ws frame %q: %v", string(frame), err)
		}
		if len(notif.Params) == 1 && notif.Params[0]["gid"] == gid {
			if notif.Method == "aria2.onDownloadStart" {
				sawStart = true
			}
			if notif.Method == "aria2.onDownloadComplete" {
				sawComplete = true
			}
		}
	}

	// 2. Oversized WebSocket frame header (> maxReqSize) must be rejected cleanly without OOM/panic.
	badConn, badReader := dialTestWS(t, rpcSrv.URL)
	defer badConn.Close()
	_ = badConn.SetReadDeadline(time.Now().Add(3 * time.Second))
	var hugeHdr [10]byte
	hugeHdr[0] = 0x81 // FIN + text opcode
	hugeHdr[1] = 0xFF // masked + 64-bit length
	binary.BigEndian.PutUint64(hugeHdr[2:], uint64(1)<<40)
	if _, err := badConn.Write(hugeHdr[:]); err != nil {
		t.Fatal(err)
	}
	var one [1]byte
	if _, err := badReader.Read(one[:]); err == nil {
		t.Fatal("expected server to close connection on oversized WebSocket frame header")
	}

	// Server must stay healthy for subsequent HTTP RPC calls.
	statBody, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": "2", "method": "aria2.getGlobalStat"})
	statResp, err := http.Post(rpcSrv.URL+"/jsonrpc", "application/json", bytes.NewReader(statBody))
	if err != nil {
		t.Fatalf("RPC unhealthy after oversized WS frame: %v", err)
	}
	statResp.Body.Close()
	if statResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK after oversized WS frame, got %d", statResp.StatusCode)
	}
}

func TestGlobalOptionsRoundTripAndLiveMaxConcurrent(t *testing.T) {
	firstStarted := make(chan struct{}, 1)
	secondStarted := make(chan struct{}, 1)
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/first.bin":
			select {
			case firstStarted <- struct{}{}:
			default:
			}
			w.Header().Set("Content-Length", "1024")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(bytes.Repeat([]byte("1"), 512))
			if fl, ok := w.(http.Flusher); ok {
				fl.Flush()
			}
			<-release
			_, _ = w.Write(bytes.Repeat([]byte("1"), 512))
		case "/second.bin":
			select {
			case secondStarted <- struct{}{}:
			default:
			}
			w.Header().Set("Content-Length", "1024")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(bytes.Repeat([]byte("2"), 512))
			if fl, ok := w.(http.Flusher); ok {
				fl.Flush()
			}
			<-release
			_, _ = w.Write(bytes.Repeat([]byte("2"), 512))
		}
	}))
	defer srv.Close()

	cfg := gdl.DefaultConfig()
	cfg.Dir = t.TempDir()
	cfg.MaxConcurrent = 1
	cfg.Split = 1
	cfg.MaxConnPerServer = 1
	client, err := gdl.NewClient(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	mgr := gdl.NewManager(client)
	defer mgr.Shutdown()

	rpcSrv := httptest.NewServer(rpc.NewServer(mgr, rpc.Options{AllowOriginAll: true}))
	defer rpcSrv.Close()

	call := func(method string, params ...any) map[string]any {
		t.Helper()
		body, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": "1", "method": method, "params": params})
		resp, err := http.Post(rpcSrv.URL+"/jsonrpc", "application/json", bytes.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var out map[string]any
		if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
			t.Fatal(err)
		}
		if out["error"] != nil {
			t.Fatalf("%s error: %v", method, out["error"])
		}
		return out
	}

	// 1. Round-trip newly wired global options.
	wantOpts := map[string]string{
		"uri-selector":            "adaptive",
		"max-download-limit":      "2M",
		"lowest-speed-limit":      "10K",
		"all-proxy":               "http://127.0.0.1:9090",
		"connect-timeout":         "17",
		"max-tries":               "9",
		"on-download-start":       "/bin/start.sh",
		"on-download-complete":    "/bin/complete.sh",
		"on-download-error":       "/bin/error.sh",
		"on-download-pause":       "/bin/pause.sh",
		"on-download-stop":        "/bin/stop.sh",
		"on-bt-download-complete": "/bin/bt.sh",
	}
	call("aria2.changeGlobalOption", wantOpts)
	gotOpts := call("aria2.getGlobalOption")["result"].(map[string]any)
	expect := map[string]string{
		"uri-selector":            "adaptive",
		"max-download-limit":      "2097152",
		"lowest-speed-limit":      "10240",
		"all-proxy":               "http://127.0.0.1:9090",
		"connect-timeout":         "17",
		"max-tries":               "9",
		"on-download-start":       "/bin/start.sh",
		"on-download-complete":    "/bin/complete.sh",
		"on-download-error":       "/bin/error.sh",
		"on-download-pause":       "/bin/pause.sh",
		"on-download-stop":        "/bin/stop.sh",
		"on-bt-download-complete": "/bin/bt.sh",
	}
	for k, want := range expect {
		if got, _ := gotOpts[k].(string); got != want {
			t.Fatalf("getGlobalOption[%q] = %q, want %q", k, got, want)
		}
	}

	// Clear proxy so local httptest downloads connect directly.
	call("aria2.changeGlobalOption", map[string]string{"all-proxy": ""})

	// 2. Live max-concurrent-downloads increase wakes waiting task immediately.
	call("aria2.addUri", []string{srv.URL + "/first.bin"}, map[string]any{"out": "first.bin", "split": "1"})
	select {
	case <-firstStarted:
	case <-time.After(5 * time.Second):
		close(release)
		t.Fatal("first download never started")
	}

	call("aria2.addUri", []string{srv.URL + "/second.bin"}, map[string]any{"out": "second.bin", "split": "1"})
	select {
	case <-secondStarted:
		close(release)
		t.Fatal("second download should be waiting while max-concurrent-downloads=1")
	case <-time.After(200 * time.Millisecond):
	}

	call("aria2.changeGlobalOption", map[string]string{"max-concurrent-downloads": "2"})
	select {
	case <-secondStarted:
	case <-time.After(5 * time.Second):
		close(release)
		t.Fatal("second download did not wake after increasing max-concurrent-downloads to 2")
	}
	close(release)
	mgr.WaitAll()
}
