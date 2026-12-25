package media

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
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
		"ytdlp-split":   "6",
	})
	cfg := svc.Config()
	if !cfg.Enabled || cfg.YtdlpPath != "/custom/yt-dlp" || cfg.DefaultSplit != 6 {
		t.Fatalf("unexpected loaded config: %+v", cfg)
	}
	m := svc.ToOptionsMap()
	if m["ytdlp-enabled"] != "true" || m["ytdlp-split"] != "6" {
		t.Fatalf("unexpected options map: %+v", m)
	}
	if _, err := os.Stat(svc.BinDir()); err == nil {
		t.Fatalf("binDir should not be created until install")
	}
}
