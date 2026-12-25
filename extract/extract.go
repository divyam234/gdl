package extract

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/mholt/archives"
	yekazip "github.com/yeka/zip"
)

// Format identifies a supported archive, compressed file, or split-file format.
type Format string

const (
	FormatUnknown Format = ""
	FormatZip     Format = "zip"
	FormatTar     Format = "tar"
	FormatTarGz   Format = "tar.gz"
	FormatTarBz2  Format = "tar.bz2"
	FormatTarXz   Format = "tar.xz"
	FormatTarZst  Format = "tar.zst"
	FormatTarLz4  Format = "tar.lz4"
	FormatTarBr   Format = "tar.br"
	Format7z      Format = "7z"
	FormatRar     Format = "rar"
	FormatGz      Format = "gz"
	FormatBz2     Format = "bz2"
	FormatXz      Format = "xz"
	FormatZst     Format = "zst"
	FormatLz4     Format = "lz4"
	FormatBr      Format = "br"
	FormatSplit   Format = "split"
)

// Config controls automatic and manual archive extraction behavior.
type Config struct {
	Enabled       bool     `json:"enabled"`
	CreateSubdir  bool     `json:"createSubdir"`
	DeleteArchive bool     `json:"deleteArchive"`
	Overwrite     bool     `json:"overwrite"`
	Passwords     []string `json:"passwords"`
}

// DefaultConfig returns sensible defaults for archive extraction.
func DefaultConfig() Config {
	return Config{
		Enabled:       false,
		CreateSubdir:  true,
		DeleteArchive: false,
		Overwrite:     false,
		Passwords:     []string{},
	}
}

// Options overrides Config fields for a single Extract call.
type Options struct {
	DestDir       string
	CreateSubdir  *bool
	DeleteArchive *bool
	Overwrite     *bool
	Password      string
}

// Result summarizes a completed extraction operation.
type Result struct {
	ArchivePath    string   `json:"archivePath"`
	Format         string   `json:"format"`
	DestDir        string   `json:"destDir"`
	FilesExtracted int      `json:"filesExtracted"`
	TotalBytes     int64    `json:"totalBytes"`
	ArchiveParts   []string `json:"archiveParts"`
	DeletedArchive bool     `json:"deletedArchive"`
	PasswordUsed   bool     `json:"passwordUsed"`
	DurationMs     int64    `json:"durationMs"`
}

// Service manages archive extraction config and execution.
type Service struct {
	mu  sync.RWMutex
	cfg Config
}

// NewService creates a new extraction service with default config.
func NewService() *Service {
	return &Service{cfg: DefaultConfig()}
}

// Config returns a copy of the current extraction config.
func (s *Service) Config() Config {
	s.mu.RLock()
	defer s.mu.RUnlock()
	cp := s.cfg
	cp.Passwords = append([]string(nil), s.cfg.Passwords...)
	return cp
}

// SetConfig replaces the active extraction config.
func (s *Service) SetConfig(cfg Config) {
	s.mu.Lock()
	defer s.mu.Unlock()
	seen := make(map[string]struct{}, len(cfg.Passwords))
	clean := make([]string, 0, len(cfg.Passwords))
	for _, pw := range cfg.Passwords {
		if pw == "" {
			continue
		}
		if _, ok := seen[pw]; ok {
			continue
		}
		seen[pw] = struct{}{}
		clean = append(clean, pw)
	}
	cfg.Passwords = clean
	s.cfg = cfg
}

// LoadFromOptions restores extraction config from gdl's persisted global options map.
func (s *Service) LoadFromOptions(opts map[string]string) {
	if len(opts) == 0 {
		return
	}
	cfg := s.Config()
	if v, ok := opts["extract-enabled"]; ok {
		cfg.Enabled = strings.EqualFold(strings.TrimSpace(v), "true")
	}
	if v, ok := opts["extract-create-subdir"]; ok {
		cfg.CreateSubdir = strings.EqualFold(strings.TrimSpace(v), "true")
	}
	if v, ok := opts["extract-delete-archive"]; ok {
		cfg.DeleteArchive = strings.EqualFold(strings.TrimSpace(v), "true")
	}
	if v, ok := opts["extract-overwrite"]; ok {
		cfg.Overwrite = strings.EqualFold(strings.TrimSpace(v), "true")
	}
	if v, ok := opts["extract-passwords"]; ok && strings.TrimSpace(v) != "" {
		var pws []string
		if err := json.Unmarshal([]byte(v), &pws); err == nil {
			cfg.Passwords = pws
		}
	}
	s.SetConfig(cfg)
}

// ToOptionsMap serializes extraction config into gdl's global options key/value format.
func (s *Service) ToOptionsMap() map[string]string {
	cfg := s.Config()
	boolStr := func(b bool) string {
		if b {
			return "true"
		}
		return "false"
	}
	pwJSON, _ := json.Marshal(cfg.Passwords)
	return map[string]string{
		"extract-enabled":        boolStr(cfg.Enabled),
		"extract-create-subdir":  boolStr(cfg.CreateSubdir),
		"extract-delete-archive": boolStr(cfg.DeleteArchive),
		"extract-overwrite":      boolStr(cfg.Overwrite),
		"extract-passwords":      string(pwJSON),
	}
}

var (
	partRarRe   = regexp.MustCompile(`(?i)\.part(\d+)\.rar$`)
	oldRarVolRe = regexp.MustCompile(`(?i)\.r(\d{2,3})$`)
	splitNumRe  = regexp.MustCompile(`\.(\d{3})$`)
)

// DetectFormat determines the archive or compressed-file format from a filename or path.
func DetectFormat(path string) Format {
	lower := strings.ToLower(strings.TrimSpace(path))
	switch {
	case strings.HasSuffix(lower, ".tar.gz"), strings.HasSuffix(lower, ".tgz"):
		return FormatTarGz
	case strings.HasSuffix(lower, ".tar.bz2"), strings.HasSuffix(lower, ".tbz2"), strings.HasSuffix(lower, ".tbz"):
		return FormatTarBz2
	case strings.HasSuffix(lower, ".tar.xz"), strings.HasSuffix(lower, ".txz"):
		return FormatTarXz
	case strings.HasSuffix(lower, ".tar.zst"), strings.HasSuffix(lower, ".tzst"):
		return FormatTarZst
	case strings.HasSuffix(lower, ".tar.lz4"), strings.HasSuffix(lower, ".tlz4"):
		return FormatTarLz4
	case strings.HasSuffix(lower, ".tar.br"), strings.HasSuffix(lower, ".tbr"):
		return FormatTarBr
	case strings.HasSuffix(lower, ".tar"):
		return FormatTar
	case strings.HasSuffix(lower, ".zip"):
		return FormatZip
	case strings.HasSuffix(lower, ".7z"):
		return Format7z
	case strings.HasSuffix(lower, ".rar"):
		return FormatRar
	case strings.HasSuffix(lower, ".gz"):
		return FormatGz
	case strings.HasSuffix(lower, ".bz2"):
		return FormatBz2
	case strings.HasSuffix(lower, ".xz"):
		return FormatXz
	case strings.HasSuffix(lower, ".zst"):
		return FormatZst
	case strings.HasSuffix(lower, ".lz4"):
		return FormatLz4
	case strings.HasSuffix(lower, ".br"):
		return FormatBr
	case strings.HasSuffix(lower, ".001"):
		return FormatSplit
	default:
		return FormatUnknown
	}
}

func isSingleFileDecompress(format Format) bool {
	switch format {
	case FormatGz, FormatBz2, FormatXz, FormatZst, FormatLz4, FormatBr:
		return true
	default:
		return false
	}
}

func supportsPassword(format Format) bool {
	switch format {
	case FormatZip, Format7z, FormatRar:
		return true
	default:
		return false
	}
}

// IsSupported reports whether path is a supported extractable archive (primary volume).
func IsSupported(path string) bool {
	if IsSecondaryPart(path) {
		return false
	}
	return DetectFormat(path) != FormatUnknown
}

// IsSecondaryPart returns true for non-primary multi-part archive volumes
// (e.g. foo.part2.rar, foo.r00, foo.002) so auto-extract only runs once on part 1.
func IsSecondaryPart(path string) bool {
	if m := partRarRe.FindStringSubmatch(path); m != nil {
		n, err := strconv.Atoi(m[1])
		return err == nil && n > 1
	}
	if oldRarVolRe.MatchString(path) {
		return true
	}
	if m := splitNumRe.FindStringSubmatch(path); m != nil {
		n, err := strconv.Atoi(m[1])
		return err == nil && n > 1
	}
	return false
}

// archiveBaseName strips archive or compression extensions to produce a clean subfolder or output filename.
func archiveBaseName(path string) string {
	base := filepath.Base(path)
	lower := strings.ToLower(base)
	for _, suf := range []string{".tar.gz", ".tar.bz2", ".tar.xz", ".tar.zst", ".tar.lz4", ".tar.br"} {
		if strings.HasSuffix(lower, suf) {
			return base[:len(base)-len(suf)]
		}
	}
	if m := partRarRe.FindStringIndex(base); m != nil {
		return base[:m[0]]
	}
	if strings.HasSuffix(lower, ".001") {
		return base[:len(base)-4]
	}
	ext := filepath.Ext(base)
	if ext != "" && len(base) > len(ext) {
		return base[:len(base)-len(ext)]
	}
	return base
}

// SafeJoin joins destDir and entryName while rejecting path traversal (Zip-Slip).
func SafeJoin(destDir, entryName string) (string, error) {
	cleaned := strings.ReplaceAll(entryName, "\\", "/")
	cleaned = strings.TrimLeft(cleaned, "/")
	if cleaned == "" {
		return "", errors.New("empty archive entry path")
	}
	rel := filepath.Clean(filepath.FromSlash(cleaned))
	if rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return "", fmt.Errorf("unsafe archive entry path: %q", entryName)
	}
	absDest, err := filepath.Abs(destDir)
	if err != nil {
		return "", err
	}
	target := filepath.Join(absDest, rel)
	if target != absDest && !strings.HasPrefix(target, absDest+string(filepath.Separator)) {
		return "", fmt.Errorf("archive entry escapes destination: %q", entryName)
	}
	return target, nil
}

// Extract unpacks archivePath using github.com/mholt/archives (with yeka/zip fallback
// for AES-256/ZipCrypto encrypted zips), trying saved passwords if needed.
func (s *Service) Extract(ctx context.Context, archivePath string, opts Options) (Result, error) {
	started := time.Now()
	format := DetectFormat(archivePath)
	if format == FormatUnknown {
		return Result{}, fmt.Errorf("unsupported archive format: %s", filepath.Base(archivePath))
	}
	if IsSecondaryPart(archivePath) {
		return Result{}, fmt.Errorf("skipping secondary multi-part volume: %s", filepath.Base(archivePath))
	}
	if _, err := os.Stat(archivePath); err != nil {
		return Result{}, fmt.Errorf("archive not found: %w", err)
	}

	cfg := s.Config()
	createSubdir := cfg.CreateSubdir
	if opts.CreateSubdir != nil {
		createSubdir = *opts.CreateSubdir
	}
	deleteArchive := cfg.DeleteArchive
	if opts.DeleteArchive != nil {
		deleteArchive = *opts.DeleteArchive
	}
	overwrite := cfg.Overwrite
	if opts.Overwrite != nil {
		overwrite = *opts.Overwrite
	}

	destDir := strings.TrimSpace(opts.DestDir)
	if destDir == "" {
		destDir = filepath.Dir(archivePath)
	}
	if createSubdir && format != FormatSplit && !isSingleFileDecompress(format) {
		destDir = filepath.Join(destDir, archiveBaseName(archivePath))
	}

	// Build candidate password list: "" (no password), per-call override, then saved passwords.
	passwords := []string{""}
	if opts.Password != "" {
		passwords = append(passwords, opts.Password)
	}
	for _, pw := range cfg.Passwords {
		if pw != "" && pw != opts.Password {
			passwords = append(passwords, pw)
		}
	}

	if format == FormatSplit {
		return s.extractSplit(ctx, archivePath, destDir, createSubdir, deleteArchive, overwrite, opts.Password, started)
	}

	if err := os.MkdirAll(destDir, 0o755); err != nil {
		return Result{}, fmt.Errorf("create extract dir: %w", err)
	}

	parts := discoverArchiveParts(archivePath, format)
	var (
		filesExtracted int
		totalBytes     int64
		passwordUsed   bool
		lastErr        error
	)

	for _, pw := range passwords {
		if err := ctx.Err(); err != nil {
			return Result{}, err
		}
		var err error
		if format == FormatZip && isEncryptedZip(archivePath) {
			filesExtracted, totalBytes, err = extractEncryptedZip(ctx, archivePath, destDir, pw, overwrite)
		} else {
			filesExtracted, totalBytes, err = extractWithArchives(ctx, archivePath, destDir, format, pw, overwrite)
		}
		if err == nil {
			passwordUsed = pw != ""
			lastErr = nil
			break
		}
		lastErr = err
		if !supportsPassword(format) {
			break
		}
	}
	if lastErr != nil {
		return Result{}, lastErr
	}

	deleted := false
	if deleteArchive {
		for _, p := range parts {
			_ = os.Remove(p)
		}
		deleted = true
	}

	return Result{
		ArchivePath:    archivePath,
		Format:         string(format),
		DestDir:        destDir,
		FilesExtracted: filesExtracted,
		TotalBytes:     totalBytes,
		ArchiveParts:   parts,
		DeletedArchive: deleted,
		PasswordUsed:   passwordUsed,
		DurationMs:     time.Since(started).Milliseconds(),
	}, nil
}

func extractWithArchives(
	ctx context.Context,
	archivePath, destDir string,
	format Format,
	password string,
	overwrite bool,
) (int, int64, error) {
	f, err := os.Open(archivePath)
	if err != nil {
		return 0, 0, fmt.Errorf("open archive: %w", err)
	}
	defer f.Close()

	identified, _, err := archives.Identify(ctx, filepath.Base(archivePath), f)
	if err != nil {
		return 0, 0, fmt.Errorf("identify archive %s: %w", filepath.Base(archivePath), err)
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return 0, 0, fmt.Errorf("seek archive: %w", err)
	}

	// Inject password and multi-volume filesystem hooks for 7z and RAR.
	switch format {
	case Format7z:
		identified = archives.SevenZip{Password: password}
	case FormatRar:
		identified = archives.Rar{
			Password: password,
			Name:     filepath.Base(archivePath),
			FS:       os.DirFS(filepath.Dir(archivePath)),
		}
	}

	if ex, ok := identified.(archives.Extractor); ok {
		var files int
		var total int64
		err := ex.Extract(ctx, f, func(ctx context.Context, info archives.FileInfo) error {
			if err := ctx.Err(); err != nil {
				return err
			}
			target, err := SafeJoin(destDir, info.NameInArchive)
			if err != nil {
				return err
			}
			if info.IsDir() {
				return os.MkdirAll(target, 0o755)
			}
			// Skip symlinks and hard links for safety.
			if info.LinkTarget != "" || info.Mode()&os.ModeSymlink != 0 {
				return nil
			}
			rc, err := info.Open()
			if err != nil {
				return fmt.Errorf("open archive entry %s: %w", info.NameInArchive, err)
			}
			n, werr := writeExtractedFile(target, rc, info.Mode(), overwrite)
			_ = rc.Close()
			if werr != nil {
				return fmt.Errorf("extract entry %s: %w", info.NameInArchive, werr)
			}
			files++
			total += n
			return nil
		})
		return files, total, err
	}

	if decomp, ok := identified.(archives.Decompressor); ok {
		rc, err := decomp.OpenReader(f)
		if err != nil {
			return 0, 0, fmt.Errorf("open decompressor: %w", err)
		}
		defer rc.Close()

		outName := archiveBaseName(archivePath)
		target, err := SafeJoin(destDir, outName)
		if err != nil {
			return 0, 0, err
		}
		n, err := writeExtractedFile(target, rc, 0o644, overwrite)
		if err != nil {
			return 0, 0, fmt.Errorf("decompress %s: %w", filepath.Base(archivePath), err)
		}
		return 1, n, nil
	}

	return 0, 0, fmt.Errorf("unsupported archive handler for %s", filepath.Base(archivePath))
}

func isEncryptedZip(archivePath string) bool {
	yr, err := yekazip.OpenReader(archivePath)
	if err != nil {
		return false
	}
	defer yr.Close()
	for _, f := range yr.File {
		if f.IsEncrypted() {
			return true
		}
	}
	return false
}

func extractEncryptedZip(ctx context.Context, archivePath, destDir, password string, overwrite bool) (int, int64, error) {
	if password == "" {
		return 0, 0, errors.New("zip archive is password-protected")
	}
	yr, err := yekazip.OpenReader(archivePath)
	if err != nil {
		return 0, 0, fmt.Errorf("open encrypted zip: %w", err)
	}
	defer yr.Close()

	var files int
	var total int64
	for _, f := range yr.File {
		if err := ctx.Err(); err != nil {
			return files, total, err
		}
		target, err := SafeJoin(destDir, f.Name)
		if err != nil {
			return files, total, err
		}
		if f.FileInfo().IsDir() {
			if err := os.MkdirAll(target, 0o755); err != nil {
				return files, total, err
			}
			continue
		}
		if f.Mode()&os.ModeSymlink != 0 {
			continue
		}
		if f.IsEncrypted() {
			f.SetPassword(password)
		}
		rc, err := f.Open()
		if err != nil {
			return files, total, fmt.Errorf("open encrypted zip entry %s: %w", f.Name, err)
		}
		n, err := writeExtractedFile(target, rc, f.Mode(), overwrite)
		rc.Close()
		if err != nil {
			return files, total, fmt.Errorf("extract zip entry %s: %w", f.Name, err)
		}
		files++
		total += n
	}
	return files, total, nil
}

func (s *Service) extractSplit(
	ctx context.Context,
	firstPart, destDir string,
	createSubdir, deleteArchive, overwrite bool,
	password string,
	started time.Time,
) (Result, error) {
	parts := discoverSplitParts(firstPart)
	if len(parts) == 0 {
		return Result{}, fmt.Errorf("no split parts found for %s", firstPart)
	}
	if err := os.MkdirAll(destDir, 0o755); err != nil {
		return Result{}, err
	}
	joinedName := archiveBaseName(firstPart)
	joinedPath := filepath.Join(destDir, joinedName)
	if !overwrite {
		if _, err := os.Stat(joinedPath); err == nil {
			return Result{}, fmt.Errorf("destination file already exists: %s", joinedPath)
		}
	}

	out, err := os.Create(joinedPath)
	if err != nil {
		return Result{}, fmt.Errorf("create joined file: %w", err)
	}
	var total int64
	for _, part := range parts {
		if err := ctx.Err(); err != nil {
			out.Close()
			_ = os.Remove(joinedPath)
			return Result{}, err
		}
		in, err := os.Open(part)
		if err != nil {
			out.Close()
			_ = os.Remove(joinedPath)
			return Result{}, fmt.Errorf("open split part %s: %w", filepath.Base(part), err)
		}
		n, cerr := io.Copy(out, in)
		in.Close()
		if cerr != nil {
			out.Close()
			_ = os.Remove(joinedPath)
			return Result{}, fmt.Errorf("copy split part %s: %w", filepath.Base(part), cerr)
		}
		total += n
	}
	if err := out.Close(); err != nil {
		return Result{}, err
	}

	// If the joined file is itself a supported archive (e.g. archive.zip.001 -> archive.zip), extract it too.
	if nestedFmt := DetectFormat(joinedPath); nestedFmt != FormatUnknown && nestedFmt != FormatSplit {
		nestedDel := true
		nestedRes, err := s.Extract(ctx, joinedPath, Options{
			DestDir:       destDir,
			CreateSubdir:  &createSubdir,
			DeleteArchive: &nestedDel,
			Overwrite:     &overwrite,
			Password:      password,
		})
		if err != nil {
			return Result{}, err
		}
		deleted := false
		if deleteArchive {
			for _, p := range parts {
				_ = os.Remove(p)
			}
			deleted = true
		}
		nestedRes.ArchivePath = firstPart
		nestedRes.ArchiveParts = parts
		nestedRes.DeletedArchive = deleted
		nestedRes.DurationMs = time.Since(started).Milliseconds()
		return nestedRes, nil
	}

	deleted := false
	if deleteArchive {
		for _, p := range parts {
			_ = os.Remove(p)
		}
		deleted = true
	}
	return Result{
		ArchivePath:    firstPart,
		Format:         string(FormatSplit),
		DestDir:        destDir,
		FilesExtracted: 1,
		TotalBytes:     total,
		ArchiveParts:   parts,
		DeletedArchive: deleted,
		DurationMs:     time.Since(started).Milliseconds(),
	}, nil
}

func discoverSplitParts(firstPart string) []string {
	prefix := firstPart[:len(firstPart)-4]
	var parts []string
	for i := 1; i < 1000; i++ {
		cand := fmt.Sprintf("%s.%03d", prefix, i)
		if _, err := os.Stat(cand); err != nil {
			break
		}
		parts = append(parts, cand)
	}
	return parts
}

func discoverArchiveParts(archivePath string, format Format) []string {
	if format != FormatRar {
		return []string{archivePath}
	}
	// Modern .part1.rar / .part01.rar naming
	if m := partRarRe.FindStringSubmatchIndex(archivePath); m != nil {
		prefix := archivePath[:m[0]]
		width := m[3] - m[2]
		var parts []string
		for i := 1; i < 1000; i++ {
			cand := fmt.Sprintf("%s.part%0*d.rar", prefix, width, i)
			if _, err := os.Stat(cand); err != nil {
				break
			}
			parts = append(parts, cand)
		}
		if len(parts) > 0 {
			return parts
		}
	}
	// Classic .rar + .r00, .r01, ...
	parts := []string{archivePath}
	stem := archivePath[:len(archivePath)-len(filepath.Ext(archivePath))]
	for i := 0; i < 1000; i++ {
		cand := fmt.Sprintf("%s.r%02d", stem, i)
		if _, err := os.Stat(cand); err != nil {
			break
		}
		parts = append(parts, cand)
	}
	return parts
}

func writeExtractedFile(target string, r io.Reader, mode os.FileMode, overwrite bool) (int64, error) {
	if !overwrite {
		if _, err := os.Stat(target); err == nil {
			return 0, nil
		}
	}
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return 0, err
	}
	if mode == 0 {
		mode = 0o644
	}
	f, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode.Perm())
	if err != nil {
		return 0, err
	}
	n, err := io.Copy(f, r)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		_ = os.Remove(target)
		return 0, err
	}
	return n, nil
}
