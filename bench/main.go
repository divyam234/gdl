package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// zeroCopyReader serves a deterministic synthetic payload of arbitrary size with zero RAM allocation.
type syntheticReader struct {
	size int64
	off  int64
}

func (r *syntheticReader) Read(p []byte) (int, error) {
	if r.off >= r.size {
		return 0, io.EOF
	}
	rem := r.size - r.off
	n := int64(len(p))
	if n > rem {
		n = rem
	}
	for i := int64(0); i < n; i++ {
		p[i] = byte((r.off + i) * 31)
	}
	r.off += n
	return int(n), nil
}

func (r *syntheticReader) Seek(offset int64, whence int) (int64, error) {
	var next int64
	switch whence {
	case io.SeekStart:
		next = offset
	case io.SeekCurrent:
		next = r.off + offset
	case io.SeekEnd:
		next = r.size + offset
	}
	if next < 0 {
		return 0, fmt.Errorf("negative offset")
	}
	r.off = next
	return next, nil
}

func syntheticSHA256(size int64) string {
	h := sha256.New()
	r := &syntheticReader{size: size}
	buf := make([]byte, 1<<20)
	_, _ = io.CopyBuffer(h, r, buf)
	return hex.EncodeToString(h.Sum(nil))
}

func readVmHWM(pid int, wantComm string) int64 {
	data, err := os.ReadFile(fmt.Sprintf("/proc/%d/status", pid))
	if err != nil {
		return 0
	}
	var name string
	var hwm int64
	for _, line := range strings.Split(string(data), "\n") {
		if strings.HasPrefix(line, "Name:") {
			name = strings.TrimSpace(strings.TrimPrefix(line, "Name:"))
		} else if strings.HasPrefix(line, "VmHWM:") {
			fields := strings.Fields(line)
			if len(fields) >= 2 {
				hwm, _ = strconv.ParseInt(fields[1], 10, 64)
			}
		}
	}
	if wantComm != "" && name != wantComm {
		return 0
	}
	return hwm
}

func runCmd(bin string, args []string) (time.Duration, int64, error) {
	cmd := exec.Command(bin, args...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	start := time.Now()
	if err := cmd.Start(); err != nil {
		return 0, 0, err
	}
	pid := cmd.Process.Pid
	done := make(chan struct{})
	var maxHWM int64
	wantComm := filepath.Base(bin)
	go func() {
		t := time.NewTicker(2 * time.Millisecond)
		defer t.Stop()
		for {
			if h := readVmHWM(pid, wantComm); h > maxHWM {
				maxHWM = h
			}
			select {
			case <-done:
				return
			case <-t.C:
			}
		}
	}()
	err := cmd.Wait()
	close(done)
	dur := time.Since(start)
	if maxHWM == 0 && cmd.ProcessState != nil {
		if ru, ok := cmd.ProcessState.SysUsage().(*syscall.Rusage); ok {
			maxHWM = ru.Maxrss
		}
	}
	if err != nil {
		return dur, maxHWM, fmt.Errorf("%s failed (%v): %s", bin, err, strings.TrimSpace(stderr.String()))
	}
	return dur, maxHWM, nil
}

// throttledWriter adds per-connection bandwidth cap and optional initial RTT latency.
type throttledWriter struct {
	w       http.ResponseWriter
	bps     float64
	started time.Time
	written int64
}

func (tw *throttledWriter) Header() http.Header         { return tw.w.Header() }
func (tw *throttledWriter) WriteHeader(statusCode int)  { tw.w.WriteHeader(statusCode) }
func (tw *throttledWriter) Write(p []byte) (int, error) {
	if tw.bps <= 0 {
		return tw.w.Write(p)
	}
	const chunk = 64 << 10
	total := 0
	for len(p) > 0 {
		n := len(p)
		if n > chunk {
			n = chunk
		}
		nw, err := tw.w.Write(p[:n])
		total += nw
		tw.written += int64(nw)
		if err != nil {
			return total, err
		}
		expected := time.Duration(float64(tw.written)/tw.bps*float64(time.Second))
		if wait := expected - time.Since(tw.started); wait > 0 {
			time.Sleep(wait)
		}
		p = p[n:]
	}
	return total, nil
}

func startBenchServer() (string, func()) {
	modTime := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	smallPayload := bytes.Repeat([]byte("GDL-BENCH-SMALL-PAYLOAD-01234567"), 2048) // 64 KiB
	tinyPayload := bytes.Repeat([]byte("COLD-START-16KB!"), 1024)                  // 16 KiB

	mux := http.NewServeMux()
	mux.HandleFunc("/file/", func(w http.ResponseWriter, r *http.Request) {
		// /file/<sizeMB>
		name := strings.TrimPrefix(r.URL.Path, "/file/")
		mb, _ := strconv.ParseInt(strings.TrimSuffix(name, ".bin"), 10, 64)
		if mb <= 0 {
			mb = 64
		}
		size := mb << 20
		http.ServeContent(w, r, name, modTime, &syntheticReader{size: size})
	})

	mux.HandleFunc("/wan/", func(w http.ResponseWriter, r *http.Request) {
		// Simulated WAN: 35ms RTT + 6 MiB/s per connection cap.
		time.Sleep(35 * time.Millisecond)
		name := strings.TrimPrefix(r.URL.Path, "/wan/")
		mb, _ := strconv.ParseInt(strings.TrimSuffix(name, ".bin"), 10, 64)
		if mb <= 0 {
			mb = 64
		}
		tw := &throttledWriter{w: w, bps: 6 * (1 << 20), started: time.Now()}
		http.ServeContent(tw, r, name, modTime, &syntheticReader{size: mb << 20})
	})

	mux.HandleFunc("/mirror-fast/", func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(5 * time.Millisecond)
		name := strings.TrimPrefix(r.URL.Path, "/mirror-fast/")
		mb, _ := strconv.ParseInt(strings.TrimSuffix(name, ".bin"), 10, 64)
		http.ServeContent(w, r, name, modTime, &syntheticReader{size: mb << 20})
	})

	mux.HandleFunc("/mirror-slow/", func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(120 * time.Millisecond)
		name := strings.TrimPrefix(r.URL.Path, "/mirror-slow/")
		mb, _ := strconv.ParseInt(strings.TrimSuffix(name, ".bin"), 10, 64)
		tw := &throttledWriter{w: w, bps: 1.5 * (1 << 20), started: time.Now()}
		http.ServeContent(tw, r, name, modTime, &syntheticReader{size: mb << 20})
	})

	mux.HandleFunc("/small/", func(w http.ResponseWriter, r *http.Request) {
		http.ServeContent(w, r, "s.bin", modTime, bytes.NewReader(smallPayload))
	})

	mux.HandleFunc("/tiny.bin", func(w http.ResponseWriter, r *http.Request) {
		http.ServeContent(w, r, "tiny.bin", modTime, bytes.NewReader(tinyPayload))
	})

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		panic(err)
	}
	srv := &http.Server{Handler: mux}
	go srv.Serve(ln)
	return "http://" + ln.Addr().String(), func() { srv.Close() }
}

type benchRow struct {
	Name      string
	Aria2     string
	GDL       string
	Speedup   string
	Winner    string
}

func main() {
	gdlBin := "./bin/gdl"
	aria2Bin := "aria2c"
	if _, err := os.Stat(gdlBin); err != nil {
		fmt.Fprintf(os.Stderr, "build ./bin/gdl first: %v\n", err)
		os.Exit(1)
	}

	baseURL, cleanup := startBenchServer()
	defer cleanup()

	tmpRoot, err := os.MkdirTemp("", "gdl-bench-*")
	if err != nil {
		panic(err)
	}
	defer os.RemoveAll(tmpRoot)

	var rows []benchRow
	var aria2LargeRSS, gdlLargeRSS int64

	// 1. Large Single File LAN (512 MiB, -x16 -s16 -k1M)
	{
		url := baseURL + "/file/512.bin"
		d1 := filepath.Join(tmpRoot, "lan-aria2")
		d2 := filepath.Join(tmpRoot, "lan-gdl")
		os.MkdirAll(d1, 0o755)
		os.MkdirAll(d2, 0o755)

		tA, rssA, err := runCmd(aria2Bin, []string{"--no-conf", "-q", "-x16", "-s16", "-k1M", "--file-allocation=falloc", "-d", d1, "-o", "512.bin", url})
		if err != nil {
			panic(err)
		}
		aria2LargeRSS = rssA

		tG, rssG, err := runCmd(gdlBin, []string{"--no-conf", "-q", "-x16", "-s16", "-k1M", "--file-allocation=falloc", "-d", d2, "-o", "512.bin", url})
		if err != nil {
			panic(err)
		}
		gdlLargeRSS = rssG

		mbA := 512.0 / tA.Seconds()
		mbG := 512.0 / tG.Seconds()
		rows = append(rows, benchRow{
			Name:    "1. Large LAN 512 MiB (-x16 -s16)",
			Aria2:   fmt.Sprintf("%dms (%.0f MiB/s)", tA.Milliseconds(), mbA),
			GDL:     fmt.Sprintf("%dms (%.0f MiB/s)", tG.Milliseconds(), mbG),
			Speedup: fmt.Sprintf("%.2fx", tA.Seconds()/tG.Seconds()),
			Winner:  winner(tG < tA),
		})
		os.RemoveAll(d1)
		os.RemoveAll(d2)
	}

	// 2. Simulated WAN (64 MiB, 35ms RTT, 6 MiB/s per-conn cap, -x16 -s16 -k1M)
	{
		url := baseURL + "/wan/64.bin"
		d1 := filepath.Join(tmpRoot, "wan-aria2")
		d2 := filepath.Join(tmpRoot, "wan-gdl")
		os.MkdirAll(d1, 0o755)
		os.MkdirAll(d2, 0o755)

		tA, _, err := runCmd(aria2Bin, []string{"--no-conf", "-q", "-x16", "-s16", "-k1M", "--file-allocation=falloc", "-d", d1, "-o", "64.bin", url})
		if err != nil {
			panic(err)
		}
		tG, _, err := runCmd(gdlBin, []string{"--no-conf", "-q", "-x16", "-s16", "-k1M", "--file-allocation=falloc", "-d", d2, "-o", "64.bin", url})
		if err != nil {
			panic(err)
		}
		rows = append(rows, benchRow{
			Name:    "2. Simulated WAN 64 MiB (35ms RTT, 6MiB/s cap)",
			Aria2:   fmt.Sprintf("%dms (%.1f MiB/s)", tA.Milliseconds(), 64.0/tA.Seconds()),
			GDL:     fmt.Sprintf("%dms (%.1f MiB/s)", tG.Milliseconds(), 64.0/tG.Seconds()),
			Speedup: fmt.Sprintf("%.2fx", tA.Seconds()/tG.Seconds()),
			Winner:  winner(tG < tA),
		})
		os.RemoveAll(d1)
		os.RemoveAll(d2)
	}

	// 3. Small Files Batch (300 x 64 KiB via -i input file, -j16)
	{
		d1 := filepath.Join(tmpRoot, "batch-aria2")
		d2 := filepath.Join(tmpRoot, "batch-gdl")
		os.MkdirAll(d1, 0o755)
		os.MkdirAll(d2, 0o755)
		inA := filepath.Join(tmpRoot, "in-aria2.txt")
		inG := filepath.Join(tmpRoot, "in-gdl.txt")
		var sbA, sbG strings.Builder
		for i := 0; i < 300; i++ {
			fmt.Fprintf(&sbA, "%s/small/%d.bin\n  dir=%s\n  out=%d.bin\n", baseURL, i, d1, i)
			fmt.Fprintf(&sbG, "%s/small/%d.bin\n  dir=%s\n  out=%d.bin\n", baseURL, i, d2, i)
		}
		os.WriteFile(inA, []byte(sbA.String()), 0o644)
		os.WriteFile(inG, []byte(sbG.String()), 0o644)

		tA, _, err := runCmd(aria2Bin, []string{"--no-conf", "-q", "-j16", "-i", inA})
		if err != nil {
			panic(err)
		}
		tG, _, err := runCmd(gdlBin, []string{"--no-conf", "-q", "-j16", "-i", inG})
		if err != nil {
			panic(err)
		}
		rows = append(rows, benchRow{
			Name:    "3. Batch 300x64 KiB (-i -j16)",
			Aria2:   fmt.Sprintf("%dms (%.0f files/s)", tA.Milliseconds(), 300.0/tA.Seconds()),
			GDL:     fmt.Sprintf("%dms (%.0f files/s)", tG.Milliseconds(), 300.0/tG.Seconds()),
			Speedup: fmt.Sprintf("%.2fx", tA.Seconds()/tG.Seconds()),
			Winner:  winner(tG < tA),
		})
		os.RemoveAll(d1)
		os.RemoveAll(d2)
	}

	// 4. Heterogeneous Multi-Mirror (64 MiB: slow mirror listed first, fast mirror second)
	{
		slowU := baseURL + "/mirror-slow/64.bin"
		fastU := baseURL + "/mirror-fast/64.bin"
		d1 := filepath.Join(tmpRoot, "mir-aria2")
		d2 := filepath.Join(tmpRoot, "mir-gdl")
		os.MkdirAll(d1, 0o755)
		os.MkdirAll(d2, 0o755)

		tA, _, err := runCmd(aria2Bin, []string{"--no-conf", "-q", "-x8", "-s16", "-k1M", "--uri-selector=adaptive", "-d", d1, "-o", "64.bin", slowU, fastU})
		if err != nil {
			panic(err)
		}
		tG, _, err := runCmd(gdlBin, []string{"--no-conf", "-q", "-x8", "-s16", "-k1M", "--uri-selector=adaptive", "-d", d2, "-o", "64.bin", slowU, fastU})
		if err != nil {
			panic(err)
		}
		rows = append(rows, benchRow{
			Name:    "4. Multi-Mirror 64 MiB (Slow+Fast, adaptive)",
			Aria2:   fmt.Sprintf("%dms (%.1f MiB/s)", tA.Milliseconds(), 64.0/tA.Seconds()),
			GDL:     fmt.Sprintf("%dms (%.1f MiB/s)", tG.Milliseconds(), 64.0/tG.Seconds()),
			Speedup: fmt.Sprintf("%.2fx", tA.Seconds()/tG.Seconds()),
			Winner:  winner(tG < tA),
		})
		os.RemoveAll(d1)
		os.RemoveAll(d2)
	}

	// 5. Resume from 50% Partial File (128 MiB -> 64 MiB already on disk)
	{
		url := baseURL + "/file/128.bin"
		d1 := filepath.Join(tmpRoot, "res-aria2")
		d2 := filepath.Join(tmpRoot, "res-gdl")
		os.MkdirAll(d1, 0o755)
		os.MkdirAll(d2, 0o755)

		// Write identical 64 MiB prefix to both files.
		p1 := filepath.Join(d1, "128.bin")
		p2 := filepath.Join(d2, "128.bin")
		writePrefix(p1, 64<<20)
		writePrefix(p2, 64<<20)

		tA, _, err := runCmd(aria2Bin, []string{"--no-conf", "-q", "-c", "-x8", "-s8", "-k1M", "-d", d1, "-o", "128.bin", url})
		if err != nil {
			panic(err)
		}
		tG, _, err := runCmd(gdlBin, []string{"--no-conf", "-q", "-c", "-x8", "-s8", "-k1M", "-d", d2, "-o", "128.bin", url})
		if err != nil {
			panic(err)
		}
		rows = append(rows, benchRow{
			Name:    "5. Resume 50% of 128 MiB (-c -x8 -s8)",
			Aria2:   fmt.Sprintf("%dms", tA.Milliseconds()),
			GDL:     fmt.Sprintf("%dms", tG.Milliseconds()),
			Speedup: fmt.Sprintf("%.2fx", tA.Seconds()/tG.Seconds()),
			Winner:  winner(tG < tA),
		})
		os.RemoveAll(d1)
		os.RemoveAll(d2)
	}

	// 6. Download + SHA-256 Checksum Verification (256 MiB)
	{
		url := baseURL + "/file/256.bin"
		sum := syntheticSHA256(256 << 20)
		d1 := filepath.Join(tmpRoot, "sha-aria2")
		d2 := filepath.Join(tmpRoot, "sha-gdl")
		os.MkdirAll(d1, 0o755)
		os.MkdirAll(d2, 0o755)

		tA, _, err := runCmd(aria2Bin, []string{"--no-conf", "-q", "-x8", "-s8", "-k1M", "--checksum=sha-256=" + sum, "-d", d1, "-o", "256.bin", url})
		if err != nil {
			panic(err)
		}
		tG, _, err := runCmd(gdlBin, []string{"--no-conf", "-q", "-x8", "-s8", "-k1M", "--checksum=sha-256=" + sum, "-d", d2, "-o", "256.bin", url})
		if err != nil {
			panic(err)
		}
		rows = append(rows, benchRow{
			Name:    "6. 256 MiB + SHA-256 Verification",
			Aria2:   fmt.Sprintf("%dms (%.0f MiB/s)", tA.Milliseconds(), 256.0/tA.Seconds()),
			GDL:     fmt.Sprintf("%dms (%.0f MiB/s)", tG.Milliseconds(), 256.0/tG.Seconds()),
			Speedup: fmt.Sprintf("%.2fx", tA.Seconds()/tG.Seconds()),
			Winner:  winner(tG < tA),
		})
		os.RemoveAll(d1)
		os.RemoveAll(d2)
	}

	// 7. Cold-Start Single Small File Latency (16 KiB, avg of 10 runs)
	{
		url := baseURL + "/tiny.bin"
		d1 := filepath.Join(tmpRoot, "cold-aria2")
		d2 := filepath.Join(tmpRoot, "cold-gdl")
		os.MkdirAll(d1, 0o755)
		os.MkdirAll(d2, 0o755)

		var sumA, sumG time.Duration
		for i := 0; i < 10; i++ {
			tA, _, err := runCmd(aria2Bin, []string{"--no-conf", "-q", "--allow-overwrite=true", "-d", d1, "-o", "tiny.bin", url})
			if err != nil {
				panic(err)
			}
			sumA += tA
			tG, _, err := runCmd(gdlBin, []string{"--no-conf", "-q", "--allow-overwrite=true", "-d", d2, "-o", "tiny.bin", url})
			if err != nil {
				panic(err)
			}
			sumG += tG
		}
		avgA := sumA / 10
		avgG := sumG / 10
		rows = append(rows, benchRow{
			Name:    "7. Cold-Start 16 KiB (avg 10 runs)",
			Aria2:   fmt.Sprintf("%.2fms", float64(avgA.Microseconds())/1000.0),
			GDL:     fmt.Sprintf("%.2fms", float64(avgG.Microseconds())/1000.0),
			Speedup: fmt.Sprintf("%.2fx", float64(avgA)/float64(avgG)),
			Winner:  winner(avgG < avgA),
		})
	}

	// 8. Peak Memory Footprint (RSS during 512 MiB -x16 transfer)
	rows = append(rows, benchRow{
		Name:    "8. Peak RSS (512 MiB -x16 transfer)",
		Aria2:   fmt.Sprintf("%.1f MiB", float64(aria2LargeRSS)/1024.0),
		GDL:     fmt.Sprintf("%.1f MiB", float64(gdlLargeRSS)/1024.0),
		Speedup: fmt.Sprintf("%.2fx lower", float64(aria2LargeRSS)/float64(gdlLargeRSS)),
		Winner:  winner(gdlLargeRSS < aria2LargeRSS),
	})

	fmt.Printf("%-46s | %-22s | %-22s | %-10s | %s\n", "Benchmark", "aria2c 1.37.0", "gdl", "Speedup", "Winner")
	fmt.Println(strings.Repeat("-", 116))
	wins := 0
	for _, r := range rows {
		if r.Winner == "gdl" {
			wins++
		}
		fmt.Printf("%-46s | %-22s | %-22s | %-10s | %s\n", r.Name, r.Aria2, r.GDL, r.Speedup, r.Winner)
	}
	fmt.Printf("\nScore: gdl won %d / %d benchmarks\n", wins, len(rows))
}

func winner(gdlBetter bool) string {
	if gdlBetter {
		return "gdl"
	}
	return "aria2c"
}

func writePrefix(path string, n int64) {
	f, err := os.Create(path)
	if err != nil {
		panic(err)
	}
	defer f.Close()
	buf := make([]byte, 1<<20)
	_, err = io.CopyBuffer(f, &syntheticReader{size: n}, buf)
	if err != nil {
		panic(err)
	}
}
