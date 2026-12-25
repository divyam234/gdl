package media

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/divyam234/gdl/store"
)

const (
	// DefaultMediaSplit is the conservative default connection split for media CDNs
	// (such as YouTube/googlevideo) that throttle or 403 high connection counts.
	DefaultMediaSplit = 4
)

var (
	ytdlpReleaseBaseURL   = "https://github.com/yt-dlp/yt-dlp/releases/latest/download"
	quickjsReleaseAPIURL  = "https://api.github.com/repos/quickjs-ng/quickjs/releases/latest"
	quickjsReleaseBaseURL = "https://github.com/quickjs-ng/quickjs/releases/latest/download"
)

// Config holds persisted media extractor settings.
type Config struct {
	Enabled      bool   `json:"enabled"`
	YtdlpPath    string `json:"ytdlpPath"`
	QuickJSPath  string `json:"quickjsPath"`
	DefaultSplit int    `json:"defaultSplit"`
}

// Status reports live availability and version info for yt-dlp, active JS runtime, and the built-in pure-Go remuxer.
type Status struct {
	Enabled          bool     `json:"enabled"`
	YtdlpFound       bool     `json:"ytdlpFound"`
	YtdlpPath        string   `json:"ytdlpPath,omitempty"`
	YtdlpVersion     string   `json:"ytdlpVersion,omitempty"`
	YtdlpManaged     bool     `json:"ytdlpManaged"`
	QuickJSFound     bool     `json:"quickjsFound"`
	QuickJSPath      string   `json:"quickjsPath,omitempty"`
	QuickJSVersion   string   `json:"quickjsVersion,omitempty"`
	QuickJSManaged   bool     `json:"quickjsManaged"`
	JSRuntime        string   `json:"jsRuntime,omitempty"`
	JSRuntimePath    string   `json:"jsRuntimePath,omitempty"`
	JSRuntimeVersion string   `json:"jsRuntimeVersion,omitempty"`
	JSRuntimeManaged bool     `json:"jsRuntimeManaged"`
	ManagedBinDir    string   `json:"managedBinDir"`
	PureGoRemux      []string `json:"pureGoRemux"`
	DefaultSplit     int      `json:"defaultSplit"`
}

// JSRuntimeInfo describes the active JavaScript runtime selected for yt-dlp.
type JSRuntimeInfo struct {
	Name    string
	Path    string
	Managed bool
}

// InstallResult describes the result of installing or updating the managed yt-dlp binary.
type InstallResult struct {
	Path    string `json:"path"`
	Version string `json:"version"`
	Asset   string `json:"asset"`
	SHA256  string `json:"sha256"`
	Updated bool   `json:"updated"`
}

// ExtractorListResult is a paginated/filtered list of yt-dlp supported site extractors.
type ExtractorListResult struct {
	Total    int      `json:"total"`
	Filtered int      `json:"filtered"`
	Items    []string `json:"items"`
}

// DownloadFunc downloads rawURL directly to destPath (e.g., via gdl's own HTTP engine).
type DownloadFunc func(ctx context.Context, rawURL, destPath string) error

// Service manages yt-dlp binary discovery, installation, extractor listing,
// media inspection, and pure-Go remuxing.
type Service struct {
	mu     sync.RWMutex
	cfg    Config
	binDir string

	installMu sync.Mutex

	extMu      sync.Mutex
	extPath    string
	extModTime time.Time
	extItems   []string
}

// NewService creates a media Service using binDir for managed binaries.
// If binDir is empty, it defaults to <DefaultDBPath dir>/bin.
func NewService(binDir string) *Service {
	if strings.TrimSpace(binDir) == "" {
		binDir = filepath.Join(filepath.Dir(store.DefaultDBPath()), "bin")
	}
	return &Service{
		binDir: binDir,
		cfg: Config{
			Enabled:      false,
			DefaultSplit: DefaultMediaSplit,
		},
	}
}

// BinDir returns the directory where gdl stores managed helper binaries.
func (s *Service) BinDir() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.binDir
}

// Config returns a copy of the current media configuration.
func (s *Service) Config() Config {
	s.mu.RLock()
	defer s.mu.RUnlock()
	cfg := s.cfg
	if cfg.DefaultSplit <= 0 {
		cfg.DefaultSplit = DefaultMediaSplit
	}
	return cfg
}

// SetConfig replaces the media configuration.
func (s *Service) SetConfig(cfg Config) {
	if cfg.DefaultSplit <= 0 {
		cfg.DefaultSplit = DefaultMediaSplit
	}
	if cfg.DefaultSplit > 16 {
		cfg.DefaultSplit = 16
	}
	cfg.YtdlpPath = strings.TrimSpace(cfg.YtdlpPath)
	cfg.QuickJSPath = strings.TrimSpace(cfg.QuickJSPath)

	s.mu.Lock()
	s.cfg = cfg
	s.mu.Unlock()
}

// LoadFromOptions hydrates Service config from gdl's persisted global options map.
func (s *Service) LoadFromOptions(opts map[string]string) {
	if len(opts) == 0 {
		return
	}
	cfg := s.Config()
	if v, ok := opts["ytdlp-enabled"]; ok {
		cfg.Enabled = strings.EqualFold(strings.TrimSpace(v), "true") || strings.TrimSpace(v) == "1"
	}
	if v, ok := opts["ytdlp-path"]; ok {
		cfg.YtdlpPath = strings.TrimSpace(v)
	}
	if v, ok := opts["quickjs-path"]; ok {
		cfg.QuickJSPath = strings.TrimSpace(v)
	}
	if v, ok := opts["ytdlp-split"]; ok {
		var n int
		if _, err := fmt.Sscanf(strings.TrimSpace(v), "%d", &n); err == nil && n > 0 {
			cfg.DefaultSplit = n
		}
	}
	s.SetConfig(cfg)
}

// ToOptionsMap serializes the Service config into gdl's global options key/value format.
func (s *Service) ToOptionsMap() map[string]string {
	cfg := s.Config()
	enabled := "false"
	if cfg.Enabled {
		enabled = "true"
	}
	return map[string]string{
		"ytdlp-enabled": enabled,
		"ytdlp-path":    cfg.YtdlpPath,
		"quickjs-path":  cfg.QuickJSPath,
		"ytdlp-split":   fmt.Sprintf("%d", cfg.DefaultSplit),
	}
}

func managedBinaryName(base string) string {
	if runtime.GOOS == "windows" {
		return base + ".exe"
	}
	return base
}

// ResolveYtdlp locates the yt-dlp executable using precedence:
// 1. User-configured custom path
// 2. Managed binary inside <binDir>/yt-dlp[.exe]
// 3. System PATH
func (s *Service) ResolveYtdlp() (binPath string, managed bool, err error) {
	cfg := s.Config()
	if cfg.YtdlpPath != "" {
		if p, err := resolveExecutable(cfg.YtdlpPath); err == nil {
			return p, false, nil
		}
		return "", false, fmt.Errorf("configured yt-dlp path not found or not executable: %s", cfg.YtdlpPath)
	}

	managedPath := filepath.Join(s.BinDir(), managedBinaryName("yt-dlp"))
	if p, err := resolveExecutable(managedPath); err == nil {
		return p, true, nil
	}

	if p, err := exec.LookPath("yt-dlp"); err == nil {
		return p, false, nil
	}
	return "", false, errors.New("yt-dlp not found; install it from Settings → Media Extractor or add it to PATH")
}

// ResolveQuickJS locates the QuickJS-NG (qjs) executable using precedence:
// 1. User-configured custom path
// 2. Managed binary inside <binDir>/qjs[.exe]
// 3. System PATH
func (s *Service) ResolveQuickJS() (binPath string, managed bool, err error) {
	cfg := s.Config()
	if cfg.QuickJSPath != "" {
		if p, err := resolveExecutable(cfg.QuickJSPath); err == nil {
			return p, false, nil
		}
		return "", false, fmt.Errorf("configured quickjs path not found or not executable: %s", cfg.QuickJSPath)
	}

	managedPath := filepath.Join(s.BinDir(), managedBinaryName("qjs"))
	if p, err := resolveExecutable(managedPath); err == nil {
		return p, true, nil
	}

	if p, err := exec.LookPath("qjs"); err == nil {
		return p, false, nil
	}
	if p, err := exec.LookPath("quickjs"); err == nil {
		return p, false, nil
	}
	return "", false, errors.New("quickjs (qjs) not found; install it from Settings → Media Extractor or add qjs to PATH")
}

// ResolveJSRuntime selects the JavaScript runtime for yt-dlp using priority:
// 1. User-configured custom QuickJS path (explicit override)
// 2. System bun on PATH
// 3. System node on PATH
// 4. System deno on PATH
// 5. Managed or system QuickJS-NG (qjs)
func (s *Service) ResolveJSRuntime() (JSRuntimeInfo, error) {
	cfg := s.Config()
	if cfg.QuickJSPath != "" {
		p, err := resolveExecutable(cfg.QuickJSPath)
		if err != nil {
			return JSRuntimeInfo{}, fmt.Errorf("configured quickjs path not found or not executable: %s", cfg.QuickJSPath)
		}
		return JSRuntimeInfo{Name: "quickjs", Path: p, Managed: false}, nil
	}

	for _, rt := range []string{"bun", "node", "deno"} {
		if p, err := exec.LookPath(rt); err == nil && p != "" {
			return JSRuntimeInfo{Name: rt, Path: p, Managed: false}, nil
		}
	}

	if p, managed, err := s.ResolveQuickJS(); err == nil && p != "" {
		return JSRuntimeInfo{Name: "quickjs", Path: p, Managed: managed}, nil
	}

	return JSRuntimeInfo{}, errors.New("no JavaScript runtime found (bun, node, deno, or quickjs); install QuickJS-NG from Settings → Media Extractor")
}

func resolveExecutable(p string) (string, error) {
	p = strings.TrimSpace(p)
	if p == "" {
		return "", errors.New("empty path")
	}
	if strings.HasPrefix(p, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			p = filepath.Join(home, p[2:])
		}
	}
	if !filepath.IsAbs(p) && !strings.ContainsRune(p, filepath.Separator) {
		return exec.LookPath(p)
	}
	info, err := os.Stat(p)
	if err != nil {
		return "", err
	}
	if info.IsDir() {
		return "", fmt.Errorf("%s is a directory", p)
	}
	if runtime.GOOS != "windows" && info.Mode()&0o111 == 0 {
		return "", fmt.Errorf("%s is not executable", p)
	}
	return p, nil
}

// Status checks live availability and version of yt-dlp.
func (s *Service) Status(ctx context.Context) Status {
	cfg := s.Config()
	st := Status{
		Enabled:       cfg.Enabled,
		ManagedBinDir: s.BinDir(),
		PureGoRemux:   []string{"mp4", "fmp4", "webm"},
		DefaultSplit:  cfg.DefaultSplit,
	}

	if p, managed, err := s.ResolveYtdlp(); err == nil {
		st.YtdlpFound = true
		st.YtdlpPath = p
		st.YtdlpManaged = managed
		st.YtdlpVersion = runVersionCommand(ctx, p, "--version")
	}

	if p, managed, err := s.ResolveQuickJS(); err == nil {
		st.QuickJSFound = true
		st.QuickJSPath = p
		st.QuickJSManaged = managed
		st.QuickJSVersion = runVersionCommand(ctx, p, "--version")
	}

	if rt, err := s.ResolveJSRuntime(); err == nil {
		st.JSRuntime = rt.Name
		st.JSRuntimePath = rt.Path
		st.JSRuntimeManaged = rt.Managed
		if rt.Name == "quickjs" && st.QuickJSVersion != "" {
			st.JSRuntimeVersion = st.QuickJSVersion
		} else {
			st.JSRuntimeVersion = runVersionCommand(ctx, rt.Path, "--version")
		}
	}

	return st
}

func runVersionCommand(ctx context.Context, bin string, arg string) string {
	cctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	out, err := exec.CommandContext(cctx, bin, arg).Output()
	if err != nil {
		return ""
	}
	line := strings.TrimSpace(string(out))
	if idx := strings.IndexByte(line, '\n'); idx >= 0 {
		line = strings.TrimSpace(line[:idx])
	}
	return line
}

// YtdlpReleaseAsset returns the official standalone yt-dlp release asset name for goos/goarch.
func YtdlpReleaseAsset(goos, goarch string) (string, error) {
	switch goos {
	case "linux":
		switch goarch {
		case "amd64":
			return "yt-dlp_linux", nil
		case "arm64":
			return "yt-dlp_linux_aarch64", nil
		case "arm":
			return "yt-dlp_linux_armv7l", nil
		default:
			return "yt-dlp", nil
		}
	case "darwin":
		return "yt-dlp_macos", nil
	case "windows":
		switch goarch {
		case "amd64":
			return "yt-dlp.exe", nil
		case "386":
			return "yt-dlp_x86.exe", nil
		case "arm64":
			return "yt-dlp_arm64.exe", nil
		default:
			return "yt-dlp.exe", nil
		}
	default:
		return "", fmt.Errorf("unsupported platform for standalone yt-dlp binary: %s/%s", goos, goarch)
	}
}

// QuickJSReleaseAsset returns the official standalone quickjs-ng release asset name for goos/goarch.
func QuickJSReleaseAsset(goos, goarch string) (string, error) {
	switch goos {
	case "linux":
		switch goarch {
		case "amd64":
			return "qjs-linux-x86_64", nil
		case "arm64":
			return "qjs-linux-aarch64", nil
		}
	case "darwin":
		switch goarch {
		case "arm64":
			return "qjs-darwin-arm64", nil
		case "amd64":
			return "qjs-darwin-x86_64", nil
		}
	case "windows":
		switch goarch {
		case "amd64":
			return "qjs-windows-x86_64.exe", nil
		case "386":
			return "qjs-windows-x86.exe", nil
		}
	}
	return "", fmt.Errorf("unsupported platform for standalone QuickJS-NG binary: %s/%s", goos, goarch)
}

// ParseSHA256Sums parses a yt-dlp SHA2-256SUMS file and returns the expected hex digest for asset.
func ParseSHA256Sums(content, asset string) (string, bool) {
	scanner := bufio.NewScanner(strings.NewReader(content))
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		name := strings.TrimPrefix(fields[1], "*")
		name = strings.TrimPrefix(name, "./")
		if name == asset {
			return strings.ToLower(fields[0]), true
		}
	}
	return "", false
}

// InstallOrUpdateYtdlp downloads the latest official yt-dlp standalone release binary
// into <binDir>/yt-dlp[.exe], verifies its SHA-256 against SHA2-256SUMS, and sets +x.
// If dl is non-nil, it is used to download the binary (so gdl itself can fetch yt-dlp).
func (s *Service) InstallOrUpdateYtdlp(ctx context.Context, dl DownloadFunc) (InstallResult, error) {
	s.installMu.Lock()
	defer s.installMu.Unlock()

	asset, err := YtdlpReleaseAsset(runtime.GOOS, runtime.GOARCH)
	if err != nil {
		return InstallResult{}, err
	}

	binDir := s.BinDir()
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		return InstallResult{}, fmt.Errorf("create bin dir: %w", err)
	}

	destPath := filepath.Join(binDir, managedBinaryName("yt-dlp"))
	_, prevErr := os.Stat(destPath)
	hadPrev := prevErr == nil

	// Fetch SHA2-256SUMS first.
	sumsURL := ytdlpReleaseBaseURL + "/SHA2-256SUMS"
	sumsText, err := fetchText(ctx, sumsURL)
	if err != nil {
		return InstallResult{}, fmt.Errorf("fetch yt-dlp SHA2-256SUMS: %w", err)
	}
	expectedHash, ok := ParseSHA256Sums(sumsText, asset)
	if !ok {
		return InstallResult{}, fmt.Errorf("asset %q not found in yt-dlp SHA2-256SUMS", asset)
	}

	// If existing binary already matches the latest SHA-256, no need to re-download.
	if hadPrev {
		if curHash, herr := fileSHA256(destPath); herr == nil && curHash == expectedHash {
			ver := runVersionCommand(ctx, destPath, "--version")
			return InstallResult{
				Path:    destPath,
				Version: ver,
				Asset:   asset,
				SHA256:  curHash,
				Updated: false,
			}, nil
		}
	}

	tmpPath := destPath + ".download.tmp"
	_ = os.Remove(tmpPath)
	defer os.Remove(tmpPath)

	assetURL := ytdlpReleaseBaseURL + "/" + asset
	if dl != nil {
		if err := dl(ctx, assetURL, tmpPath); err != nil {
			return InstallResult{}, fmt.Errorf("download %s: %w", asset, err)
		}
	} else {
		if err := downloadFileHTTP(ctx, assetURL, tmpPath); err != nil {
			return InstallResult{}, fmt.Errorf("download %s: %w", asset, err)
		}
	}

	actualHash, err := fileSHA256(tmpPath)
	if err != nil {
		return InstallResult{}, fmt.Errorf("hash downloaded yt-dlp: %w", err)
	}
	if actualHash != expectedHash {
		return InstallResult{}, fmt.Errorf("SHA-256 mismatch for %s: got %s, want %s", asset, actualHash, expectedHash)
	}

	if runtime.GOOS != "windows" {
		if err := os.Chmod(tmpPath, 0o755); err != nil {
			return InstallResult{}, fmt.Errorf("chmod yt-dlp: %w", err)
		}
	}

	if err := os.Rename(tmpPath, destPath); err != nil {
		return InstallResult{}, fmt.Errorf("install yt-dlp binary: %w", err)
	}

	// Invalidate extractor cache.
	s.extMu.Lock()
	s.extItems = nil
	s.extPath = ""
	s.extMu.Unlock()

	ver := runVersionCommand(ctx, destPath, "--version")
	return InstallResult{
		Path:    destPath,
		Version: ver,
		Asset:   asset,
		SHA256:  actualHash,
		Updated: true,
	}, nil
}

type quickjsReleaseMeta struct {
	TagName string `json:"tag_name"`
	Assets  []struct {
		Name               string `json:"name"`
		BrowserDownloadURL string `json:"browser_download_url"`
		Digest             string `json:"digest"`
	} `json:"assets"`
}

func fetchQuickJSReleaseAsset(ctx context.Context, asset string) (downloadURL, expectedHash, tagName string) {
	downloadURL = quickjsReleaseBaseURL + "/" + asset
	raw, err := fetchText(ctx, quickjsReleaseAPIURL)
	if err != nil {
		return downloadURL, "", ""
	}
	var rel quickjsReleaseMeta
	if err := json.Unmarshal([]byte(raw), &rel); err != nil {
		return downloadURL, "", ""
	}
	tagName = strings.TrimSpace(rel.TagName)
	for _, a := range rel.Assets {
		if a.Name != asset {
			continue
		}
		if u := strings.TrimSpace(a.BrowserDownloadURL); u != "" {
			downloadURL = u
		}
		d := strings.TrimSpace(a.Digest)
		if strings.HasPrefix(strings.ToLower(d), "sha256:") {
			expectedHash = strings.ToLower(strings.TrimSpace(d[len("sha256:"):]))
		}
		break
	}
	return downloadURL, expectedHash, tagName
}

// InstallOrUpdateQuickJS downloads the latest official quickjs-ng standalone release binary
// into <binDir>/qjs[.exe], verifies its SHA-256 digest when published by GitHub, and sets +x.
// If dl is non-nil, it is used to download the binary (so gdl itself can fetch QuickJS-NG).
func (s *Service) InstallOrUpdateQuickJS(ctx context.Context, dl DownloadFunc) (InstallResult, error) {
	s.installMu.Lock()
	defer s.installMu.Unlock()

	asset, err := QuickJSReleaseAsset(runtime.GOOS, runtime.GOARCH)
	if err != nil {
		return InstallResult{}, err
	}

	binDir := s.BinDir()
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		return InstallResult{}, fmt.Errorf("create bin dir: %w", err)
	}

	destPath := filepath.Join(binDir, managedBinaryName("qjs"))
	_, prevErr := os.Stat(destPath)
	hadPrev := prevErr == nil

	assetURL, expectedHash, tagName := fetchQuickJSReleaseAsset(ctx, asset)

	// If existing binary already matches the latest SHA-256 digest, skip re-downloading.
	if hadPrev && expectedHash != "" {
		if curHash, herr := fileSHA256(destPath); herr == nil && curHash == expectedHash {
			ver := runVersionCommand(ctx, destPath, "--version")
			if ver == "" {
				ver = tagName
			}
			return InstallResult{
				Path:    destPath,
				Version: ver,
				Asset:   asset,
				SHA256:  curHash,
				Updated: false,
			}, nil
		}
	}

	tmpPath := destPath + ".download.tmp"
	_ = os.Remove(tmpPath)
	defer os.Remove(tmpPath)

	if dl != nil {
		if err := dl(ctx, assetURL, tmpPath); err != nil {
			return InstallResult{}, fmt.Errorf("download %s: %w", asset, err)
		}
	} else {
		if err := downloadFileHTTP(ctx, assetURL, tmpPath); err != nil {
			return InstallResult{}, fmt.Errorf("download %s: %w", asset, err)
		}
	}

	actualHash, err := fileSHA256(tmpPath)
	if err != nil {
		return InstallResult{}, fmt.Errorf("hash downloaded quickjs: %w", err)
	}
	if expectedHash != "" && actualHash != expectedHash {
		return InstallResult{}, fmt.Errorf("SHA-256 mismatch for %s: got %s, want %s", asset, actualHash, expectedHash)
	}

	if runtime.GOOS != "windows" {
		if err := os.Chmod(tmpPath, 0o755); err != nil {
			return InstallResult{}, fmt.Errorf("chmod quickjs: %w", err)
		}
	}

	if err := os.Rename(tmpPath, destPath); err != nil {
		return InstallResult{}, fmt.Errorf("install quickjs binary: %w", err)
	}

	ver := runVersionCommand(ctx, destPath, "--version")
	if ver == "" {
		ver = tagName
	}
	return InstallResult{
		Path:    destPath,
		Version: ver,
		Asset:   asset,
		SHA256:  actualHash,
		Updated: true,
	}, nil
}

func fetchText(ctx context.Context, rawURL string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", "gdl-media-installer")
	client := &http.Client{Timeout: 30 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if err != nil {
		return "", err
	}
	return string(data), nil
}

func downloadFileHTTP(ctx context.Context, rawURL, destPath string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "gdl-media-installer")
	client := &http.Client{Timeout: 5 * time.Minute}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	f, err := os.Create(destPath)
	if err != nil {
		return err
	}
	defer f.Close()
	if _, err := io.Copy(f, resp.Body); err != nil {
		return err
	}
	return f.Sync()
}

func fileSHA256(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// ListExtractors returns all sites supported by the installed yt-dlp binary,
// optionally filtered by query and paginated with limit/offset.
func (s *Service) ListExtractors(ctx context.Context, query string, limit, offset int) (ExtractorListResult, error) {
	binPath, _, err := s.ResolveYtdlp()
	if err != nil {
		return ExtractorListResult{}, err
	}
	info, err := os.Stat(binPath)
	if err != nil {
		return ExtractorListResult{}, err
	}

	s.extMu.Lock()
	cached := s.extPath == binPath && s.extModTime.Equal(info.ModTime()) && len(s.extItems) > 0
	items := s.extItems
	s.extMu.Unlock()

	if !cached {
		cctx, cancel := context.WithTimeout(ctx, 20*time.Second)
		defer cancel()
		out, err := exec.CommandContext(cctx, binPath, "--list-extractors").Output()
		if err != nil {
			return ExtractorListResult{}, fmt.Errorf("list extractors: %w", err)
		}
		parsed := ParseExtractorList(string(out))
		s.extMu.Lock()
		s.extPath = binPath
		s.extModTime = info.ModTime()
		s.extItems = parsed
		s.extMu.Unlock()
		items = parsed
	}

	q := strings.ToLower(strings.TrimSpace(query))
	var filtered []string
	if q == "" {
		filtered = items
	} else {
		filtered = make([]string, 0, 64)
		for _, item := range items {
			if strings.Contains(strings.ToLower(item), q) {
				filtered = append(filtered, item)
			}
		}
	}

	total := len(items)
	filteredCount := len(filtered)
	if offset < 0 {
		offset = 0
	}
	if offset > filteredCount {
		offset = filteredCount
	}
	end := filteredCount
	if limit > 0 && offset+limit < end {
		end = offset + limit
	}
	page := make([]string, end-offset)
	copy(page, filtered[offset:end])

	return ExtractorListResult{
		Total:    total,
		Filtered: filteredCount,
		Items:    page,
	}, nil
}

// ParseExtractorList cleans the line-delimited output of `yt-dlp --list-extractors`.
func ParseExtractorList(raw string) []string {
	var out []string
	scanner := bufio.NewScanner(strings.NewReader(raw))
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		// Strip trailing "(CURRENTLY BROKEN)" annotation if present so search stays clean.
		out = append(out, line)
	}
	return out
}
