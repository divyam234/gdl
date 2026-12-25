package rpc

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/divyam234/gdl"
	"github.com/divyam234/gdl/extract"
	"github.com/divyam234/gdl/hoster"
	"github.com/divyam234/gdl/packagizer"
	"github.com/divyam234/gdl/proxy"
)

func newPipelineTestServer(t *testing.T, dir string) (*gdl.Manager, *Server) {
	t.Helper()
	cfg := gdl.DefaultConfig()
	cfg.Dir = dir
	cfg.MaxConcurrent = 2
	client, err := gdl.NewClient(cfg)
	if err != nil {
		t.Fatal(err)
	}
	mgr := gdl.NewManager(client)
	t.Cleanup(func() { mgr.Shutdown() })
	return mgr, NewServer(mgr, Options{})
}

func callPipelineRPC(t *testing.T, srv *Server, method string, params []any) rpcResponse {
	t.Helper()
	rawParams := make([]json.RawMessage, len(params))
	for i, p := range params {
		b, err := json.Marshal(p)
		if err != nil {
			t.Fatal(err)
		}
		rawParams[i] = b
	}
	return srv.dispatch(rpcRequest{
		JSONRPC: "2.0",
		ID:      "1",
		Method:  method,
		Params:  rawParams,
	})
}

type mockMegaPipelineResolver struct {
	downloadURL string
	filename    string
	keyHex      string
	nonceHex    string
}

func (m *mockMegaPipelineResolver) Name() string      { return "mock-mega" }
func (m *mockMegaPipelineResolver) Domains() []string { return []string{"mega.test"} }
func (m *mockMegaPipelineResolver) Match(u *url.URL) bool {
	return strings.EqualFold(u.Hostname(), "mega.test")
}
func (m *mockMegaPipelineResolver) Resolve(_ context.Context, _ *http.Client, _ string, _ *hoster.Account) (*hoster.ResolvedResult, error) {
	return &hoster.ResolvedResult{
		Provider:    "mega",
		PackageName: m.filename,
		Files: []hoster.ResolvedFile{
			{
				URL:          m.downloadURL,
				Filename:     m.filename,
				MegaKeyHex:   m.keyHex,
				MegaNonceHex: m.nonceHex,
			},
		},
	}, nil
}

func TestAutoHosterResolveAndMegaDecryptPipeline(t *testing.T) {
	plaintext := []byte("hello from encrypted mega stream pipeline test 1234567890!")
	aesKey := []byte("0123456789abcdef")
	nonce := []byte("12345678")
	iv := make([]byte, 16)
	copy(iv[:8], nonce)
	block, err := aes.NewCipher(aesKey)
	if err != nil {
		t.Fatal(err)
	}
	ciphertext := make([]byte, len(plaintext))
	cipher.NewCTR(block, iv).XORKeyStream(ciphertext, plaintext)

	fileSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.ServeContent(w, r, "blob", time.Now(), bytes.NewReader(ciphertext))
	}))
	defer fileSrv.Close()

	dir := t.TempDir()
	_, srv := newPipelineTestServer(t, dir)
	srv.hoster.AddResolver(&mockMegaPipelineResolver{
		downloadURL: fileSrv.URL + "/blob",
		filename:    "secret.txt",
		keyHex:      hex.EncodeToString(aesKey),
		nonceHex:    hex.EncodeToString(nonce),
	})

	resp := callPipelineRPC(t, srv, "gdl.addUri", []any{
		[]string{"https://mega.test/file/abc#key"},
		map[string]any{"dir": dir},
	})
	if resp.Error != nil {
		t.Fatalf("gdl.addUri failed: %+v", resp.Error)
	}
	gid, _ := resp.Result.(string)
	if gid == "" {
		t.Fatalf("expected non-empty gid")
	}

	outPath := filepath.Join(dir, "secret.txt")
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if data, rerr := os.ReadFile(outPath); rerr == nil && bytes.Equal(data, plaintext) {
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	got, _ := os.ReadFile(outPath)
	t.Fatalf("expected decrypted file %q, got %q", string(plaintext), string(got))
}

func TestWaitForAllPartsAutoExtract(t *testing.T) {
	var zipBuf bytes.Buffer
	zw := zip.NewWriter(&zipBuf)
	f, err := zw.Create("inside.txt")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.Write([]byte("extracted-after-all-parts"))
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	zipBytes := zipBuf.Bytes()

	fileSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, ".zip") {
			http.ServeContent(w, r, "bundle.zip", time.Now(), bytes.NewReader(zipBytes))
			return
		}
		http.ServeContent(w, r, "bundle.part2.rar", time.Now(), bytes.NewReader([]byte("part2-bytes")))
	}))
	defer fileSrv.Close()

	dir := t.TempDir()
	mgr, srv := newPipelineTestServer(t, dir)
	srv.ExtractService().SetConfig(extract.Config{
		Enabled:      true,
		CreateSubdir: true,
		Overwrite:    true,
	})

	// Add part2 paused first in the same package, then add primary archive active.
	p2Resp := callPipelineRPC(t, srv, "gdl.addUri", []any{
		[]string{fileSrv.URL + "/bundle.part2.rar"},
		map[string]any{"dir": dir, "package-id": "pkg-multi", "package-name": "Bundle", "pause": "true"},
	})
	if p2Resp.Error != nil {
		t.Fatalf("add part2 failed: %+v", p2Resp.Error)
	}
	p2GID := p2Resp.Result.(string)

	p1Resp := callPipelineRPC(t, srv, "gdl.addUri", []any{
		[]string{fileSrv.URL + "/bundle.zip"},
		map[string]any{"dir": dir, "package-id": "pkg-multi", "package-name": "Bundle"},
	})
	if p1Resp.Error != nil {
		t.Fatalf("add part1 failed: %+v", p1Resp.Error)
	}
	p1GID := p1Resp.Result.(string)

	// Wait for part1 to finish while part2 is still paused.
	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		snap, ok := mgr.Get(p1GID)
		if ok && snap.Status == gdl.StatusComplete {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	// Auto-extract must NOT have extracted yet because part2 is still paused.
	time.Sleep(150 * time.Millisecond)
	extractedFile := filepath.Join(dir, "bundle", "inside.txt")
	if _, statErr := os.Stat(extractedFile); statErr == nil {
		t.Fatalf("expected auto-extract to wait until all sibling parts complete")
	}

	// Resume part2; once it finishes, the primary archive should auto-extract.
	if err := mgr.Unpause(p2GID); err != nil {
		t.Fatalf("unpause part2: %v", err)
	}
	deadline = time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if data, rerr := os.ReadFile(extractedFile); rerr == nil && string(data) == "extracted-after-all-parts" {
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatalf("expected %s to be auto-extracted after all package parts completed", extractedFile)
}

func TestPackagizerAppliedOnGdlAddUri(t *testing.T) {
	dir := t.TempDir()
	customDir := filepath.Join(dir, "iso-files")
	mgr, srv := newPipelineTestServer(t, dir)

	if _, err := srv.packagizer.Save(packagizer.Rule{
		Name:           "ISO Rule",
		Enabled:        true,
		Priority:       10,
		URLPattern:     `/releases/([^/]+)/([^/]+\.iso)$`,
		SetDir:         customDir,
		SetPackageName: "Release-$1",
		SetCategory:    "ISOs",
		SetSplit:       4,
	}); err != nil {
		t.Fatal(err)
	}

	resp := callPipelineRPC(t, srv, "gdl.addUri", []any{
		[]string{"https://example.com/releases/v2/ubuntu.iso"},
		map[string]any{"pause": "true"},
	})
	if resp.Error != nil {
		t.Fatalf("gdl.addUri failed: %+v", resp.Error)
	}
	gid := resp.Result.(string)
	snap, ok := mgr.Get(gid)
	if !ok {
		t.Fatalf("task not found")
	}
	if snap.Dir != customDir {
		t.Fatalf("expected dir %q, got %q", customDir, snap.Dir)
	}
	if snap.PackageName != "Release-v2" || snap.PackageID == "" {
		t.Fatalf("expected package Release-v2 with generated ID, got name=%q id=%q", snap.PackageName, snap.PackageID)
	}
	if snap.Category != "ISOs" || snap.Split != 4 {
		t.Fatalf("expected category=ISOs split=4, got category=%q split=%d", snap.Category, snap.Split)
	}
}

func TestProxyFailoverTrackedOnDownloadErrorAndConfirmGrabbed(t *testing.T) {
	dir := t.TempDir()
	_, srv := newPipelineTestServer(t, dir)

	saved, err := srv.proxies.Save(proxy.Entry{
		Name:    "Dead Proxy",
		URL:     "http://127.0.0.1:1",
		Enabled: true,
	})
	if err != nil {
		t.Fatal(err)
	}

	grabResp := callPipelineRPC(t, srv, "gdl.grabLinks", []any{
		map[string]any{
			"urls":      []string{"http://127.0.0.1:2/file.bin"},
			"skipProbe": true,
		},
	})
	if grabResp.Error != nil {
		t.Fatalf("grabLinks failed: %+v", grabResp.Error)
	}

	confResp := callPipelineRPC(t, srv, "gdl.confirmGrabbed", []any{map[string]any{}})
	if confResp.Error != nil {
		t.Fatalf("confirmGrabbed failed: %+v", confResp.Error)
	}
	raw, _ := json.Marshal(confResp.Result)
	var out struct {
		GIDs []string `json:"gids"`
	}
	_ = json.Unmarshal(raw, &out)
	if len(out.GIDs) != 1 {
		t.Fatalf("expected 1 gid, got %d", len(out.GIDs))
	}

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		entries := srv.proxies.List()
		if len(entries) == 1 && entries[0].ID == saved.ID && entries[0].FailCount >= 1 {
			return
		}
		time.Sleep(30 * time.Millisecond)
	}
	t.Fatalf("expected proxy FailCount >= 1 after download error, got %+v", srv.proxies.List())
}
