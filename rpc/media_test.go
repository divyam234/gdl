package rpc

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/divyam234/gdl"
	"github.com/divyam234/gdl/media"
)

func callRPC(t *testing.T, srv *Server, method string, params ...any) rpcResponse {
	t.Helper()
	body, err := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"id":      "1",
		"method":  method,
		"params":  params,
	})
	if err != nil {
		t.Fatalf("marshal rpc: %v", err)
	}
	req := httptest.NewRequest(http.MethodPost, "/jsonrpc", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("rpc %s HTTP %d: %s", method, rec.Code, rec.Body.String())
	}
	var resp rpcResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal rpc response: %v", err)
	}
	return resp
}

func TestMediaRPC_ConfigAndStatus(t *testing.T) {
	dir := t.TempDir()
	client, err := gdl.NewClient(gdl.Config{Dir: dir})
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	mgr := gdl.NewManager(client)
	defer mgr.Shutdown()

	srv := NewServer(mgr, Options{})

	resp := callRPC(t, srv, "gdl.getMediaStatus")
	if resp.Error != nil {
		t.Fatalf("getMediaStatus error: %+v", resp.Error)
	}

	resp = callRPC(t, srv, "gdl.setMediaConfig", map[string]any{
		"enabled":      true,
		"defaultSplit": 6,
	})
	if resp.Error != nil {
		t.Fatalf("setMediaConfig error: %+v", resp.Error)
	}

	b, _ := json.Marshal(resp.Result)
	var st media.Status
	_ = json.Unmarshal(b, &st)
	if !st.Enabled || st.DefaultSplit != 6 {
		t.Fatalf("unexpected media status: %+v", st)
	}
}

func TestMediaRPC_AddMediaDualTrackAutoRemux(t *testing.T) {
	ffmpegBin, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("ffmpeg not installed; skipping dual-track auto-remux RPC test")
	}

	fixtureDir := t.TempDir()
	mp4Vid := filepath.Join(fixtureDir, "v.mp4")
	mp4Aud := filepath.Join(fixtureDir, "a.m4a")

	if out, err := exec.Command(ffmpegBin, "-y", "-v", "error", "-f", "lavfi", "-i", "testsrc=duration=1:size=160x120:rate=24", "-c:v", "libx264", "-pix_fmt", "yuv420p", "-an", mp4Vid).CombinedOutput(); err != nil {
		t.Fatalf("gen video fixture: %v\n%s", err, string(out))
	}
	if out, err := exec.Command(ffmpegBin, "-y", "-v", "error", "-f", "lavfi", "-i", "sine=frequency=440:duration=1", "-c:a", "aac", "-vn", mp4Aud).CombinedOutput(); err != nil {
		t.Fatalf("gen audio fixture: %v\n%s", err, string(out))
	}

	// Serve fixtures over local HTTP server.
	fs := httptest.NewServer(http.FileServer(http.Dir(fixtureDir)))
	defer fs.Close()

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
	srv.MediaService().SetConfig(media.Config{Enabled: true, DefaultSplit: 2})

	resp := callRPC(t, srv, "gdl.addMedia", map[string]any{
		"title": "Sample Dual Track",
		"dir":   outDir,
		"format": media.FormatOption{
			ID:          "137+140",
			Kind:        "video+audio",
			Ext:         "mp4",
			NeedsMerge:  true,
			RemuxEngine: "pure-go",
			VideoTrack: &media.TrackSpec{
				FormatID: "137",
				URL:      fs.URL + "/v.mp4",
				Ext:      "mp4",
			},
			AudioTrack: &media.TrackSpec{
				FormatID: "140",
				URL:      fs.URL + "/a.m4a",
				Ext:      "m4a",
			},
		},
	})
	if resp.Error != nil {
		t.Fatalf("addMedia error: %+v", resp.Error)
	}

	resMap, _ := resp.Result.(map[string]any)
	gid, _ := resMap["gid"].(string)
	if gid == "" {
		t.Fatalf("expected non-empty gid in addMedia response: %+v", resMap)
	}

	mergedPath := filepath.Join(outDir, "Sample Dual Track.mp4")
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		snap, ok := mgr.Get(gid)
		if ok && snap.Status == gdl.StatusComplete {
			if info, err := os.Stat(mergedPath); err == nil && info.Size() > 0 {
				if all := mgr.ListByStatus(gdl.StatusActive, gdl.StatusWaiting, gdl.StatusPaused, gdl.StatusComplete, gdl.StatusError, gdl.StatusRemoved); len(all) != 1 {
					t.Fatalf("expected exactly 1 unified task in manager, got %d", len(all))
				}
				return
			}
		}
		time.Sleep(100 * time.Millisecond)
	}
	entries, _ := os.ReadDir(outDir)
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	snap, _ := mgr.Get(gid)
	t.Fatalf("expected merged file %s; entries=%v snap=%+v", mergedPath, names, snap)
}
