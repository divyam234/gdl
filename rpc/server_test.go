package rpc_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/divyam234/gdl"
	"github.com/divyam234/gdl/rpc"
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
