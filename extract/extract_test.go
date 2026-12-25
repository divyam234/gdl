package extract

import (
	"archive/tar"
	stdzip "archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/klauspost/compress/zstd"
	"github.com/ulikunitz/xz"
	yekazip "github.com/yeka/zip"
)

func createTestZip(t *testing.T, path string, files map[string]string) {
	t.Helper()
	f, err := os.Create(path)
	if err != nil {
		t.Fatalf("create zip: %v", err)
	}
	defer f.Close()
	zw := stdzip.NewWriter(f)
	for name, body := range files {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatalf("zip entry %s: %v", name, err)
		}
		if _, err := w.Write([]byte(body)); err != nil {
			t.Fatalf("write zip entry %s: %v", name, err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("close zip: %v", err)
	}
}

func createEncryptedZip(t *testing.T, path, password string, files map[string]string) {
	t.Helper()
	f, err := os.Create(path)
	if err != nil {
		t.Fatalf("create encrypted zip: %v", err)
	}
	defer f.Close()
	zw := yekazip.NewWriter(f)
	for name, body := range files {
		w, err := zw.Encrypt(name, password, yekazip.AES256Encryption)
		if err != nil {
			t.Fatalf("encrypt zip entry %s: %v", name, err)
		}
		if _, err := w.Write([]byte(body)); err != nil {
			t.Fatalf("write encrypted zip entry %s: %v", name, err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("close encrypted zip: %v", err)
	}
}

func buildTarBytes(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	for name, body := range files {
		hdr := &tar.Header{
			Name: name,
			Mode: 0o644,
			Size: int64(len(body)),
		}
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatalf("tar header %s: %v", name, err)
		}
		if _, err := tw.Write([]byte(body)); err != nil {
			t.Fatalf("tar body %s: %v", name, err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatalf("close tar: %v", err)
	}
	return buf.Bytes()
}

func TestDetectFormatAndSecondaryParts(t *testing.T) {
	cases := []struct {
		name      string
		wantFmt   Format
		secondary bool
	}{
		{"movie.zip", FormatZip, false},
		{"backup.tar.gz", FormatTarGz, false},
		{"backup.tgz", FormatTarGz, false},
		{"backup.tar.bz2", FormatTarBz2, false},
		{"backup.tar.xz", FormatTarXz, false},
		{"backup.tar.zst", FormatTarZst, false},
		{"game.7z", Format7z, false},
		{"release.part1.rar", FormatRar, false},
		{"release.part2.rar", FormatRar, true},
		{"release.r00", FormatUnknown, true},
		{"split.zip.001", FormatSplit, false},
		{"split.zip.002", FormatUnknown, true},
		{"data.csv.gz", FormatGz, false},
		{"backup.sql.zst", FormatZst, false},
		{"pack.tar.lz4", FormatTarLz4, false},
		{"pack.tar.br", FormatTarBr, false},
		{"video.mp4", FormatUnknown, false},
	}
	for _, tc := range cases {
		if got := DetectFormat(tc.name); got != tc.wantFmt {
			t.Errorf("DetectFormat(%q) = %q, want %q", tc.name, got, tc.wantFmt)
		}
		if got := IsSecondaryPart(tc.name); got != tc.secondary {
			t.Errorf("IsSecondaryPart(%q) = %v, want %v", tc.name, got, tc.secondary)
		}
	}
}

func TestExtractZipAndDeleteArchive(t *testing.T) {
	dir := t.TempDir()
	zipPath := filepath.Join(dir, "sample.zip")
	createTestZip(t, zipPath, map[string]string{
		"hello.txt":     "hello world",
		"sub/nested.md": "# nested",
	})

	svc := NewService()
	cfg := DefaultConfig()
	cfg.CreateSubdir = true
	cfg.DeleteArchive = true
	svc.SetConfig(cfg)

	res, err := svc.Extract(context.Background(), zipPath, Options{})
	if err != nil {
		t.Fatalf("Extract zip: %v", err)
	}
	if res.FilesExtracted != 2 || !res.DeletedArchive {
		t.Fatalf("unexpected result: %+v", res)
	}
	if _, err := os.Stat(zipPath); !os.IsNotExist(err) {
		t.Fatalf("expected original zip to be deleted")
	}
	got, err := os.ReadFile(filepath.Join(dir, "sample", "sub", "nested.md"))
	if err != nil || string(got) != "# nested" {
		t.Fatalf("unexpected extracted content: %q err=%v", string(got), err)
	}
}

func TestExtractEncryptedZipWithPasswordList(t *testing.T) {
	dir := t.TempDir()
	zipPath := filepath.Join(dir, "secret.zip")
	createEncryptedZip(t, zipPath, "hunter2", map[string]string{
		"flag.txt": "top-secret-payload",
	})

	svc := NewService()
	cfg := DefaultConfig()
	cfg.Passwords = []string{"wrongpass", "hunter2"}
	svc.SetConfig(cfg)

	res, err := svc.Extract(context.Background(), zipPath, Options{})
	if err != nil {
		t.Fatalf("Extract encrypted zip: %v", err)
	}
	if !res.PasswordUsed || res.FilesExtracted != 1 {
		t.Fatalf("expected PasswordUsed=true, FilesExtracted=1; got %+v", res)
	}
	got, err := os.ReadFile(filepath.Join(res.DestDir, "flag.txt"))
	if err != nil || string(got) != "top-secret-payload" {
		t.Fatalf("unexpected decrypted content: %q err=%v", string(got), err)
	}
}

func TestExtractZipSlipRejected(t *testing.T) {
	dir := t.TempDir()
	zipPath := filepath.Join(dir, "evil.zip")
	createTestZip(t, zipPath, map[string]string{
		"../../escape.txt": "pwned",
	})

	svc := NewService()
	if _, err := svc.Extract(context.Background(), zipPath, Options{}); err == nil {
		t.Fatalf("expected Zip-Slip path traversal to be rejected")
	}
}

func TestExtractTarFormats(t *testing.T) {
	tarRaw := buildTarBytes(t, map[string]string{"a.txt": "alpha", "dir/b.txt": "beta"})
	dir := t.TempDir()

	// .tar.gz
	gzPath := filepath.Join(dir, "pack.tar.gz")
	{
		var buf bytes.Buffer
		gw := gzip.NewWriter(&buf)
		_, _ = gw.Write(tarRaw)
		_ = gw.Close()
		_ = os.WriteFile(gzPath, buf.Bytes(), 0o644)
	}

	// .tar.xz
	xzPath := filepath.Join(dir, "pack2.tar.xz")
	{
		var buf bytes.Buffer
		xw, _ := xz.NewWriter(&buf)
		_, _ = xw.Write(tarRaw)
		_ = xw.Close()
		_ = os.WriteFile(xzPath, buf.Bytes(), 0o644)
	}

	// .tar.zst
	zstPath := filepath.Join(dir, "pack3.tar.zst")
	{
		var buf bytes.Buffer
		zw, _ := zstd.NewWriter(&buf)
		_, _ = zw.Write(tarRaw)
		_ = zw.Close()
		_ = os.WriteFile(zstPath, buf.Bytes(), 0o644)
	}

	svc := NewService()
	for _, p := range []string{gzPath, xzPath, zstPath} {
		res, err := svc.Extract(context.Background(), p, Options{})
		if err != nil {
			t.Fatalf("Extract(%s): %v", filepath.Base(p), err)
		}
		if res.FilesExtracted != 2 {
			t.Fatalf("Extract(%s) files=%d, want 2", filepath.Base(p), res.FilesExtracted)
		}
		got, err := os.ReadFile(filepath.Join(res.DestDir, "dir", "b.txt"))
		if err != nil || string(got) != "beta" {
			t.Fatalf("Extract(%s) content=%q err=%v", filepath.Base(p), string(got), err)
		}
	}
}

func TestExtractSplitChainedZip(t *testing.T) {
	dir := t.TempDir()
	rawZip := filepath.Join(dir, "orig.zip")
	createTestZip(t, rawZip, map[string]string{"part.txt": "reconstructed-from-split"})
	data, err := os.ReadFile(rawZip)
	if err != nil {
		t.Fatal(err)
	}
	_ = os.Remove(rawZip)

	mid := len(data) / 2
	part1 := filepath.Join(dir, "bundle.zip.001")
	part2 := filepath.Join(dir, "bundle.zip.002")
	_ = os.WriteFile(part1, data[:mid], 0o644)
	_ = os.WriteFile(part2, data[mid:], 0o644)

	svc := NewService()
	del := true
	res, err := svc.Extract(context.Background(), part1, Options{DeleteArchive: &del})
	if err != nil {
		t.Fatalf("Extract split zip: %v", err)
	}
	if res.FilesExtracted != 1 || !res.DeletedArchive {
		t.Fatalf("unexpected split extract result: %+v", res)
	}
	got, err := os.ReadFile(filepath.Join(res.DestDir, "part.txt"))
	if err != nil || string(got) != "reconstructed-from-split" {
		t.Fatalf("unexpected split content: %q err=%v", string(got), err)
	}
	if _, err := os.Stat(part1); !os.IsNotExist(err) {
		t.Fatalf("expected part1 deleted")
	}
	if _, err := os.Stat(part2); !os.IsNotExist(err) {
		t.Fatalf("expected part2 deleted")
	}
}

func TestOptionsRoundTrip(t *testing.T) {
	svc := NewService()
	svc.SetConfig(Config{
		Enabled:       true,
		CreateSubdir:  false,
		DeleteArchive: true,
		Overwrite:     true,
		Passwords:     []string{"pw1", "pw2", "pw1"},
	})
	m := svc.ToOptionsMap()

	svc2 := NewService()
	svc2.LoadFromOptions(m)
	got := svc2.Config()
	if !got.Enabled || got.CreateSubdir || !got.DeleteArchive || !got.Overwrite {
		t.Fatalf("unexpected round-trip config: %+v", got)
	}
	if len(got.Passwords) != 2 || got.Passwords[0] != "pw1" || got.Passwords[1] != "pw2" {
		t.Fatalf("unexpected passwords: %+v", got.Passwords)
	}
}

func TestExtractSingleFileDecompressors(t *testing.T) {
	dir := t.TempDir()
	payload := "col1,col2\n1,hello\n2,world\n"

	gzPath := filepath.Join(dir, "report.csv.gz")
	{
		var buf bytes.Buffer
		gw := gzip.NewWriter(&buf)
		_, _ = gw.Write([]byte(payload))
		_ = gw.Close()
		_ = os.WriteFile(gzPath, buf.Bytes(), 0o644)
	}

	zstPath := filepath.Join(dir, "dump.sql.zst")
	{
		var buf bytes.Buffer
		zw, _ := zstd.NewWriter(&buf)
		_, _ = zw.Write([]byte(payload))
		_ = zw.Close()
		_ = os.WriteFile(zstPath, buf.Bytes(), 0o644)
	}

	svc := NewService()
	for _, tc := range []struct {
		src     string
		wantOut string
	}{
		{gzPath, filepath.Join(dir, "report.csv")},
		{zstPath, filepath.Join(dir, "dump.sql")},
	} {
		res, err := svc.Extract(context.Background(), tc.src, Options{})
		if err != nil {
			t.Fatalf("Extract(%s): %v", filepath.Base(tc.src), err)
		}
		if res.FilesExtracted != 1 {
			t.Fatalf("Extract(%s) files=%d, want 1", filepath.Base(tc.src), res.FilesExtracted)
		}
		got, err := os.ReadFile(tc.wantOut)
		if err != nil || string(got) != payload {
			t.Fatalf("Extract(%s) content=%q err=%v", filepath.Base(tc.src), string(got), err)
		}
	}
}
