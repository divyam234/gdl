package rpc_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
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
