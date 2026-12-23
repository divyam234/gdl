package rpc

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/divyam234/gdl"
)

func postRPC(t *testing.T, urlStr string, body string, user, pass string) (*http.Response, []byte) {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, urlStr, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	if user != "" {
		req.SetBasicAuth(user, pass)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp, b
}

func TestRPCAllMethodsAndTransports(t *testing.T) {
	dir := t.TempDir()
	sessionFile := filepath.Join(dir, "session.txt")

	fileSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/ok":
			_, _ = w.Write([]byte("rpc-payload-ok"))
		case "/slow":
			time.Sleep(300 * time.Millisecond)
			_, _ = w.Write([]byte("slow-payload"))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer fileSrv.Close()

	cfg := gdl.DefaultConfig()
	cfg.Dir = dir
	cfg.MaxTries = 1
	client, err := gdl.NewClient(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	mgr := gdl.NewManager(client)
	defer mgr.Shutdown()

	var shutdownCalled atomic.Bool
	srv := NewServer(mgr, Options{
		Secret:          "topsecret",
		AllowOriginAll:  true,
		SaveSessionPath: sessionFile,
		OnShutdown:      func() { shutdownCalled.Store(true) },
	})
	ts := httptest.NewServer(srv)
	defer ts.Close()

	call := func(method string, params ...any) rpcResponse {
		t.Helper()
		payload := map[string]any{"jsonrpc": "2.0", "id": "1", "method": method, "params": params}
		raw, _ := json.Marshal(payload)
		_, b := postRPC(t, ts.URL+"/jsonrpc", string(raw), "", "")
		var out rpcResponse
		if err := json.Unmarshal(b, &out); err != nil {
			t.Fatalf("unmarshal %s response %q: %v", method, string(b), err)
		}
		return out
	}

	// CORS OPTIONS preflight
	optReq, _ := http.NewRequest(http.MethodOptions, ts.URL+"/jsonrpc", nil)
	optResp, err := http.DefaultClient.Do(optReq)
	if err != nil || optResp.StatusCode != http.StatusOK || optResp.Header.Get("Access-Control-Allow-Origin") != "*" {
		t.Fatalf("OPTIONS preflight failed: %v %+v", err, optResp)
	}
	optResp.Body.Close()

	// Auth failure (missing & wrong token)
	if r := call("aria2.getVersion"); r.Error == nil {
		t.Fatal("expected Unauthorized without secret token")
	}
	if r := call("aria2.getVersion", "token:wrong"); r.Error == nil {
		t.Fatal("expected Unauthorized with wrong token")
	}
	// system.* exempt from secret token
	if r := call("system.listMethods"); r.Error != nil || r.Result == nil {
		t.Fatalf("system.listMethods = %+v", r)
	}
	if r := call("system.listNotifications"); r.Error != nil {
		t.Fatalf("system.listNotifications = %+v", r)
	}

	// Malformed JSON -> -32700
	_, badBody := postRPC(t, ts.URL+"/jsonrpc", "{not-json", "", "")
	if !strings.Contains(string(badBody), "-32700") {
		t.Fatalf("expected parse error -32700, got %s", string(badBody))
	}

	// Unknown method -> -32601
	if r := call("aria2.nonExistentMethod", "token:topsecret"); r.Error == nil || r.Error.Code != -32601 {
		t.Fatalf("expected -32601, got %+v", r)
	}

	// GET /jsonrpc?method=...&params=<base64>&id=...
	paramsJSON, _ := json.Marshal([]string{"token:topsecret"})
	getURL := fmt.Sprintf("%s/jsonrpc?method=aria2.getVersion&params=%s&id=get1", ts.URL, url.QueryEscape(base64.StdEncoding.EncodeToString(paramsJSON)))
	getResp, err := http.Get(getURL)
	if err != nil {
		t.Fatal(err)
	}
	getBytes, _ := io.ReadAll(getResp.Body)
	getResp.Body.Close()
	if !strings.Contains(string(getBytes), `"version"`) {
		t.Fatalf("GET /jsonrpc failed: %s", string(getBytes))
	}

	// JSON-RPC batch array
	batchBody := `[{"jsonrpc":"2.0","id":1,"method":"aria2.getSessionInfo","params":["token:topsecret"]},{"jsonrpc":"2.0","id":2,"method":"aria2.getGlobalStat","params":["token:topsecret"]}]`
	_, batchOut := postRPC(t, ts.URL+"/jsonrpc", batchBody, "", "")
	var batchRes []rpcResponse
	if err := json.Unmarshal(batchOut, &batchRes); err != nil || len(batchRes) != 2 {
		t.Fatalf("batch response = %s, err = %v", string(batchOut), err)
	}

	// addUri paused -> getOption -> changeOption -> unpause -> tellStatus -> getUris -> getFiles
	rAdd := call("aria2.addUri", "token:topsecret", []string{fileSrv.URL + "/ok"}, map[string]string{
		"out":   "rpc-ok.bin",
		"pause": "true",
		"split": "2",
	})
	if rAdd.Error != nil {
		t.Fatalf("addUri paused error: %+v", rAdd.Error)
	}
	gid := rAdd.Result.(string)

	if r := call("aria2.getOption", "token:topsecret", gid); r.Error != nil {
		t.Fatalf("getOption error: %+v", r.Error)
	}
	if r := call("aria2.changeOption", "token:topsecret", gid, map[string]string{"max-download-limit": "10M", "lowest-speed-limit": "1K"}); r.Error != nil {
		t.Fatalf("changeOption error: %+v", r.Error)
	}
	if r := call("aria2.unpause", "token:topsecret", gid); r.Error != nil {
		t.Fatalf("unpause error: %+v", r.Error)
	}
	// Wait for completion
	mgr.WaitAll()

	if r := call("aria2.tellStatus", "token:topsecret", gid); r.Error != nil {
		t.Fatalf("tellStatus error: %+v", r.Error)
	}
	if r := call("aria2.getUris", "token:topsecret", gid); r.Error != nil {
		t.Fatalf("getUris error: %+v", r.Error)
	}
	if r := call("aria2.getFiles", "token:topsecret", gid); r.Error != nil {
		t.Fatalf("getFiles error: %+v", r.Error)
	}

	// addMetalink (valid + invalid base64 + invalid XML)
	ml := fmt.Sprintf(`<?xml version="1.0"?><metalink xmlns="urn:ietf:params:xml:ns:metalink"><file name="ml.bin"><url priority="1">%s/ok</url></file></metalink>`, fileSrv.URL)
	rML := call("aria2.addMetalink", "token:topsecret", base64.StdEncoding.EncodeToString([]byte(ml)))
	if rML.Error != nil {
		t.Fatalf("addMetalink error: %+v", rML.Error)
	}
	if r := call("aria2.addMetalink", "token:topsecret", "!!!not-base64!!!"); r.Error == nil {
		t.Fatal("expected error for invalid base64 metalink")
	}
	if r := call("aria2.addMetalink", "token:topsecret", base64.StdEncoding.EncodeToString([]byte("<broken"))); r.Error == nil {
		t.Fatal("expected error for invalid XML metalink")
	}
	mgr.WaitAll()

	// PauseAll / UnpauseAll / Remove / TellActive / TellWaiting / TellStopped / GlobalOption / SaveSession
	rSlow := call("aria2.addUri", "token:topsecret", []string{fileSrv.URL + "/slow"}, map[string]string{"out": "slow.bin"})
	slowGID := rSlow.Result.(string)
	_ = call("aria2.pauseAll", "token:topsecret")
	_ = call("aria2.tellActive", "token:topsecret")
	_ = call("aria2.tellWaiting", "token:topsecret", 0, 10)
	_ = call("aria2.unpauseAll", "token:topsecret")
	_ = call("aria2.forceRemove", "token:topsecret", slowGID)
	mgr.WaitAll()

	if r := call("aria2.tellStopped", "token:topsecret", 0, 10); r.Error != nil {
		t.Fatalf("tellStopped error: %+v", r.Error)
	}
	if r := call("aria2.getGlobalOption", "token:topsecret"); r.Error != nil {
		t.Fatalf("getGlobalOption error: %+v", r.Error)
	}
	if r := call("aria2.changeGlobalOption", "token:topsecret", map[string]string{"max-overall-download-limit": "5M"}); r.Error != nil {
		t.Fatalf("changeGlobalOption error: %+v", r.Error)
	}
	if r := call("aria2.saveSession", "token:topsecret"); r.Error != nil {
		t.Fatalf("saveSession error: %+v", r.Error)
	}
	if r := call("aria2.removeDownloadResult", "token:topsecret", gid); r.Error != nil {
		t.Fatalf("removeDownloadResult error: %+v", r.Error)
	}
	if r := call("aria2.purgeDownloadResult", "token:topsecret"); r.Error != nil {
		t.Fatalf("purgeDownloadResult error: %+v", r.Error)
	}

	// system.multicall (1 ok + 1 error)
	mc := call("system.multicall", []map[string]any{
		{"methodName": "aria2.getVersion", "params": []any{"token:topsecret"}},
		{"methodName": "aria2.unknownOp", "params": []any{"token:topsecret"}},
	})
	if mc.Error != nil {
		t.Fatalf("multicall error: %+v", mc.Error)
	}

	// shutdown
	if r := call("aria2.shutdown", "token:topsecret"); r.Error != nil {
		t.Fatalf("shutdown error: %+v", r.Error)
	}
	time.Sleep(150 * time.Millisecond)
	if !shutdownCalled.Load() {
		t.Fatal("OnShutdown callback not invoked")
	}
}

func TestRPCBasicAuthAndWebSocketAndListenAndServe(t *testing.T) {
	client, _ := gdl.NewClient(gdl.DefaultConfig())
	defer client.Close()
	mgr := gdl.NewManager(client)
	defer mgr.Shutdown()

	// Basic auth server
	srvAuth := NewServer(mgr, Options{User: "admin", Password: "pw"})
	tsAuth := httptest.NewServer(srvAuth)
	defer tsAuth.Close()

	resp, _ := postRPC(t, tsAuth.URL+"/jsonrpc", `{"jsonrpc":"2.0","id":1,"method":"aria2.getVersion"}`, "", "")
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 without basic auth, got %d", resp.StatusCode)
	}
	respOK, bodyOK := postRPC(t, tsAuth.URL+"/jsonrpc", `{"jsonrpc":"2.0","id":1,"method":"aria2.getVersion"}`, "admin", "pw")
	if respOK.StatusCode != http.StatusOK || !strings.Contains(string(bodyOK), `"version"`) {
		t.Fatalf("basic auth failed: %d %s", respOK.StatusCode, string(bodyOK))
	}

	// WebSocket RFC 6455 test via ListenAndServe on ephemeral port
	srvWS := NewServer(mgr, Options{})
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()

	ctx, cancel := context.WithCancel(context.Background())
	errCh := make(chan error, 1)
	go func() {
		errCh <- srvWS.ListenAndServe(ctx, addr, "", "")
	}()

	// Wait until server accepts connections
	var conn net.Conn
	for i := 0; i < 30; i++ {
		conn, err = net.DialTimeout("tcp", addr, 200*time.Millisecond)
		if err == nil {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if err != nil {
		t.Fatalf("could not dial ListenAndServe: %v", err)
	}
	defer conn.Close()

	// Perform RFC 6455 Upgrade handshake
	wsKey := base64.StdEncoding.EncodeToString([]byte("0123456789abcdef"))
	req := fmt.Sprintf("GET /jsonrpc HTTP/1.1\r\nHost: %s\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Key: %s\r\nSec-WebSocket-Version: 13\r\n\r\n", addr, wsKey)
	_, _ = conn.Write([]byte(req))
	br := bufio.NewReader(conn)
	statusLine, err := br.ReadString('\n')
	if err != nil || !strings.Contains(statusLine, "101") {
		t.Fatalf("expected 101 Switching Protocols, got %q (%v)", statusLine, err)
	}
	for {
		line, _ := br.ReadString('\n')
		if line == "\r\n" || line == "" {
			break
		}
	}

	writeMaskedFrame := func(opcode byte, payload []byte) {
		var mask [4]byte
		_, _ = rand.Read(mask[:])
		var hdr bytes.Buffer
		hdr.WriteByte(0x80 | opcode)
		if len(payload) < 126 {
			hdr.WriteByte(0x80 | byte(len(payload)))
		} else {
			hdr.WriteByte(0x80 | 126)
			_ = binary.Write(&hdr, binary.BigEndian, uint16(len(payload)))
		}
		hdr.Write(mask[:])
		masked := make([]byte, len(payload))
		for i := range payload {
			masked[i] = payload[i] ^ mask[i%4]
		}
		hdr.Write(masked)
		_, _ = conn.Write(hdr.Bytes())
	}

	// Send JSON-RPC text frame
	writeMaskedFrame(0x1, []byte(`{"jsonrpc":"2.0","id":"ws1","method":"aria2.getVersion"}`))
	op, respFrame, err := readWSFrame(br, 64<<20)
	if err != nil || op != 0x1 || !strings.Contains(string(respFrame), `"ws1"`) {
		t.Fatalf("WS text response = (op=%d, %q, err=%v)", op, string(respFrame), err)
	}

	// Send Ping frame -> expect Pong (0xA)
	writeMaskedFrame(0x9, []byte("hi"))
	op, pong, err := readWSFrame(br, 64<<20)
	if err != nil || op != 0xA || string(pong) != "hi" {
		t.Fatalf("WS pong = (op=%d, %q, err=%v)", op, string(pong), err)
	}

	// Send Close frame (0x8)
	writeMaskedFrame(0x8, nil)

	cancel()
	if err := <-errCh; err != nil {
		t.Fatalf("ListenAndServe shutdown error: %v", err)
	}
}
