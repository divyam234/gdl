package gdl_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/divyam234/gdl"
	"github.com/divyam234/gdl/bt"
	"github.com/divyam234/gdl/rpc"
)

func TestFollowTorrentFalseDownloadsRawFile(t *testing.T) {
	rawTorrent := []byte("d8:announce15:http://a.test/ae")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/x-bittorrent")
		_, _ = w.Write(rawTorrent)
	}))
	defer srv.Close()

	dir := t.TempDir()
	cfg := gdl.DefaultConfig()
	cfg.Dir = dir
	cfg.FollowTorrent = false
	client, err := gdl.NewClient(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()

	res, err := client.Do(context.Background(), gdl.Request{
		URIs: []string{srv.URL + "/sample.torrent"},
	})
	if err != nil {
		t.Fatalf("Do(.torrent with FollowTorrent=false): %v", err)
	}
	got, err := os.ReadFile(res.OutPath)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, rawTorrent) {
		t.Fatalf("got %q, want %q", got, rawTorrent)
	}
}

func TestFollowMetalinkRemote(t *testing.T) {
	payload := []byte("hello-from-metalink-mirror")
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/app.meta4":
			fmt.Fprintf(w, `<?xml version="1.0" encoding="UTF-8"?>
<metalink xmlns="urn:ietf:params:xml:ns:metalink">
  <file name="payload.bin">
    <url location="de" priority="1">%s/de.bin</url>
    <url location="us" priority="2">%s/us.bin</url>
  </file>
</metalink>`, srv.URL, srv.URL)
		case "/us.bin":
			_, _ = w.Write(payload)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	dir := t.TempDir()
	cfg := gdl.DefaultConfig()
	cfg.Dir = dir
	cfg.FollowMetalink = "mem"
	cfg.MetalinkLocation = "us"
	client, err := gdl.NewClient(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()

	res, err := client.Do(context.Background(), gdl.Request{
		URIs: []string{srv.URL + "/app.meta4"},
	})
	if err != nil {
		t.Fatalf("Do(.meta4): %v", err)
	}
	got, err := os.ReadFile(res.OutPath)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, payload) {
		t.Fatalf("got %q, want %q", got, payload)
	}
	if _, err := os.Stat(filepath.Join(dir, "app.meta4")); !os.IsNotExist(err) {
		t.Fatalf("FollowMetalink=mem should not save app.meta4 to disk")
	}
}

func TestManagerDownloadResultRetentionAndSaveSessionFlags(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/404" {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte("ok-data"))
	}))
	defer srv.Close()

	dir := t.TempDir()
	cfg := gdl.DefaultConfig()
	cfg.Dir = dir
	cfg.MaxDownloadResult = 1
	cfg.KeepUnfinishedDownloadResult = false
	cfg.ForceSave = true
	cfg.SaveNotFound = false
	cfg.MaxTries = 1
	client, err := gdl.NewClient(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()

	mgr := gdl.NewManager(client)
	defer mgr.Shutdown()

	t1, _ := mgr.Add(gdl.Request{URIs: []string{srv.URL + "/a.txt"}, Out: "a.txt"})
	_, _ = t1.Wait(context.Background())
	t2, _ := mgr.Add(gdl.Request{URIs: []string{srv.URL + "/b.txt"}, Out: "b.txt"})
	_, _ = t2.Wait(context.Background())
	tErr, _ := mgr.Add(gdl.Request{URIs: []string{srv.URL + "/404"}, Out: "missing.txt"})
	_, _ = tErr.Wait(context.Background())

	stopped := mgr.ListByStatus(gdl.StatusComplete, gdl.StatusError, gdl.StatusRemoved)
	if len(stopped) != 1 || stopped[0].Out != "b.txt" {
		t.Fatalf("stopped = %+v, want only b.txt", stopped)
	}

	sessFile := filepath.Join(dir, "session.txt")
	if err := mgr.SaveSession(sessFile); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(sessFile)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), "/b.txt") {
		t.Fatalf("ForceSave=true should include completed task in session file, got: %s", string(raw))
	}
}

func TestRPCSaveUploadMetadataAndGlobalOptions(t *testing.T) {
	dir := t.TempDir()
	cfg := gdl.DefaultConfig()
	cfg.Dir = dir
	cfg.RPCSaveUploadMetadata = true
	client, err := gdl.NewClient(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	mgr := gdl.NewManager(client)
	defer mgr.Shutdown()

	srv := rpc.NewServer(mgr, rpc.Options{})
	ts := httptest.NewServer(srv)
	defer ts.Close()

	callRPC := func(method string, params any) map[string]any {
		body, _ := json.Marshal(map[string]any{
			"jsonrpc": "2.0",
			"id":      "1",
			"method":  method,
			"params":  params,
		})
		resp, err := http.Post(ts.URL+"/jsonrpc", "application/json", bytes.NewReader(body))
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

	res := callRPC("aria2.changeGlobalOption", []any{map[string]string{
		"bt-prioritize-piece": "head=1M",
		"dscp":                "46",
		"follow-torrent":      "false",
		"max-download-result": "77",
	}})
	if res["result"] != "OK" {
		t.Fatalf("changeGlobalOption = %v", res)
	}
	got := callRPC("aria2.getGlobalOption", []any{})
	opts, _ := got["result"].(map[string]any)
	if opts["bt-prioritize-piece"] != "head=1M" || opts["dscp"] != "46" || opts["follow-torrent"] != "false" || opts["max-download-result"] != "77" {
		t.Fatalf("getGlobalOption mismatch: %v", opts)
	}

	info := map[string]any{
		"name":         "tiny.txt",
		"piece length": int64(16384),
		"pieces":       strings.Repeat("0", 20),
		"length":       int64(4),
	}
	torrentBytes, err := bt.Encode(map[string]any{"info": info})
	if err != nil {
		t.Fatal(err)
	}
	meta, err := bt.ParseMetainfo(torrentBytes)
	if err != nil {
		t.Fatal(err)
	}
	b64 := base64.StdEncoding.EncodeToString(torrentBytes)
	addRes := callRPC("aria2.addTorrent", []any{b64, []string{}, map[string]any{"pause": "true"}})
	if addRes["error"] != nil {
		t.Fatalf("addTorrent error: %v", addRes["error"])
	}
	savedPath := filepath.Join(dir, meta.InfoHash.Hex()+".torrent")
	if _, err := os.Stat(savedPath); err != nil {
		t.Fatalf("expected RPCSaveUploadMetadata to save %s: %v", savedPath, err)
	}
}
