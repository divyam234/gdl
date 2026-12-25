package media

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode"
)

// InspectRequest specifies parameters for inspecting a media URL via yt-dlp.
type InspectRequest struct {
	URL       string            `json:"url"`
	Cookies   string            `json:"cookies,omitempty"`   // Optional Cookie header ("a=b; c=d") or Netscape cookies.txt
	UserAgent string            `json:"userAgent,omitempty"` // Optional User-Agent to forward to yt-dlp
	Headers   map[string]string `json:"headers,omitempty"`   // Optional extra HTTP headers
}

// TrackSpec represents a single downloadable stream URL and its required HTTP headers.
type TrackSpec struct {
	FormatID string            `json:"formatId"`
	URL      string            `json:"url"`
	Ext      string            `json:"ext"`
	Filesize int64             `json:"filesize,omitempty"`
	Headers  map[string]string `json:"headers,omitempty"`
}

// FormatOption is a validated, ready-to-play download choice shown in UI/Extension dropdowns.
// Every FormatOption is guaranteed to have audio (Kind is "video+audio" or "audio").
type FormatOption struct {
	ID             string     `json:"id"`
	Label          string     `json:"label"`
	Kind           string     `json:"kind"` // "video+audio" or "audio"
	Ext            string     `json:"ext"`
	Width          int        `json:"width,omitempty"`
	Height         int        `json:"height,omitempty"`
	FPS            float64    `json:"fps,omitempty"`
	VCodec         string     `json:"vcodec,omitempty"`
	ACodec         string     `json:"acodec,omitempty"`
	Filesize       int64      `json:"filesize,omitempty"`
	FilesizeApprox bool       `json:"filesizeApprox,omitempty"`
	TBR            float64    `json:"tbr,omitempty"`
	ABR            float64    `json:"abr,omitempty"`
	NeedsMerge     bool       `json:"needsMerge"`
	RemuxEngine    string     `json:"remuxEngine,omitempty"` // "", "pure-go"
	VideoTrack     *TrackSpec `json:"videoTrack,omitempty"`
	AudioTrack     *TrackSpec `json:"audioTrack,omitempty"`
}

// MediaInfo is the normalized result of inspecting a URL via yt-dlp.
type MediaInfo struct {
	ID           string         `json:"id"`
	Title        string         `json:"title"`
	Uploader     string         `json:"uploader,omitempty"`
	Channel      string         `json:"channel,omitempty"`
	Duration     float64        `json:"duration,omitempty"`
	Thumbnail    string         `json:"thumbnail,omitempty"`
	WebpageURL   string         `json:"webpageUrl"`
	Extractor    string         `json:"extractor,omitempty"`
	ExtractorKey string         `json:"extractorKey,omitempty"`
	IsLive       bool           `json:"isLive,omitempty"`
	FilenameBase string         `json:"filenameBase"`
	Formats      []FormatOption `json:"formats"`
}

// rawYtdlpJSON models the subset of yt-dlp --dump-single-json fields we consume.
type rawYtdlpJSON struct {
	ID           string            `json:"id"`
	Title        string            `json:"title"`
	Uploader     string            `json:"uploader"`
	Channel      string            `json:"channel"`
	Duration     float64           `json:"duration"`
	Thumbnail    string            `json:"thumbnail"`
	WebpageURL   string            `json:"webpage_url"`
	Extractor    string            `json:"extractor"`
	ExtractorKey string            `json:"extractor_key"`
	IsLive       bool              `json:"is_live"`
	URL          string            `json:"url"`
	Ext          string            `json:"ext"`
	HTTPHeaders  map[string]string `json:"http_headers"`
	Formats      []rawYtdlpFormat  `json:"formats"`
}

type rawYtdlpFormat struct {
	FormatID       string            `json:"format_id"`
	URL            string            `json:"url"`
	Ext            string            `json:"ext"`
	Protocol       string            `json:"protocol"`
	Width          int               `json:"width"`
	Height         int               `json:"height"`
	FPS            float64           `json:"fps"`
	VCodec         string            `json:"vcodec"`
	ACodec         string            `json:"acodec"`
	Filesize       int64             `json:"filesize"`
	FilesizeApprox int64             `json:"filesize_approx"`
	TBR            float64           `json:"tbr"`
	VBR            float64           `json:"vbr"`
	ABR            float64           `json:"abr"`
	HasDRM         any               `json:"has_drm"`
	HTTPHeaders    map[string]string `json:"http_headers"`
}

// Inspect invokes yt-dlp in JSON-only metadata mode to extract direct stream links,
// HTTP headers, and validated Format+Audio options.
func (s *Service) Inspect(ctx context.Context, req InspectRequest) (*MediaInfo, error) {
	cfg := s.Config()
	if !cfg.Enabled {
		return nil, errors.New("media extractor is disabled; enable it in Settings → Media Extractor")
	}
	rawURL := strings.TrimSpace(req.URL)
	if rawURL == "" {
		return nil, errors.New("url is required")
	}
	parsedURL, err := url.Parse(rawURL)
	if err != nil || (parsedURL.Scheme != "http" && parsedURL.Scheme != "https") {
		return nil, errors.New("url must be an http or https URL")
	}

	binPath, _, err := s.ResolveYtdlp()
	if err != nil {
		return nil, err
	}

	baseArgs := []string{
		"--dump-single-json",
		"--no-warnings",
		"--no-playlist",
		"--skip-download",
		"--ignore-no-formats-error",
	}

	var cookieFile string
	if strings.TrimSpace(req.Cookies) != "" {
		cf, cerr := writeTempCookiesFile(parsedURL.Hostname(), req.Cookies)
		if cerr == nil && cf != "" {
			cookieFile = cf
			defer os.Remove(cookieFile)
			baseArgs = append(baseArgs, "--cookies", cookieFile)
		}
	}

	if ua := strings.TrimSpace(req.UserAgent); ua != "" {
		baseArgs = append(baseArgs, "--user-agent", ua)
	}
	for k, v := range req.Headers {
		k = strings.TrimSpace(k)
		v = strings.TrimSpace(v)
		if k == "" || v == "" || strings.EqualFold(k, "cookie") {
			continue
		}
		baseArgs = append(baseArgs, "--add-header", k+":"+v)
	}

	jsArgs := detectJSRuntimeArgs()

	runInspect := func(extraArgs []string) (*MediaInfo, string, error) {
		args := make([]string, 0, len(baseArgs)+len(extraArgs)+2)
		args = append(args, baseArgs...)
		args = append(args, extraArgs...)
		args = append(args, "--", rawURL)

		cctx, cancel := context.WithTimeout(ctx, 45*time.Second)
		defer cancel()

		cmd := exec.CommandContext(cctx, binPath, args...)
		var stdout, stderr bytes.Buffer
		cmd.Stdout = &stdout
		cmd.Stderr = &stderr

		err := cmd.Run()
		errText := strings.TrimSpace(stderr.String())
		if err != nil {
			if errText == "" {
				errText = err.Error()
			}
			return nil, errText, err
		}
		info, perr := ParseInspectJSON(stdout.Bytes(), rawURL)
		return info, errText, perr
	}

	info, errText, err := runInspect(jsArgs)
	// Older yt-dlp builds do not support --js-runtimes; retry cleanly without it.
	if err != nil && len(jsArgs) > 0 && isUnknownOptionError(errText) {
		jsArgs = nil
		info, errText, err = runInspect(nil)
	}

	// For YouTube URLs, if the default web client failed format selection or returned
	// zero direct streams (e.g., missing JS challenge solver), fall back to mobile/TV
	// player clients that expose direct progressive/DASH streams without JS challenges.
	if isYouTubeHost(parsedURL.Hostname()) && (err != nil || (info != nil && len(info.Formats) == 0)) {
		fallbackExtra := append([]string{}, jsArgs...)
		fallbackExtra = append(fallbackExtra, "--extractor-args", "youtube:player_client=android_vr,ios,tv_downgraded,web")
		if fbInfo, _, fbErr := runInspect(fallbackExtra); fbErr == nil && fbInfo != nil && (info == nil || len(fbInfo.Formats) > len(info.Formats)) {
			return fbInfo, nil
		}
	}

	if err != nil {
		// Trim noisy multiline stderr to the most informative error line.
		if idx := strings.LastIndex(errText, "ERROR:"); idx >= 0 {
			errText = strings.TrimSpace(errText[idx:])
		}
		return nil, fmt.Errorf("yt-dlp failed: %s", errText)
	}

	return info, nil
}

// detectJSRuntimeArgs returns --js-runtimes arguments for installed JavaScript runtimes
// (deno, node, bun, quickjs) so yt-dlp can solve YouTube JS challenges even when deno
// is not installed.
func detectJSRuntimeArgs() []string {
	var args []string
	for _, rt := range []string{"deno", "node", "bun", "quickjs"} {
		if p, err := exec.LookPath(rt); err == nil && p != "" {
			args = append(args, "--js-runtimes", rt+":"+p)
		}
	}
	return args
}

func isUnknownOptionError(stderr string) bool {
	lower := strings.ToLower(stderr)
	return strings.Contains(lower, "no such option") || strings.Contains(lower, "unrecognized arguments")
}

func isYouTubeHost(host string) bool {
	h := strings.ToLower(strings.TrimSpace(host))
	return h == "youtu.be" ||
		h == "youtube.com" ||
		strings.HasSuffix(h, ".youtube.com") ||
		h == "youtube-nocookie.com" ||
		strings.HasSuffix(h, ".youtube-nocookie.com")
}

// ParseInspectJSON parses yt-dlp's JSON output and builds validated Format+Audio options.
func ParseInspectJSON(data []byte, fallbackURL string) (*MediaInfo, error) {
	var raw rawYtdlpJSON
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, fmt.Errorf("parse yt-dlp json: %w", err)
	}

	webURL := strings.TrimSpace(raw.WebpageURL)
	if webURL == "" {
		webURL = fallbackURL
	}
	title := strings.TrimSpace(raw.Title)
	if title == "" {
		title = raw.ID
	}
	if title == "" {
		title = "media"
	}

	formats := BuildFormatOptions(raw)
	return &MediaInfo{
		ID:           raw.ID,
		Title:        title,
		Uploader:     raw.Uploader,
		Channel:      raw.Channel,
		Duration:     raw.Duration,
		Thumbnail:    raw.Thumbnail,
		WebpageURL:   webURL,
		Extractor:    raw.Extractor,
		ExtractorKey: raw.ExtractorKey,
		IsLive:       raw.IsLive,
		FilenameBase: SanitizeFilename(title),
		Formats:      formats,
	}, nil
}

// BuildFormatOptions converts raw yt-dlp formats into a deduplicated, sorted list of
// validated Video+Audio and Audio-Only options. Video-only streams are always paired
// with a compatible audio track so dropdowns never show silent video-only choices.
func BuildFormatOptions(raw rawYtdlpJSON) []FormatOption {
	var (
		audioOnly []rawYtdlpFormat
		muxed     []rawYtdlpFormat
		videoOnly []rawYtdlpFormat
	)

	for _, f := range raw.Formats {
		if !isDirectHTTPFormat(f) || isDRM(f.HasDRM) {
			continue
		}
		hasV := hasCodec(f.VCodec)
		hasA := hasCodec(f.ACodec)
		switch {
		case hasV && hasA:
			muxed = append(muxed, f)
		case hasV && !hasA:
			videoOnly = append(videoOnly, f)
		case !hasV && hasA:
			audioOnly = append(audioOnly, f)
		}
	}

	// Fallback for simple extractors that expose a single top-level URL without formats[].
	if len(muxed) == 0 && len(videoOnly) == 0 && len(audioOnly) == 0 && strings.HasPrefix(raw.URL, "http") {
		ext := strings.ToLower(strings.TrimSpace(raw.Ext))
		if ext == "" {
			ext = "mp4"
		}
		kind := "video+audio"
		if isAudioExt(ext) {
			kind = "audio"
		}
		track := &TrackSpec{
			FormatID: "default",
			URL:      raw.URL,
			Ext:      ext,
			Headers:  cloneHeaders(raw.HTTPHeaders),
		}
		opt := FormatOption{
			ID:         "default",
			Label:      fmt.Sprintf("Best · %s", strings.ToUpper(ext)),
			Kind:       kind,
			Ext:        ext,
			NeedsMerge: false,
		}
		if kind == "audio" {
			opt.AudioTrack = track
		} else {
			opt.VideoTrack = track
		}
		return []FormatOption{opt}
	}

	// Pick best audio streams per container family.
	bestMP4Audio := pickBestAudio(audioOnly, func(f rawYtdlpFormat) bool {
		ext := strings.ToLower(f.Ext)
		return ext == "m4a" || ext == "mp4" || strings.HasPrefix(strings.ToLower(f.ACodec), "mp4a")
	})
	bestWebMAudio := pickBestAudio(audioOnly, func(f rawYtdlpFormat) bool {
		ext := strings.ToLower(f.Ext)
		ac := strings.ToLower(f.ACodec)
		return ext == "webm" || strings.HasPrefix(ac, "opus") || strings.HasPrefix(ac, "vorbis")
	})

	var candidates []FormatOption

	// 1. Pre-muxed video+audio formats (single download, no merge needed).
	for _, vf := range muxed {
		ext := normalizeExt(vf.Ext, "mp4")
		sz, approx := effectiveSize(vf)
		vTrack := makeTrack(vf, raw.HTTPHeaders, ext)
		opt := FormatOption{
			ID:             vf.FormatID,
			Kind:           "video+audio",
			Ext:            ext,
			Width:          vf.Width,
			Height:         vf.Height,
			FPS:            vf.FPS,
			VCodec:         shortCodec(vf.VCodec),
			ACodec:         shortCodec(vf.ACodec),
			Filesize:       sz,
			FilesizeApprox: approx,
			TBR:            vf.TBR,
			ABR:            vf.ABR,
			NeedsMerge:     false,
			VideoTrack:     vTrack,
		}
		opt.Label = formatOptionLabel(opt)
		candidates = append(candidates, opt)
	}

	// 2. Video-only formats paired with a matching audio track.
	for _, vf := range videoOnly {
		vExt := normalizeExt(vf.Ext, "")
		var af *rawYtdlpFormat
		var outExt string
		var remuxEngine string

		switch vExt {
		case "mp4", "m4v":
			if bestMP4Audio != nil {
				af = bestMP4Audio
				outExt = "mp4"
				remuxEngine = "pure-go"
			}
		case "webm":
			if bestWebMAudio != nil {
				af = bestWebMAudio
				outExt = "webm"
				remuxEngine = "pure-go"
			}
		}

		// Never emit a video-only option without a valid audio pair.
		if af == nil {
			continue
		}

		vSize, vApprox := effectiveSize(vf)
		aSize, aApprox := effectiveSize(*af)
		totalSize := int64(0)
		if vSize > 0 && aSize > 0 {
			totalSize = vSize + aSize
		} else if vSize > 0 {
			totalSize = vSize
		}
		aExt := normalizeExt(af.Ext, "m4a")

		opt := FormatOption{
			ID:             vf.FormatID + "+" + af.FormatID,
			Kind:           "video+audio",
			Ext:            outExt,
			Width:          vf.Width,
			Height:         vf.Height,
			FPS:            vf.FPS,
			VCodec:         shortCodec(vf.VCodec),
			ACodec:         shortCodec(af.ACodec),
			Filesize:       totalSize,
			FilesizeApprox: vApprox || aApprox || (vSize > 0 && aSize == 0),
			TBR:            vf.TBR + af.ABR,
			ABR:            af.ABR,
			NeedsMerge:     true,
			RemuxEngine:    remuxEngine,
			VideoTrack:     makeTrack(vf, raw.HTTPHeaders, vExt),
			AudioTrack:     makeTrack(*af, raw.HTTPHeaders, aExt),
		}
		opt.Label = formatOptionLabel(opt)
		candidates = append(candidates, opt)
	}

	// Deduplicate video+audio options by (height, fpsBucket, ext, vcodecFamily),
	// keeping the highest bitrate / non-merge preference.
	videoOpts := deduplicateVideoOptions(candidates)
	sort.SliceStable(videoOpts, func(i, j int) bool {
		a, b := videoOpts[i], videoOpts[j]
		if a.Height != b.Height {
			return a.Height > b.Height
		}
		aFPS, bFPS := int(math.Round(a.FPS)), int(math.Round(b.FPS))
		if aFPS != bFPS {
			return aFPS > bFPS
		}
		// Prefer MP4 over WebM at the same resolution/fps for broadest playback compatibility.
		if a.Ext != b.Ext {
			if a.Ext == "mp4" {
				return true
			}
			if b.Ext == "mp4" {
				return false
			}
		}
		if a.NeedsMerge != b.NeedsMerge {
			return !a.NeedsMerge
		}
		return a.TBR > b.TBR
	})

	// 3. Audio-only options (best per ext/codec family).
	audioOpts := buildAudioOnlyOptions(audioOnly, raw.HTTPHeaders)

	result := make([]FormatOption, 0, len(videoOpts)+len(audioOpts))
	result = append(result, videoOpts...)
	result = append(result, audioOpts...)
	return result
}

func deduplicateVideoOptions(in []FormatOption) []FormatOption {
	type key struct {
		height int
		fps    int
		ext    string
		vcodec string
	}
	best := make(map[key]FormatOption, len(in))
	for _, opt := range in {
		fpsBucket := int(math.Round(opt.FPS))
		if fpsBucket <= 31 {
			fpsBucket = 30
		} else if fpsBucket >= 55 && fpsBucket <= 65 {
			fpsBucket = 60
		}
		k := key{
			height: opt.Height,
			fps:    fpsBucket,
			ext:    opt.Ext,
			vcodec: opt.VCodec,
		}
		prev, exists := best[k]
		if !exists || isBetterVideoOption(opt, prev) {
			best[k] = opt
		}
	}
	out := make([]FormatOption, 0, len(best))
	for _, opt := range best {
		out = append(out, opt)
	}
	return out
}

func isBetterVideoOption(a, b FormatOption) bool {
	if a.NeedsMerge != b.NeedsMerge && a.Height == b.Height && a.TBR >= b.TBR*0.85 {
		return !a.NeedsMerge
	}
	if a.TBR != b.TBR {
		return a.TBR > b.TBR
	}
	return a.Filesize > b.Filesize
}

func buildAudioOnlyOptions(audioOnly []rawYtdlpFormat, fallbackHeaders map[string]string) []FormatOption {
	type key struct {
		ext    string
		acodec string
	}
	best := make(map[key]rawYtdlpFormat)
	for _, af := range audioOnly {
		ext := normalizeExt(af.Ext, "m4a")
		ac := shortCodec(af.ACodec)
		k := key{ext: ext, acodec: ac}
		prev, exists := best[k]
		if !exists || audioScore(af) > audioScore(prev) {
			best[k] = af
		}
	}
	out := make([]FormatOption, 0, len(best))
	for k, af := range best {
		sz, approx := effectiveSize(af)
		abr := af.ABR
		if abr <= 0 {
			abr = af.TBR
		}
		opt := FormatOption{
			ID:             af.FormatID,
			Kind:           "audio",
			Ext:            k.ext,
			ACodec:         k.acodec,
			Filesize:       sz,
			FilesizeApprox: approx,
			TBR:            abr,
			ABR:            abr,
			NeedsMerge:     false,
			AudioTrack:     makeTrack(af, fallbackHeaders, k.ext),
		}
		opt.Label = formatOptionLabel(opt)
		out = append(out, opt)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].ABR != out[j].ABR {
			return out[i].ABR > out[j].ABR
		}
		return out[i].Ext < out[j].Ext
	})
	return out
}

func pickBestAudio(list []rawYtdlpFormat, match func(rawYtdlpFormat) bool) *rawYtdlpFormat {
	var best *rawYtdlpFormat
	for i := range list {
		f := list[i]
		if !match(f) {
			continue
		}
		if best == nil || audioScore(f) > audioScore(*best) {
			cp := f
			best = &cp
		}
	}
	return best
}

func audioScore(f rawYtdlpFormat) float64 {
	if f.ABR > 0 {
		return f.ABR
	}
	if f.TBR > 0 {
		return f.TBR
	}
	sz, _ := effectiveSize(f)
	return float64(sz) / 1000.0
}

func isDirectHTTPFormat(f rawYtdlpFormat) bool {
	u := strings.TrimSpace(f.URL)
	if !strings.HasPrefix(u, "http://") && !strings.HasPrefix(u, "https://") {
		return false
	}
	proto := strings.ToLower(strings.TrimSpace(f.Protocol))
	if proto != "" && proto != "https" && proto != "http" {
		// Skip m3u8/dash/rtmp manifests that gdl's HTTP downloader cannot fetch directly.
		return false
	}
	ext := strings.ToLower(strings.TrimSpace(f.Ext))
	if ext == "mhtml" || ext == "jpg" || ext == "jpeg" || ext == "png" || ext == "webp" {
		return false
	}
	return true
}

func isDRM(v any) bool {
	switch x := v.(type) {
	case bool:
		return x
	case string:
		return x != "" && !strings.EqualFold(x, "false") && !strings.EqualFold(x, "none")
	default:
		return false
	}
}

func hasCodec(c string) bool {
	c = strings.TrimSpace(strings.ToLower(c))
	return c != "" && c != "none"
}

func shortCodec(c string) string {
	c = strings.ToLower(strings.TrimSpace(c))
	switch {
	case strings.HasPrefix(c, "avc1"), strings.HasPrefix(c, "h264"):
		return "H.264"
	case strings.HasPrefix(c, "av01"):
		return "AV1"
	case strings.HasPrefix(c, "vp9"), strings.HasPrefix(c, "vp09"):
		return "VP9"
	case strings.HasPrefix(c, "vp8"):
		return "VP8"
	case strings.HasPrefix(c, "hev1"), strings.HasPrefix(c, "hvc1"), strings.HasPrefix(c, "hevc"):
		return "HEVC"
	case strings.HasPrefix(c, "mp4a"):
		return "AAC"
	case strings.HasPrefix(c, "opus"):
		return "Opus"
	case strings.HasPrefix(c, "vorbis"):
		return "Vorbis"
	case strings.HasPrefix(c, "mp3"):
		return "MP3"
	case c == "" || c == "none":
		return ""
	default:
		if idx := strings.IndexByte(c, '.'); idx > 0 {
			return strings.ToUpper(c[:idx])
		}
		return strings.ToUpper(c)
	}
}

func normalizeExt(ext, fallback string) string {
	ext = strings.ToLower(strings.TrimSpace(ext))
	if ext == "" {
		return fallback
	}
	return ext
}

func isAudioExt(ext string) bool {
	switch strings.ToLower(ext) {
	case "m4a", "mp3", "opus", "ogg", "wav", "flac", "aac":
		return true
	default:
		return false
	}
}

func effectiveSize(f rawYtdlpFormat) (int64, bool) {
	if f.Filesize > 0 {
		return f.Filesize, false
	}
	if f.FilesizeApprox > 0 {
		return f.FilesizeApprox, true
	}
	return 0, false
}

func makeTrack(f rawYtdlpFormat, fallbackHeaders map[string]string, ext string) *TrackSpec {
	headers := cloneHeaders(f.HTTPHeaders)
	if len(headers) == 0 {
		headers = cloneHeaders(fallbackHeaders)
	}
	sz, _ := effectiveSize(f)
	return &TrackSpec{
		FormatID: f.FormatID,
		URL:      f.URL,
		Ext:      ext,
		Filesize: sz,
		Headers:  headers,
	}
}

func cloneHeaders(in map[string]string) map[string]string {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string]string, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

func formatOptionLabel(opt FormatOption) string {
	parts := make([]string, 0, 4)
	if opt.Kind == "audio" {
		title := "Audio Only"
		if opt.ABR > 0 {
			title = fmt.Sprintf("Audio Only · %dk", int(math.Round(opt.ABR)))
		}
		parts = append(parts, title)
		codecPart := strings.ToUpper(opt.Ext)
		if opt.ACodec != "" {
			codecPart = fmt.Sprintf("%s (%s)", strings.ToUpper(opt.Ext), opt.ACodec)
		}
		parts = append(parts, codecPart)
	} else {
		res := "Video"
		if opt.Height > 0 {
			res = fmt.Sprintf("%dp", opt.Height)
			if opt.FPS >= 48 {
				res = fmt.Sprintf("%dp%d", opt.Height, int(math.Round(opt.FPS)))
			}
		}
		parts = append(parts, res)
		codecs := opt.VCodec
		if opt.ACodec != "" {
			if codecs != "" {
				codecs += " + " + opt.ACodec
			} else {
				codecs = opt.ACodec
			}
		}
		if codecs != "" {
			parts = append(parts, fmt.Sprintf("%s (%s)", strings.ToUpper(opt.Ext), codecs))
		} else {
			parts = append(parts, strings.ToUpper(opt.Ext))
		}
	}

	if opt.Filesize > 0 {
		prefix := ""
		if opt.FilesizeApprox {
			prefix = "~"
		}
		parts = append(parts, prefix+formatHumanBytes(opt.Filesize))
	}
	return strings.Join(parts, " · ")
}

func formatHumanBytes(n int64) string {
	const (
		kb = 1024.0
		mb = kb * 1024
		gb = mb * 1024
	)
	v := float64(n)
	switch {
	case v >= gb:
		return fmt.Sprintf("%.2f GB", v/gb)
	case v >= mb:
		return fmt.Sprintf("%.1f MB", v/mb)
	case v >= kb:
		return fmt.Sprintf("%.0f KB", v/kb)
	default:
		return fmt.Sprintf("%d B", n)
	}
}

// SanitizeFilename produces a clean, cross-platform filename stem from a media title.
func SanitizeFilename(title string) string {
	title = strings.TrimSpace(title)
	if title == "" {
		return "media"
	}
	var b strings.Builder
	lastSpace := false
	for _, r := range title {
		if unicode.IsControl(r) || strings.ContainsRune(`<>:"/\|?*`, r) {
			if !lastSpace && b.Len() > 0 {
				b.WriteByte(' ')
				lastSpace = true
			}
			continue
		}
		if unicode.IsSpace(r) {
			if !lastSpace && b.Len() > 0 {
				b.WriteByte(' ')
				lastSpace = true
			}
			continue
		}
		b.WriteRune(r)
		lastSpace = false
	}
	out := strings.Trim(b.String(), " .")
	if out == "" {
		return "media"
	}
	// Cap length to avoid filesystem path limits.
	runes := []rune(out)
	if len(runes) > 160 {
		out = strings.TrimSpace(string(runes[:160]))
	}
	return filepath.Base(out)
}

// writeTempCookiesFile converts either a Netscape cookies.txt payload or a raw HTTP
// "Cookie" header ("a=b; c=d") into a temporary Netscape cookies.txt file for yt-dlp.
func writeTempCookiesFile(host, rawCookies string) (string, error) {
	rawCookies = strings.TrimSpace(rawCookies)
	if rawCookies == "" {
		return "", nil
	}
	var content string
	if strings.HasPrefix(rawCookies, "# Netscape HTTP Cookie File") || strings.Contains(rawCookies, "\t") {
		content = rawCookies
	} else {
		domain := host
		if domain != "" && !strings.HasPrefix(domain, ".") {
			domain = "." + domain
		}
		var b strings.Builder
		b.WriteString("# Netscape HTTP Cookie File\n")
		for _, pair := range strings.Split(rawCookies, ";") {
			pair = strings.TrimSpace(pair)
			if pair == "" {
				continue
			}
			eq := strings.IndexByte(pair, '=')
			if eq <= 0 {
				continue
			}
			name := strings.TrimSpace(pair[:eq])
			val := strings.TrimSpace(pair[eq+1:])
			if name == "" {
				continue
			}
			fmt.Fprintf(&b, "%s\tTRUE\t/\tTRUE\t0\t%s\t%s\n", domain, name, val)
		}
		content = b.String()
	}

	f, err := os.CreateTemp("", "gdl-cookies-*.txt")
	if err != nil {
		return "", err
	}
	if err := f.Chmod(0o600); err != nil {
		_ = f.Close()
		_ = os.Remove(f.Name())
		return "", err
	}
	if _, err := f.WriteString(content); err != nil {
		_ = f.Close()
		_ = os.Remove(f.Name())
		return "", err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(f.Name())
		return "", err
	}
	return f.Name(), nil
}
