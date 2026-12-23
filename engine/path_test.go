package engine

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestExpandPathAndContentDispositionSanitization(t *testing.T) {
	home, err := os.UserHomeDir()
	if err != nil {
		t.Skip("no home dir")
	}
	if got := ExpandPath("~"); got != home {
		t.Fatalf("ExpandPath(~) = %q, want %q", got, home)
	}
	if got := ExpandPath("~/Downloads/a.bin"); got != filepath.Join(home, "Downloads", "a.bin") {
		t.Fatalf("ExpandPath(~/...) = %q", got)
	}
	if got := ExpandPath("/abs/path"); got != "/abs/path" {
		t.Fatalf("ExpandPath(/abs/path) = %q", got)
	}
	if got := ExpandPath("rel/dir"); got != "rel/dir" {
		t.Fatalf("ExpandPath(rel/dir) = %q", got)
	}
	if got := ExpandPath(""); got != "" {
		t.Fatalf("ExpandPath('') = %q", got)
	}

	cases := []struct {
		header string
		want   string
	}{
		{`attachment; filename="..\..\evil.txt"`, "evil.txt"},
		{`attachment; filename="/etc/passwd"`, "passwd"},
		{`attachment; filename=".."`, ""},
		{`attachment; filename="."`, ""},
		{`attachment; filename="sub/dir/report.pdf"`, "report.pdf"},
		{`attachment; filename="normal.iso"`, "normal.iso"},
	}
	for _, tc := range cases {
		if got := filenameFromContentDisposition(tc.header, true); got != tc.want {
			t.Errorf("filenameFromContentDisposition(%q) = %q, want %q", tc.header, got, tc.want)
		}
	}
}

func TestExecuteNoOverwriteNoAutoRenameReturnsErrExist(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("new-content"))
	}))
	defer srv.Close()

	dir := t.TempDir()
	target := filepath.Join(dir, "exists.bin")
	if err := os.WriteFile(target, []byte("original-content"), 0o644); err != nil {
		t.Fatal(err)
	}

	_, err := Execute(context.Background(), JobConfig{
		URIs:           []string{srv.URL + "/exists.bin"},
		Dir:            dir,
		Out:            "exists.bin",
		Continue:       false,
		AllowOverwrite: false,
		AutoFileRename: false,
	})
	if !errors.Is(err, os.ErrExist) {
		t.Fatalf("expected os.ErrExist, got %v", err)
	}
	got, _ := os.ReadFile(target)
	if string(got) != "original-content" {
		t.Fatalf("existing file was modified: %q", string(got))
	}
}

func TestSingleStreamAbortTruncatesPreallocatedNonRangeFile(t *testing.T) {
	const totalLen = 2 * 1024 * 1024
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Deliberately omit Accept-Ranges and send 200 OK.
		w.Header().Set("Content-Length", "2097152")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(make([]byte, 4096))
		if fl, ok := w.(http.Flusher); ok {
			fl.Flush()
		}
		<-r.Context().Done()
	}))
	defer srv.Close()

	dir := t.TempDir()
	outPath := filepath.Join(dir, "noranges.bin")
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Millisecond)
	defer cancel()

	_, err := Execute(ctx, JobConfig{
		URIs:           []string{srv.URL + "/noranges.bin"},
		Dir:            dir,
		Out:            "noranges.bin",
		Split:          1,
		FileAllocation: "trunc",
	})
	if err == nil {
		t.Fatal("expected context canceled error")
	}
	fi, statErr := os.Stat(outPath)
	if statErr != nil {
		t.Fatalf("stat outPath: %v", statErr)
	}
	if fi.Size() >= totalLen {
		t.Fatalf("expected preallocated non-range file truncated to bytes written, got size=%d", fi.Size())
	}
}
