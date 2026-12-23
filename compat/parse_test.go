package compat_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/divyam234/gdl/compat"
)

func TestParseAria2cFlagsAndRejectTorrents(t *testing.T) {
	parsed, err := compat.ParseArgs([]string{
		"--no-conf",
		"-d", "/tmp/out",
		"-o", "file.bin",
		"-x16",
		"-s", "16",
		"-k", "512K",
		"-c",
		"--file-allocation=falloc",
		"--max-overall-download-limit=50M",
		"--header=X-Test: 123",
		"https://example.com/a.bin",
		"https://mirror.example.com/a.bin",
	})
	if err != nil {
		t.Fatalf("ParseArgs failed: %v", err)
	}
	if parsed.Config.Dir != "/tmp/out" || parsed.Config.Split != 16 || parsed.Config.MaxConnPerServer != 16 {
		t.Fatalf("unexpected config: %+v", parsed.Config)
	}
	if parsed.Config.MinSplitSize != 512<<10 {
		t.Fatalf("unexpected min-split-size: %d", parsed.Config.MinSplitSize)
	}
	if len(parsed.Requests) != 1 || len(parsed.Requests[0].URIs) != 2 || parsed.Requests[0].Out != "file.bin" {
		t.Fatalf("unexpected requests: %+v", parsed.Requests)
	}

	// Torrent flags are natively supported.
	btParsed, err := compat.ParseArgs([]string{"--no-conf", "--bt-max-peers=50", "--seed-ratio=1.5", "--select-file=1,3-5", "magnet:?xt=urn:btih:0123456789abcdef0123456789abcdef01234567"})
	if err != nil {
		t.Fatalf("expected BT flags to parse, got %v", err)
	}
	if btParsed.Config.BTMaxPeers != 50 || btParsed.Config.SeedRatio != 1.5 || len(btParsed.Requests) != 1 || btParsed.Requests[0].SelectFile != "1,3-5" {
		t.Fatalf("unexpected BT parsed state: cfg=%+v reqs=%+v", btParsed.Config, btParsed.Requests)
	}
}

func TestParameterizedURIAndInputFile(t *testing.T) {
	got := compat.ExpandParameterizedURI("https://host{1,2}.example.com/part-[01-03].bin")
	if len(got) != 6 || got[0] != "https://host1.example.com/part-01.bin" || got[5] != "https://host2.example.com/part-03.bin" {
		t.Fatalf("unexpected expansion: %v", got)
	}

	tmp := filepath.Join(t.TempDir(), "urls.txt")
	content := "# comment\nhttps://a.example.com/1\thttps://b.example.com/1\n  out=one.bin\n  split=4\nhttps://a.example.com/2\n  out=two.bin\n"
	if err := os.WriteFile(tmp, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	reqs, err := compat.ParseInputFile(tmp, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(reqs) != 2 || len(reqs[0].URIs) != 2 || reqs[0].Out != "one.bin" || reqs[0].Split != 4 || reqs[1].Out != "two.bin" {
		t.Fatalf("unexpected input file reqs: %+v", reqs)
	}
}

func TestFullAria2cCompatAuditOptions(t *testing.T) {
	parsed, err := compat.ParseArgs([]string{
		"--no-conf",
		"--min-tls-version=TLSv1.3",
		"--socket-recv-buffer-size=2M",
		"--no-file-allocation-limit=5M",
		"--all-proxy=http://127.0.0.1:8080",
		"--all-proxy-user=alice",
		"--all-proxy-passwd=secret",
		"--http-proxy=http://127.0.0.1:8081",
		"--http-proxy-user=huser",
		"--http-proxy-passwd=hpass",
		"--https-proxy=http://127.0.0.1:8082",
		"--https-proxy-user=suser",
		"--https-proxy-passwd=spass",
		"--retry-on-400=true",
		"--retry-on-403",
		"--retry-on-406=true",
		"--retry-on-unknown=true",
		"--use-head=true",
		"--gid=0123456789abcdef",
		"--pause=true",
		"--stderr=true",
		"--rpc-user=rpcu",
		"--rpc-passwd=rpcp",
		"--enable-color=false",
		"--optimize-concurrent-downloads=true",
		"--follow-metalink=mem",
		"--server-stat-timeout=86400",
		"https://example.com/file.bin",
	})
	if err != nil {
		t.Fatalf("ParseArgs failed: %v", err)
	}
	if parsed.Config.MinTLSVersion != "TLSv1.3" ||
		parsed.Config.SocketRecvBufSize != 2<<20 ||
		parsed.Config.NoFileAllocationLimit != 5<<20 ||
		parsed.Config.AllProxyUser != "alice" ||
		parsed.Config.AllProxyPasswd != "secret" ||
		!parsed.Config.RetryOn400 || !parsed.Config.RetryOn403 || !parsed.Config.RetryOn406 || !parsed.Config.RetryOnUnknown ||
		!parsed.Config.UseHead || !parsed.Stderr ||
		parsed.RPC.User != "rpcu" || parsed.RPC.Password != "rpcp" ||
		parsed.Requests[0].GID != "0123456789abcdef" || !parsed.Requests[0].Paused {
		t.Fatalf("unexpected parsed options: cfg=%+v rpc=%+v req=%+v", parsed.Config, parsed.RPC, parsed.Requests[0])
	}

	// Ensure --on-bt-download-complete is accepted as a BitTorrent option.
	if _, err := compat.ParseArgs([]string{"--no-conf", "--on-bt-download-complete=/bin/true", "https://example.com/a"}); err != nil {
		t.Fatalf("expected --on-bt-download-complete to be accepted, got %v", err)
	}
}
