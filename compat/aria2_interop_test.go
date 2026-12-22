package compat_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/divyam234/gdl"
	"github.com/divyam234/gdl/compat"
	"github.com/divyam234/gdl/state"
)

func TestAudit100PercentAria2cCLICompat(t *testing.T) {
	aria2Bin, err := exec.LookPath("aria2c")
	if err != nil {
		t.Skip("aria2c not installed; skipping live --help=#all audit")
	}

	allOut, err := exec.Command(aria2Bin, "--help=#all").Output()
	if err != nil {
		t.Fatalf("aria2c --help=#all failed: %v", err)
	}
	btOut, err := exec.Command(aria2Bin, "--help=#bittorrent").Output()
	if err != nil {
		t.Fatalf("aria2c --help=#bittorrent failed: %v", err)
	}

	// Match only option definitions at the start of lines (not prose cross-references like "see --dir").
	reOpt := regexp.MustCompile(`(?m)^\s+(?:-[A-Za-z0-9],\s+)?--([a-z0-9][a-z0-9-]+)`)
	extract := func(b []byte) map[string]bool {
		m := make(map[string]bool)
		for _, sm := range reOpt.FindAllSubmatch(b, -1) {
			m[string(sm[1])] = true
		}
		return m
	}

	basicOut, _ := exec.Command(aria2Bin, "--help=#basic").Output()
	httpOut, _ := exec.Command(aria2Bin, "--help=#http").Output()
	sharedOpts := extract(append(basicOut, httpOut...))

	allOpts := extract(allOut)
	btOpts := extract(btOut)
	for opt := range sharedOpts {
		delete(btOpts, opt)
	}
	btOpts["on-bt-download-complete"] = true

	// Every BitTorrent/DHT/seed option must be rejected by default.
	for opt := range btOpts {
		if _, err := compat.ParseArgs([]string{"--no-conf", "--" + opt + "=1", "https://example.com/f"}); err == nil {
			t.Errorf("expected BT option --%s to be rejected", opt)
		}
	}

	// Every non-BT option must be recognized (never return "unknown option").
	var missing []string
	for opt := range allOpts {
		if btOpts[opt] || opt == "help" || opt == "version" {
			continue
		}
		// Pick a syntactically valid dummy value for options with validation.
		val := "1"
		switch opt {
		case "checksum":
			val = "sha-256=" + strings.Repeat("a", 64)
		case "input-file", "metalink-file", "conf-path":
			continue // file existence tested separately
		}
		_, err := compat.ParseArgs([]string{"--no-conf", "--" + opt + "=" + val, "https://example.com/f"})
		if err != nil && strings.Contains(err.Error(), "unknown option") {
			missing = append(missing, opt)
		}
	}
	if len(missing) > 0 {
		t.Fatalf("missing %d non-BT aria2c options: %v", len(missing), missing)
	}
}

func TestCrossResumeAria2cAndGdl(t *testing.T) {
	aria2Bin, err := exec.LookPath("aria2c")
	if err != nil {
		t.Skip("aria2c not installed; skipping cross-resume interop test")
	}

	// Deterministic 4 MiB payload.
	payload := make([]byte, 4<<20)
	for i := range payload {
		payload[i] = byte((i*37 + 13) & 0xff)
	}
	wantSum := sha256.Sum256(payload)
	wantHex := hex.EncodeToString(wantSum[:])

	var stallAfter atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		limit := stallAfter.Load()
		rng := r.Header.Get("Range")
		start := int64(0)
		end := int64(len(payload) - 1)
		status := http.StatusOK
		if strings.HasPrefix(rng, "bytes=") {
			parts := strings.SplitN(strings.TrimPrefix(rng, "bytes="), "-", 2)
			if parts[0] != "" {
				start, _ = strconv.ParseInt(parts[0], 10, 64)
			}
			if parts[1] != "" {
				end, _ = strconv.ParseInt(parts[1], 10, 64)
			}
			status = http.StatusPartialContent
			w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, len(payload)))
		}
		chunk := payload[start : end+1]
		w.Header().Set("Accept-Ranges", "bytes")
		w.Header().Set("Content-Length", strconv.FormatInt(int64(len(chunk)), 10))
		w.WriteHeader(status)

		fl, _ := w.(http.Flusher)
		for off := 0; off < len(chunk); off += 64 << 10 {
			hi := off + (64 << 10)
			if hi > len(chunk) {
				hi = len(chunk)
			}
			if _, err := w.Write(chunk[off:hi]); err != nil {
				return
			}
			if fl != nil {
				fl.Flush()
			}
			if limit > 0 && start+int64(hi) >= limit {
				select {
				case <-r.Context().Done():
					return
				case <-time.After(10 * time.Second):
					return
				}
			}
		}
	}))
	defer srv.Close()

	// Direction 1: aria2c starts & gets interrupted -> writes binary .aria2 -> gdl resumes & finishes.
	t.Run("Aria2cToGdl", func(t *testing.T) {
		dir := t.TempDir()
		outPath := filepath.Join(dir, "cross1.bin")
		stallAfter.Store(2 << 20)

		cmd := exec.Command(aria2Bin, "--no-conf", "-q", "-d", dir, "-o", "cross1.bin",
			"-x2", "-s2", "-k1M", "--auto-save-interval=1", srv.URL+"/cross1.bin")
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		time.Sleep(400 * time.Millisecond)
		_ = cmd.Process.Signal(os.Interrupt)
		_ = cmd.Wait()

		ctrlPath := state.Aria2ControlPath(outPath)
		cf, err := state.Load(ctrlPath)
		if err != nil {
			t.Fatalf("gdl failed to parse aria2c .aria2 control file: %v", err)
		}
		if cf.TotalSize != int64(len(payload)) || state.CompletedBytes(cf.Completed) == 0 {
			t.Fatalf("unexpected parsed aria2c control state: %+v", cf)
		}

		// Lift stall and let gdl resume to completion!
		stallAfter.Store(0)
		res, err := gdl.Download(context.Background(), srv.URL+"/cross1.bin", outPath,
			gdl.WithContinue(true),
			gdl.WithConnections(4),
			gdl.WithChecksum("sha-256="+wantHex),
		)
		if err != nil {
			t.Fatalf("gdl resume of aria2c download failed: %v", err)
		}
		if !res.Resumed {
			t.Fatal("expected res.Resumed == true")
		}
		if _, err := os.Stat(ctrlPath); !os.IsNotExist(err) {
			t.Fatal("expected .aria2 control file to be removed after completion")
		}
		got, err := os.ReadFile(outPath)
		if err != nil || !bytes.Equal(got, payload) {
			t.Fatalf("resumed file bytes mismatch (err=%v, len=%d)", err, len(got))
		}
	})

	// Direction 2: gdl starts & gets interrupted -> writes binary v1 bitfield .gdl ->
	// renaming .gdl to .aria2 lets real aria2c resume & finish with zero conversion.
	t.Run("GdlToAria2c", func(t *testing.T) {
		dir := t.TempDir()
		outPath := filepath.Join(dir, "cross2.bin")
		stallAfter.Store(2 << 20)

		ctx, cancel := context.WithTimeout(context.Background(), 400*time.Millisecond)
		defer cancel()
		_, _ = gdl.Download(ctx, srv.URL+"/cross2.bin", outPath, gdl.WithConnections(2))

		gdlCtrlPath := state.ControlPath(outPath)
		aria2CtrlPath := state.Aria2ControlPath(outPath)
		if _, err := os.Stat(gdlCtrlPath); err != nil {
			t.Fatalf("expected gdl to write default binary .gdl control file: %v", err)
		}
		if _, err := os.Stat(aria2CtrlPath); !os.IsNotExist(err) {
			t.Fatalf("expected no .aria2 file by default when gdl writes .gdl")
		}
		// Rename .gdl -> .aria2 (identical binary v1 bitfield format) for aria2c to pick up.
		if err := os.Rename(gdlCtrlPath, aria2CtrlPath); err != nil {
			t.Fatal(err)
		}

		// Lift stall and let real aria2c resume gdl's binary bitfield control file!
		stallAfter.Store(0)
		out, err := exec.Command(aria2Bin, "--no-conf", "-q", "-c", "-x4", "-s4", "-k1M",
			"--checksum=sha-256="+wantHex, "-d", dir, "-o", "cross2.bin", srv.URL+"/cross2.bin").CombinedOutput()
		if err != nil {
			t.Fatalf("aria2c failed to resume gdl's binary control file: %v\noutput: %s", err, string(out))
		}
		if _, err := os.Stat(aria2CtrlPath); !os.IsNotExist(err) {
			t.Fatal("expected aria2c to remove .aria2 control file after completion")
		}
		got, err := os.ReadFile(outPath)
		if err != nil || !bytes.Equal(got, payload) {
			t.Fatalf("aria2c resumed file bytes mismatch (err=%v, len=%d)", err, len(got))
		}
	})
}
