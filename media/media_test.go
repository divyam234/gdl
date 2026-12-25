package media

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestParseSHA256Sums(t *testing.T) {
	content := `
# yt-dlp checksums
aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa  yt-dlp_linux
bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb  *yt-dlp_linux_aarch64
cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc  ./yt-dlp.exe
`
	if got, ok := ParseSHA256Sums(content, "yt-dlp_linux"); !ok || got != strings.Repeat("a", 64) {
		t.Fatalf("unexpected hash for yt-dlp_linux: %q %v", got, ok)
	}
	if got, ok := ParseSHA256Sums(content, "yt-dlp_linux_aarch64"); !ok || got != strings.Repeat("b", 64) {
		t.Fatalf("unexpected hash for yt-dlp_linux_aarch64: %q %v", got, ok)
	}
	if got, ok := ParseSHA256Sums(content, "yt-dlp.exe"); !ok || got != strings.Repeat("c", 64) {
		t.Fatalf("unexpected hash for yt-dlp.exe: %q %v", got, ok)
	}
	if _, ok := ParseSHA256Sums(content, "missing"); ok {
		t.Fatal("expected missing asset to return ok=false")
	}
}

func TestBuildFormatOptions_GuaranteesAudioAndPairsContainers(t *testing.T) {
	sample := rawYtdlpJSON{
		ID:           "dQw4w9WgXcQ",
		Title:        "Test Video: 4K / Sample?",
		Uploader:     "Tester",
		Duration:     212,
		Thumbnail:    "https://i.ytimg.com/vi/dQw4w9WgXcQ/maxresdefault.jpg",
		WebpageURL:   "https://www.youtube.com/watch?v=dQw4w9WgXcQ",
		Extractor:    "youtube",
		ExtractorKey: "Youtube",
		Formats: []rawYtdlpFormat{
			// Storyboard & HLS should be ignored
			{FormatID: "sb0", URL: "https://example.com/sb.mhtml", Ext: "mhtml", Protocol: "mhtml", VCodec: "none", ACodec: "none"},
			{FormatID: "hls1", URL: "https://example.com/index.m3u8", Ext: "mp4", Protocol: "m3u8_native", Height: 1080, VCodec: "avc1.640028", ACodec: "mp4a.40.2"},
			// Audio tracks
			{FormatID: "140", URL: "https://cdn.example/140.m4a", Ext: "m4a", Protocol: "https", VCodec: "none", ACodec: "mp4a.40.2", ABR: 128, Filesize: 3_000_000},
			{FormatID: "251", URL: "https://cdn.example/251.webm", Ext: "webm", Protocol: "https", VCodec: "none", ACodec: "opus", ABR: 160, Filesize: 3_500_000},
			// Pre-muxed 360p MP4
			{FormatID: "18", URL: "https://cdn.example/18.mp4", Ext: "mp4", Protocol: "https", Width: 640, Height: 360, FPS: 30, VCodec: "avc1.42001E", ACodec: "mp4a.40.2", TBR: 600, Filesize: 12_000_000},
			// Video-only 1080p MP4 H.264 & AV1
			{FormatID: "137", URL: "https://cdn.example/137.mp4", Ext: "mp4", Protocol: "https", Width: 1920, Height: 1080, FPS: 30, VCodec: "avc1.640028", ACodec: "none", TBR: 3200, Filesize: 40_000_000},
			{FormatID: "399", URL: "https://cdn.example/399.mp4", Ext: "mp4", Protocol: "https", Width: 1920, Height: 1080, FPS: 60, VCodec: "av01.0.08M.08", ACodec: "none", TBR: 2800, Filesize: 35_000_000},
			// Video-only 2160p WebM VP9
			{FormatID: "313", URL: "https://cdn.example/313.webm", Ext: "webm", Protocol: "https", Width: 3840, Height: 2160, FPS: 30, VCodec: "vp9", ACodec: "none", TBR: 15000, Filesize: 180_000_000},
		},
	}

	opts := BuildFormatOptions(sample)
	if len(opts) == 0 {
		t.Fatal("expected format options")
	}

	for _, opt := range opts {
		if opt.Kind != "video+audio" && opt.Kind != "audio" {
			t.Fatalf("unexpected kind %q for %s", opt.Kind, opt.ID)
		}
		if opt.Kind == "video+audio" && opt.NeedsMerge {
			if opt.VideoTrack == nil || opt.AudioTrack == nil {
				t.Fatalf("merged option %s missing video or audio track", opt.ID)
			}
			if opt.RemuxEngine != "pure-go" {
				t.Fatalf("expected pure-go remux for %s, got %q", opt.ID, opt.RemuxEngine)
			}
		}
	}

	// Highest resolution (2160p WebM VP9 + Opus) should come first.
	if opts[0].Height != 2160 || opts[0].Ext != "webm" || opts[0].ID != "313+251" {
		t.Fatalf("expected 2160p webm paired with 251 first, got %+v", opts[0])
	}
	if opts[0].Filesize != 183_500_000 {
		t.Fatalf("expected combined filesize 183500000, got %d", opts[0].Filesize)
	}

	// Verify 1080p MP4 paired with 140 exists.
	found137 := false
	for _, opt := range opts {
		if opt.ID == "137+140" && opt.Ext == "mp4" && opt.Filesize == 43_000_000 {
			found137 = true
		}
	}
	if !found137 {
		t.Fatalf("expected 137+140 mp4 option in %+v", opts)
	}

	// Verify audio-only options exist at the end.
	if opts[len(opts)-1].Kind != "audio" {
		t.Fatalf("expected audio-only options at end, got %+v", opts[len(opts)-1])
	}
}

func TestBuildFormatOptions_SkipsVideoOnlyWhenNoCompatibleAudio(t *testing.T) {
	sample := rawYtdlpJSON{
		ID:    "no-audio",
		Title: "Silent Clip",
		Formats: []rawYtdlpFormat{
			{FormatID: "137", URL: "https://cdn.example/137.mp4", Ext: "mp4", Protocol: "https", Height: 1080, VCodec: "avc1", ACodec: "none"},
		},
	}
	opts := BuildFormatOptions(sample)
	if len(opts) != 0 {
		t.Fatalf("expected 0 options when no audio track exists, got %+v", opts)
	}
}

func TestSanitizeFilename(t *testing.T) {
	got := SanitizeFilename(`  My Video: "4K" / Test? *Part 1*  `)
	if got != "My Video 4K Test Part 1" {
		t.Fatalf("unexpected sanitized filename: %q", got)
	}
}

func TestPureGoRemuxMP4AndWebM_WithFFmpegFixtures(t *testing.T) {
	ffmpegBin, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("ffmpeg not installed; skipping fixture remux test")
	}
	ffprobeBin, _ := exec.LookPath("ffprobe")

	dir := t.TempDir()

	// 1. Test Pure-Go Classic MP4 (H.264 + AAC) remux
	mp4Vid := filepath.Join(dir, "v.mp4")
	mp4Aud := filepath.Join(dir, "a.m4a")
	mp4Out := filepath.Join(dir, "merged.mp4")

	runCmd(t, ffmpegBin, "-y", "-v", "error", "-f", "lavfi", "-i", "testsrc=duration=1:size=160x120:rate=24", "-c:v", "libx264", "-pix_fmt", "yuv420p", "-an", mp4Vid)
	runCmd(t, ffmpegBin, "-y", "-v", "error", "-f", "lavfi", "-i", "sine=frequency=440:duration=1", "-c:a", "aac", "-vn", mp4Aud)

	if err := Remux(context.Background(), mp4Vid, mp4Aud, mp4Out); err != nil {
		t.Fatalf("Remux classic MP4 failed: %v", err)
	}
	if ffprobeBin != "" {
		verifyStreamsWithFFprobe(t, ffprobeBin, mp4Out, true, true)
	}
	runCmd(t, ffmpegBin, "-v", "error", "-i", mp4Out, "-f", "null", "-")

	// 2. Test Pure-Go Fragmented MP4 (fMP4 video + fMP4 audio, as served by YouTube DASH)
	fmp4Vid := filepath.Join(dir, "fv.mp4")
	fmp4Aud := filepath.Join(dir, "fa.m4a")
	fmp4Out := filepath.Join(dir, "merged_frag.mp4")

	runCmd(t, ffmpegBin, "-y", "-v", "error", "-f", "lavfi", "-i", "testsrc=duration=2:size=160x120:rate=24", "-c:v", "libx264", "-pix_fmt", "yuv420p", "-g", "24", "-movflags", "frag_keyframe+empty_moov+default_base_moof", "-an", fmp4Vid)
	runCmd(t, ffmpegBin, "-y", "-v", "error", "-f", "lavfi", "-i", "sine=frequency=440:duration=2", "-c:a", "aac", "-movflags", "frag_keyframe+empty_moov+default_base_moof", "-vn", fmp4Aud)

	if err := Remux(context.Background(), fmp4Vid, fmp4Aud, fmp4Out); err != nil {
		t.Fatalf("Remux fMP4 failed: %v", err)
	}
	if ffprobeBin != "" {
		verifyStreamsWithFFprobe(t, ffprobeBin, fmp4Out, true, true)
	}
	runCmd(t, ffmpegBin, "-v", "error", "-i", fmp4Out, "-f", "null", "-")

	// 3. Test Pure-Go Mixed MP4 (Fragmented MP4 video + Classic M4A audio)
	mixedOut := filepath.Join(dir, "merged_mixed.mp4")
	if err := Remux(context.Background(), fmp4Vid, mp4Aud, mixedOut); err != nil {
		t.Fatalf("Remux mixed fMP4+classic failed: %v", err)
	}
	if ffprobeBin != "" {
		verifyStreamsWithFFprobe(t, ffprobeBin, mixedOut, true, true)
	}
	runCmd(t, ffmpegBin, "-v", "error", "-i", mixedOut, "-f", "null", "-")

	// 4. Test Pure-Go WebM (VP9 + Opus) remux
	webmVid := filepath.Join(dir, "v.webm")
	webmAud := filepath.Join(dir, "a.webm")
	webmOut := filepath.Join(dir, "merged.webm")

	runCmd(t, ffmpegBin, "-y", "-v", "error", "-f", "lavfi", "-i", "testsrc=duration=1:size=160x120:rate=24", "-c:v", "libvpx-vp9", "-deadline", "realtime", "-cpu-used", "8", "-an", webmVid)
	runCmd(t, ffmpegBin, "-y", "-v", "error", "-f", "lavfi", "-i", "sine=frequency=440:duration=1", "-c:a", "libopus", "-vn", webmAud)

	if err := Remux(context.Background(), webmVid, webmAud, webmOut); err != nil {
		t.Fatalf("Remux WebM failed: %v", err)
	}
	if ffprobeBin != "" {
		verifyStreamsWithFFprobe(t, ffprobeBin, webmOut, true, true)
	}
	runCmd(t, ffmpegBin, "-v", "error", "-i", webmOut, "-f", "null", "-")
}

func runCmd(t *testing.T, name string, args ...string) {
	t.Helper()
	out, err := exec.Command(name, args...).CombinedOutput()
	if err != nil {
		t.Fatalf("%s %v failed: %v\n%s", name, args, err, string(out))
	}
}

func verifyStreamsWithFFprobe(t *testing.T, ffprobeBin, path string, wantVideo, wantAudio bool) {
	t.Helper()
	out, err := exec.Command(ffprobeBin, "-v", "error", "-show_streams", "-of", "json", path).CombinedOutput()
	if err != nil {
		t.Fatalf("ffprobe %s failed: %v\n%s", path, err, string(out))
	}
	var parsed struct {
		Streams []struct {
			CodecType string `json:"codec_type"`
		} `json:"streams"`
	}
	if err := json.Unmarshal(out, &parsed); err != nil {
		t.Fatalf("parse ffprobe json: %v", err)
	}
	hasV, hasA := false, false
	for _, s := range parsed.Streams {
		if s.CodecType == "video" {
			hasV = true
		}
		if s.CodecType == "audio" {
			hasA = true
		}
	}
	if hasV != wantVideo || hasA != wantAudio {
		t.Fatalf("%s streams mismatch: got video=%v audio=%v, want video=%v audio=%v", path, hasV, hasA, wantVideo, wantAudio)
	}
}

func TestServiceOptionsRoundTrip(t *testing.T) {
	svc := NewService(filepath.Join(t.TempDir(), "bin"))
	svc.LoadFromOptions(map[string]string{
		"ytdlp-enabled": "true",
		"ytdlp-path":    "/custom/yt-dlp",
		"quickjs-path":  "/custom/qjs",
		"ytdlp-split":   "6",
	})
	cfg := svc.Config()
	if !cfg.Enabled || cfg.YtdlpPath != "/custom/yt-dlp" || cfg.QuickJSPath != "/custom/qjs" || cfg.DefaultSplit != 6 {
		t.Fatalf("unexpected loaded config: %+v", cfg)
	}
	m := svc.ToOptionsMap()
	if m["ytdlp-enabled"] != "true" || m["ytdlp-split"] != "6" || m["quickjs-path"] != "/custom/qjs" {
		t.Fatalf("unexpected options map: %+v", m)
	}
	if _, err := os.Stat(svc.BinDir()); err == nil {
		t.Fatalf("binDir should not be created until install")
	}
}

func TestQuickJSReleaseAsset(t *testing.T) {
	cases := []struct {
		goos, goarch string
		want         string
		wantErr      bool
	}{
		{"linux", "amd64", "qjs-linux-x86_64", false},
		{"linux", "arm64", "qjs-linux-aarch64", false},
		{"darwin", "arm64", "qjs-darwin-arm64", false},
		{"darwin", "amd64", "qjs-darwin-x86_64", false},
		{"windows", "amd64", "qjs-windows-x86_64.exe", false},
		{"windows", "386", "qjs-windows-x86.exe", false},
		{"plan9", "amd64", "", true},
	}
	for _, tc := range cases {
		got, err := QuickJSReleaseAsset(tc.goos, tc.goarch)
		if tc.wantErr {
			if err == nil {
				t.Fatalf("QuickJSReleaseAsset(%s,%s): expected error, got %q", tc.goos, tc.goarch, got)
			}
			continue
		}
		if err != nil || got != tc.want {
			t.Fatalf("QuickJSReleaseAsset(%s,%s) = (%q, %v), want (%q, nil)", tc.goos, tc.goarch, got, err, tc.want)
		}
	}
}

func TestInstallOrUpdateQuickJS_AndJSRuntimeArgs(t *testing.T) {
	asset, err := QuickJSReleaseAsset(runtime.GOOS, runtime.GOARCH)
	if err != nil {
		t.Skipf("unsupported test platform: %v", err)
	}

	payload := []byte("#!/bin/sh\necho \"quickjs version 0.18.0\"\n")
	sum := sha256.Sum256(payload)
	hexSum := hex.EncodeToString(sum[:])

	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/latest":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"tag_name": "v0.18.0",
				"assets": []map[string]any{
					{
						"name":                 asset,
						"browser_download_url": srv.URL + "/download/" + asset,
						"digest":               "sha256:" + hexSum,
					},
				},
			})
		case "/download/" + asset:
			_, _ = w.Write(payload)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	origAPI := quickjsReleaseAPIURL
	origBase := quickjsReleaseBaseURL
	quickjsReleaseAPIURL = srv.URL + "/api/latest"
	quickjsReleaseBaseURL = srv.URL + "/download"
	t.Cleanup(func() {
		quickjsReleaseAPIURL = origAPI
		quickjsReleaseBaseURL = origBase
	})

	svc := NewService(filepath.Join(t.TempDir(), "bin"))

	// First install downloads, verifies SHA-256, and sets +x.
	res, err := svc.InstallOrUpdateQuickJS(context.Background(), nil)
	if err != nil {
		t.Fatalf("InstallOrUpdateQuickJS failed: %v", err)
	}
	if !res.Updated || res.SHA256 != hexSum || res.Asset != asset {
		t.Fatalf("unexpected install result: %+v", res)
	}

	// Isolate PATH so system bun/node/deno do not shadow the managed QuickJS fallback.
	t.Setenv("PATH", t.TempDir())

	// Managed QuickJS should resolve and feed --js-runtimes quickjs:<path> when no bun/node/deno is on PATH.
	resolved, managed, err := svc.ResolveQuickJS()
	if err != nil || !managed || resolved != res.Path {
		t.Fatalf("ResolveQuickJS = (%q, %v, %v), want (%q, true, nil)", resolved, managed, err, res.Path)
	}
	args := svc.jsRuntimeArgs()
	if len(args) != 2 || args[0] != "--js-runtimes" || args[1] != "quickjs:"+res.Path {
		t.Fatalf("unexpected jsRuntimeArgs: %v", args)
	}

	// Second install should skip download when SHA-256 matches.
	res2, err := svc.InstallOrUpdateQuickJS(context.Background(), nil)
	if err != nil {
		t.Fatalf("second InstallOrUpdateQuickJS failed: %v", err)
	}
	if res2.Updated {
		t.Fatalf("expected second install to be a no-op (Updated=false), got %+v", res2)
	}
}

func TestResolveJSRuntime_Priority(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell script stubs require POSIX")
	}

	makeBin := func(dir, name string) string {
		t.Helper()
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte("#!/bin/sh\necho \"1.0.0\"\n"), 0o755); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
		return p
	}

	pathDir := t.TempDir()
	binDir := t.TempDir()
	svc := NewService(binDir)
	t.Setenv("PATH", pathDir)

	// 1. Nothing installed -> error and nil args.
	if _, err := svc.ResolveJSRuntime(); err == nil {
		t.Fatalf("expected error when no JS runtime exists")
	}
	if args := svc.jsRuntimeArgs(); args != nil {
		t.Fatalf("expected nil args when no JS runtime exists, got %v", args)
	}

	// 2. Managed QuickJS only -> resolves to quickjs.
	qjsPath := makeBin(binDir, "qjs")
	rt, err := svc.ResolveJSRuntime()
	if err != nil || rt.Name != "quickjs" || rt.Path != qjsPath || !rt.Managed {
		t.Fatalf("got (%+v, %v), want quickjs managed at %s", rt, err, qjsPath)
	}

	// 3. Add deno -> deno beats managed QuickJS.
	denoPath := makeBin(pathDir, "deno")
	rt, err = svc.ResolveJSRuntime()
	if err != nil || rt.Name != "deno" || rt.Path != denoPath || rt.Managed {
		t.Fatalf("got (%+v, %v), want deno at %s", rt, err, denoPath)
	}

	// 4. Add node -> node beats deno.
	nodePath := makeBin(pathDir, "node")
	rt, err = svc.ResolveJSRuntime()
	if err != nil || rt.Name != "node" || rt.Path != nodePath {
		t.Fatalf("got (%+v, %v), want node at %s", rt, err, nodePath)
	}

	// 5. Add bun -> bun beats node and deno.
	bunPath := makeBin(pathDir, "bun")
	rt, err = svc.ResolveJSRuntime()
	if err != nil || rt.Name != "bun" || rt.Path != bunPath {
		t.Fatalf("got (%+v, %v), want bun at %s", rt, err, bunPath)
	}
	args := svc.jsRuntimeArgs()
	if len(args) != 2 || args[0] != "--js-runtimes" || args[1] != "bun:"+bunPath {
		t.Fatalf("unexpected jsRuntimeArgs: %v", args)
	}

	// 6. Explicit custom QuickJSPath override wins even when bun is on PATH.
	customQjs := makeBin(t.TempDir(), "custom-qjs")
	cfg := svc.Config()
	cfg.QuickJSPath = customQjs
	svc.SetConfig(cfg)
	rt, err = svc.ResolveJSRuntime()
	if err != nil || rt.Name != "quickjs" || rt.Path != customQjs || rt.Managed {
		t.Fatalf("got (%+v, %v), want custom quickjs at %s", rt, err, customQjs)
	}
}
