package compat

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/divyam234/gdl/engine"
)

type fakeNetErr struct{ timeout bool }

func (e fakeNetErr) Error() string   { return "fake net err" }
func (e fakeNetErr) Timeout() bool   { return e.timeout }
func (e fakeNetErr) Temporary() bool { return false }

func TestExitCodeAllMappings(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want int
	}{
		{"nil", nil, ExitOK},
		{"torrent", engine.ErrTorrentUnsupported, ExitOptionError},
		{"deadline", context.DeadlineExceeded, ExitTimeout},
		{"canceled", context.Canceled, ExitUnfinished},
		{"http 404", &engine.HTTPStatusError{StatusCode: 404}, ExitNotFound},
		{"http 401", &engine.HTTPStatusError{StatusCode: 401}, ExitHTTPAuth},
		{"http 403", &engine.HTTPStatusError{StatusCode: 403}, ExitHTTPAuth},
		{"http 407", &engine.HTTPStatusError{StatusCode: 407}, ExitHTTPAuth},
		{"http 500", &engine.HTTPStatusError{StatusCode: 500}, ExitHTTPResponse},
		{"dns", &net.DNSError{Err: "no such host"}, ExitNameResolution},
		{"net timeout", fakeNetErr{timeout: true}, ExitTimeout},
		{"net error", fakeNetErr{timeout: false}, ExitNetwork},
		{"enospc", fmt.Errorf("write: %w", syscall.ENOSPC), ExitNoDiskSpace},
		{"file exists", fmt.Errorf("open: %w", os.ErrExist), ExitFileExists},
		{"checksum", errors.New("checksum mismatch (sha-256)"), ExitChecksumFailed},
		{"lowest speed", errors.New("aborted: lowest-speed-limit exceeded"), ExitLowestSpeed},
		{"unknown option", errors.New("unknown option: --foo"), ExitOptionError},
		{"invalid", errors.New("invalid size value"), ExitOptionError},
		{"generic", errors.New("something unexpected"), ExitUnknown},
	}
	for _, tc := range cases {
		if got := ExitCode(tc.err); got != tc.want {
			t.Errorf("ExitCode(%s) = %d, want %d", tc.name, got, tc.want)
		}
	}
}

func TestParseArgsEdgeCases(t *testing.T) {
	t.Run("short flags attached equals and separate plus double-dash", func(t *testing.T) {
		p, err := ParseArgs([]string{"-x4", "-s=6", "-k", "2M", "-q", "--", "https://example.com/-file.bin"})
		if err != nil {
			t.Fatalf("ParseArgs error: %v", err)
		}
		if p.Config.MaxConnPerServer != 4 || p.Config.Split != 6 || p.Config.MinSplitSize != 2<<20 || !p.Quiet {
			t.Fatalf("unexpected parsed config: %+v", p.Config)
		}
		if len(p.Requests) != 1 || p.Requests[0].URIs[0] != "https://example.com/-file.bin" {
			t.Fatalf("unexpected requests: %+v", p.Requests)
		}
	})

	t.Run("ignore-torrent-options skips BT flags with and without values", func(t *testing.T) {
		p, err := ParseArgs([]string{
			"--ignore-torrent-options",
			"--seed-time=0",
			"--bt-max-peers", "50",
			"--enable-dht=false",
			"https://example.com/ok.bin",
		})
		if err != nil {
			t.Fatalf("ParseArgs with --ignore-torrent-options error: %v", err)
		}
		if len(p.Requests) != 1 || p.Requests[0].URIs[0] != "https://example.com/ok.bin" {
			t.Fatalf("requests = %+v", p.Requests)
		}
	})

	t.Run("conf-path loading and CLI override and missing conf", func(t *testing.T) {
		dir := t.TempDir()
		confPath := filepath.Join(dir, "aria2.conf")
		conf := `# comment
split=12
dir=/tmp/from-conf
seed-time=0
continue=true
`
		if err := os.WriteFile(confPath, []byte(conf), 0o644); err != nil {
			t.Fatal(err)
		}
		p, err := ParseArgs([]string{"--conf-path=" + confPath, "-s", "4", "https://example.com/a.bin"})
		if err != nil {
			t.Fatalf("ParseArgs conf error: %v", err)
		}
		if p.Config.Split != 4 {
			t.Fatalf("CLI override failed: Split=%d, want 4", p.Config.Split)
		}
		if p.Config.Dir != "/tmp/from-conf" || !p.Config.Continue {
			t.Fatalf("conf values not applied: Dir=%q Continue=%v", p.Config.Dir, p.Config.Continue)
		}

		if _, err := ParseArgs([]string{"--conf-path=" + filepath.Join(dir, "nope.conf")}); err == nil {
			t.Fatal("expected error for missing conf-path")
		}
	})

	t.Run("input-file with mirrors indented options comments and parameterized URIs", func(t *testing.T) {
		dir := t.TempDir()
		inFile := filepath.Join(dir, "urls.txt")
		body := `# comment line
https://m1.example/a.bin	https://m2.example/a.bin
  out=custom-a.bin
  split=4
  max-download-limit=500K
  header=X-Test: 1
  continue=true

https://cdn.example/part-{1,2}.bin
  dir=/tmp/parts
`
		if err := os.WriteFile(inFile, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		p, err := ParseArgs([]string{"-P", "-i", inFile})
		if err != nil {
			t.Fatalf("ParseArgs -i error: %v", err)
		}
		if len(p.Requests) != 2 {
			t.Fatalf("expected 2 requests (1 mirror pair + 1 expanded line), got %d", len(p.Requests))
		}
		if len(p.Requests[0].URIs) != 2 || p.Requests[0].Out != "custom-a.bin" || p.Requests[0].Split != 4 || p.Requests[0].RateLimit != 500*1024 {
			t.Fatalf("req[0] = %+v", p.Requests[0])
		}
		if len(p.Requests[1].URIs) != 2 || p.Requests[1].URIs[0] != "https://cdn.example/part-1.bin" || p.Requests[1].URIs[1] != "https://cdn.example/part-2.bin" {
			t.Fatalf("parameterized req[1] = %+v", p.Requests[1].URIs)
		}

		// Magnet inside input file is natively accepted
		magIn := filepath.Join(dir, "mag.txt")
		_ = os.WriteFile(magIn, []byte("magnet:?xt=urn:btih:0123456789abcdef0123456789abcdef01234567\n  select-file=1,2\n"), 0o644)
		mp, err := ParseArgs([]string{"-i", magIn})
		if err != nil {
			t.Fatalf("expected magnet in -i to succeed, got %v", err)
		}
		if len(mp.Requests) != 1 || mp.Requests[0].SelectFile != "1,2" {
			t.Fatalf("unexpected magnet input request: %+v", mp.Requests)
		}
	})

	t.Run("metalink -M loading", func(t *testing.T) {
		dir := t.TempDir()
		mlPath := filepath.Join(dir, "dl.meta4")
		ml := `<?xml version="1.0"?><metalink xmlns="urn:ietf:params:xml:ns:metalink"><file name="pkg.tar"><url priority="1">https://a.example/pkg.tar</url><url priority="2">https://b.example/pkg.tar</url></file></metalink>`
		_ = os.WriteFile(mlPath, []byte(ml), 0o644)
		p, err := ParseArgs([]string{"-M", mlPath})
		if err != nil {
			t.Fatalf("ParseArgs -M error: %v", err)
		}
		if len(p.Requests) != 1 || p.Requests[0].Out != "pkg.tar" || len(p.Requests[0].URIs) != 2 {
			t.Fatalf("metalink req = %+v", p.Requests)
		}
	})

	t.Run("parameterized ranges with step and zero-padding plus force-sequential and HTTP2 batch", func(t *testing.T) {
		p, err := ParseArgs([]string{"-P", "-Z", "https://example.com/img-[01-20:2].jpg"})
		if err != nil {
			t.Fatalf("ParseArgs -P -Z error: %v", err)
		}
		if len(p.Requests) != 10 {
			t.Fatalf("expected 10 expanded URLs, got %d", len(p.Requests))
		}
		if p.Requests[0].URIs[0] != "https://example.com/img-01.jpg" || p.Requests[9].URIs[0] != "https://example.com/img-19.jpg" {
			t.Fatalf("first=%q last=%q", p.Requests[0].URIs[0], p.Requests[9].URIs[0])
		}
		if !p.Config.UseHTTP2Batch {
			t.Fatal("expected UseHTTP2Batch=true when >=10 requests")
		}
		if !p.ForceSequential {
			t.Fatalf("-Z should set ForceSequential=true")
		}
	})

	t.Run("TLS socket buffer alloc limit and error cases", func(t *testing.T) {
		p, err := ParseArgs([]string{
			"--min-tls-version=TLSv1.3",
			"--socket-recv-buffer-size=2M",
			"--no-file-allocation-limit=10M",
			"--retry-on-400=true",
			"--retry-on-403=true",
			"--retry-on-406=true",
			"--retry-on-unknown=true",
			"--use-head=true",
			"https://example.com/f",
		})
		if err != nil {
			t.Fatalf("ParseArgs extended flags error: %v", err)
		}
		if p.Config.MinTLSVersion != "TLSv1.3" || p.Config.SocketRecvBufSize != 2<<20 || p.Config.NoFileAllocationLimit != 10<<20 || !p.Config.UseHead {
			t.Fatalf("extended flags mismatch: %+v", p.Config)
		}

		badCases := [][]string{
			{"--totally-unknown-flag"},
			{"-!"},
			{"-o"},                   // missing value
			{"--split=notanumber"},   // invalid int
			{"--min-split-size=abc"}, // invalid size
			{"--rpc-listen-port=0"},  // invalid port
			{"--seed-ratio=-1"},       // invalid seed-ratio
		}
		for _, args := range badCases {
			if _, err := ParseArgs(args); err == nil {
				t.Errorf("ParseArgs(%v) expected error, got nil", args)
			}
		}
	})

	t.Run("size parser units", func(t *testing.T) {
		for _, tc := range []struct {
			in   string
			want int64
		}{
			{"0", 0},
			{"512", 512},
			{"10K", 10 << 10},
			{"5M", 5 << 20},
			{"1G", 1 << 30},
		} {
			got, err := ParseSize(tc.in)
			if err != nil || got != tc.want {
				t.Errorf("ParseSize(%q) = (%d, %v), want %d", tc.in, got, err, tc.want)
			}
		}
		if _, err := ParseSize("-5M"); err == nil || !strings.Contains(err.Error(), "invalid") {
			t.Errorf("ParseSize(-5M) expected error, got %v", err)
		}
	})
}
