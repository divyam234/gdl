package main

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/divyam234/gdl"
	"github.com/divyam234/gdl/compat"
)

func TestCLIBasicFlagsAndErrors(t *testing.T) {
	if code := run([]string{"-v"}); code != compat.ExitOK {
		t.Fatalf("-v exit = %d", code)
	}
	if code := run([]string{"-h"}); code != compat.ExitOK {
		t.Fatalf("-h exit = %d", code)
	}
	if code := run(nil); code != compat.ExitOptionError {
		t.Fatalf("no args exit = %d, want %d", code, compat.ExitOptionError)
	}
	if code := run([]string{"--no-such-option"}); code != compat.ExitOptionError {
		t.Fatalf("unknown flag exit = %d", code)
	}
	if code := run([]string{"magnet:?xt=urn:btih:deadbeef"}); code == compat.ExitOK {
		t.Fatalf("malformed magnet exit = %d, want non-zero", code)
	}
}

func TestCLISingleBatchMetalinkHooksAndRPC(t *testing.T) {
	payload := []byte("cli-end-to-end-payload-1234567890")
	sum := sha256.Sum256(payload)
	hexSum := hex.EncodeToString(sum[:])

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/a.bin", "/b.bin":
			_, _ = w.Write(payload)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	t.Run("single download with checksum hook and stderr", func(t *testing.T) {
		dir := t.TempDir()
		hookMarker := filepath.Join(dir, "hook.txt")
		hookScript := filepath.Join(dir, "hook.sh")
		_ = os.WriteFile(hookScript, []byte("#!/bin/sh\necho \"$1|$3\" > "+hookMarker+"\n"), 0o755)

		code := run([]string{
			"-d", dir,
			"-o", "a.bin",
			"--checksum=sha-256=" + hexSum,
			"--stderr=true",
			"--on-download-complete=" + hookScript,
			srv.URL + "/a.bin",
		})
		if code != compat.ExitOK {
			t.Fatalf("single download exit = %d", code)
		}
		got, err := os.ReadFile(filepath.Join(dir, "a.bin"))
		if err != nil || string(got) != string(payload) {
			t.Fatalf("downloaded file mismatch: %v", err)
		}
		if _, err := os.Stat(hookMarker); err != nil {
			t.Fatalf("on-download-complete hook did not run: %v", err)
		}
	})

	t.Run("single download checksum failure saves session", func(t *testing.T) {
		dir := t.TempDir()
		sess := filepath.Join(dir, "failed.sess")
		code := run([]string{
			"-q",
			"-d", dir,
			"-o", "bad.bin",
			"--checksum=sha-256=" + strings.Repeat("0", 64),
			"--save-session=" + sess,
			srv.URL + "/a.bin",
		})
		if code != compat.ExitChecksumFailed {
			t.Fatalf("checksum fail exit = %d, want %d", code, compat.ExitChecksumFailed)
		}
		b, err := os.ReadFile(sess)
		if err != nil || !strings.Contains(string(b), "/a.bin") {
			t.Fatalf("save-session failed: %q %v", string(b), err)
		}
	})

	t.Run("multi-file batch via -i and metalink via -M", func(t *testing.T) {
		dir := t.TempDir()
		inFile := filepath.Join(dir, "batch.txt")
		_ = os.WriteFile(inFile, []byte(srv.URL+"/a.bin\n"+srv.URL+"/b.bin\n"), 0o644)
		sess := filepath.Join(dir, "batch.sess")
		code := run([]string{"-q", "-d", dir, "-i", inFile, "--save-session=" + sess})
		if code != compat.ExitOK {
			t.Fatalf("batch exit = %d", code)
		}

		mlPath := filepath.Join(dir, "f.meta4")
		ml := fmt.Sprintf(`<?xml version="1.0"?><metalink xmlns="urn:ietf:params:xml:ns:metalink"><file name="m.bin"><url priority="1">%s/a.bin</url></file></metalink>`, srv.URL)
		_ = os.WriteFile(mlPath, []byte(ml), 0o644)
		if code := run([]string{"-q", "-d", dir, "-M", mlPath}); code != compat.ExitOK {
			t.Fatalf("metalink exit = %d", code)
		}
	})

	t.Run("RPC mode startup and aria2.shutdown", func(t *testing.T) {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		port := ln.Addr().(*net.TCPAddr).Port
		_ = ln.Close()

		done := make(chan int, 1)
		go func() {
			done <- run([]string{
				"-q",
				"--enable-rpc=true",
				fmt.Sprintf("--rpc-listen-port=%d", port),
				"--rpc-secret=cli-sec",
			})
		}()

		rpcURL := fmt.Sprintf("http://127.0.0.1:%d/jsonrpc", port)
		var resp *http.Response
		for i := 0; i < 120; i++ {
			resp, err = http.Post(rpcURL, "application/json", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"aria2.shutdown","params":["token:cli-sec"]}`))
			if err == nil {
				resp.Body.Close()
				break
			}
			time.Sleep(25 * time.Millisecond)
		}
		if err != nil {
			t.Fatalf("failed to reach CLI RPC server: %v", err)
		}

		select {
		case code := <-done:
			if code != compat.ExitOK {
				t.Fatalf("RPC shutdown exit = %d", code)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("CLI RPC mode did not exit after aria2.shutdown")
		}
	})
}

func TestCLIHelpers(t *testing.T) {
	if got := formatBytes(500); got != "500B" {
		t.Errorf("formatBytes(500) = %q", got)
	}
	if got := formatBytes(2048); !strings.HasSuffix(got, "KiB") {
		t.Errorf("formatBytes(2048) = %q", got)
	}
	if got := formatBytes(5 << 20); !strings.HasSuffix(got, "MiB") {
		t.Errorf("formatBytes(5MiB) = %q", got)
	}
	if got := formatBytes(3 << 30); !strings.HasSuffix(got, "GiB") {
		t.Errorf("formatBytes(3GiB) = %q", got)
	}

	// printProgressLine smoke test (both known and unknown total)
	devNull, err := os.OpenFile(os.DevNull, os.O_WRONLY, 0)
	if err == nil {
		defer devNull.Close()
		printProgressLine(devNull, gdl.Progress{CompletedBytes: 512, TotalBytes: 1024, Speed: 1024, ActiveConns: 2, ETA: time.Second}, true, true, true)
		printProgressLine(devNull, gdl.Progress{CompletedBytes: 512, TotalBytes: 0, Speed: 1024, ActiveConns: 1}, false, false, false)
	}
}
