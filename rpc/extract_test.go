package rpc

import (
	"archive/zip"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/divyam234/gdl"
	"github.com/divyam234/gdl/extract"
)

func makeTestZip(t *testing.T, path string, files map[string]string) {
	t.Helper()
	f, err := os.Create(path)
	if err != nil {
		t.Fatalf("create zip: %v", err)
	}
	defer f.Close()
	zw := zip.NewWriter(f)
	for name, body := range files {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatalf("zip create %s: %v", name, err)
		}
		if _, err := w.Write([]byte(body)); err != nil {
			t.Fatalf("zip write %s: %v", name, err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("zip close: %v", err)
	}
}

func TestExtractRPC_ConfigRoundTrip(t *testing.T) {
	dir := t.TempDir()
	client, err := gdl.NewClient(gdl.Config{Dir: dir})
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	mgr := gdl.NewManager(client)
	defer mgr.Shutdown()

	srv := NewServer(mgr, Options{})

	resp := callRPC(t, srv, "gdl.getExtractConfig")
	if resp.Error != nil {
		t.Fatalf("getExtractConfig error: %+v", resp.Error)
	}
	b, _ := json.Marshal(resp.Result)
	var cfg extract.Config
	_ = json.Unmarshal(b, &cfg)
	if cfg.Enabled || !cfg.CreateSubdir || cfg.DeleteArchive {
		t.Fatalf("unexpected default extract config: %+v", cfg)
	}

	resp = callRPC(t, srv, "gdl.setExtractConfig", map[string]any{
		"enabled":       true,
		"createSubdir":  false,
		"deleteArchive": true,
		"overwrite":     true,
		"passwords":     []string{"pw1", "pw2", "pw1"},
	})
	if resp.Error != nil {
		t.Fatalf("setExtractConfig error: %+v", resp.Error)
	}
	b, _ = json.Marshal(resp.Result)
	_ = json.Unmarshal(b, &cfg)
	if !cfg.Enabled || cfg.CreateSubdir || !cfg.DeleteArchive || !cfg.Overwrite {
		t.Fatalf("updated config mismatch: %+v", cfg)
	}
	if len(cfg.Passwords) != 2 || cfg.Passwords[0] != "pw1" || cfg.Passwords[1] != "pw2" {
		t.Fatalf("passwords not deduplicated: %+v", cfg.Passwords)
	}
}

func TestExtractRPC_AutoAndManualExtract(t *testing.T) {
	fixtureDir := t.TempDir()
	zipPath := filepath.Join(fixtureDir, "bundle.zip")
	makeTestZip(t, zipPath, map[string]string{
		"hello.txt": "extracted via rpc!",
	})

	fs := httptest.NewServer(http.FileServer(http.Dir(fixtureDir)))
	defer fs.Close()

	// 1) Auto-extract on download completion.
	outDir := t.TempDir()
	cfg := gdl.DefaultConfig()
	cfg.Dir = outDir
	client, err := gdl.NewClient(cfg)
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	mgr := gdl.NewManager(client)
	defer mgr.Shutdown()

	srv := NewServer(mgr, Options{})
	resp := callRPC(t, srv, "gdl.setExtractConfig", map[string]any{
		"enabled":      true,
		"createSubdir": true,
	})
	if resp.Error != nil {
		t.Fatalf("setExtractConfig: %+v", resp.Error)
	}

	addResp := callRPC(t, srv, "aria2.addUri", []string{fs.URL + "/bundle.zip"}, map[string]string{
		"dir": outDir,
		"out": "bundle.zip",
	})
	if addResp.Error != nil {
		t.Fatalf("addUri: %+v", addResp.Error)
	}
	gid, _ := addResp.Result.(string)
	if gid == "" {
		t.Fatalf("expected non-empty gid")
	}

	extractedFile := filepath.Join(outDir, "bundle", "hello.txt")
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if data, err := os.ReadFile(extractedFile); err == nil && string(data) == "extracted via rpc!" {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	got, err := os.ReadFile(extractedFile)
	if err != nil {
		t.Fatalf("auto-extracted file not found: %v", err)
	}
	if string(got) != "extracted via rpc!" {
		t.Fatalf("content = %q", string(got))
	}

	// 2) Manual gdl.extractTask into a custom destination directory.
	customDest := filepath.Join(outDir, "manual-out")
	manResp := callRPC(t, srv, "gdl.extractTask", map[string]any{
		"gid":          gid,
		"destDir":      customDest,
		"createSubdir": false,
		"overwrite":    true,
	})
	if manResp.Error != nil {
		t.Fatalf("gdl.extractTask error: %+v", manResp.Error)
	}
	b, _ := json.Marshal(manResp.Result)
	var res extract.Result
	_ = json.Unmarshal(b, &res)
	if res.FilesExtracted != 1 || res.Format != "zip" {
		t.Fatalf("unexpected manual extract result: %+v", res)
	}
	got2, err := os.ReadFile(filepath.Join(customDest, "hello.txt"))
	if err != nil || string(got2) != "extracted via rpc!" {
		t.Fatalf("manual extracted content = %q, err=%v", string(got2), err)
	}
}
