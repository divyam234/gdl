package main

import (
	"crypto/sha256"
	"encoding/hex"
	"flag"
	"net/http"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"
)

type largeResult struct {
	Name        string
	SizeBytes   int64
	Aria2Ms     float64
	GdlMs       float64
	Aria2Info   string
	GdlInfo     string
	Aria2RSSMiB float64
	GdlRSSMiB   float64
	Aria2CPUSec float64
	GdlCPUSec   float64
	Aria2CPUPct float64
	GdlCPUPct   float64
	Speedup     float64
	Verified    bool
}

func main() {
	filter := flag.String("filter", "", "optional case-insensitive substring filter for benchmark names")
	flag.Parse()
	matches := func(name string) bool {
		if *filter == "" {
			return true
		}
		return strings.Contains(strings.ToLower(name), strings.ToLower(*filter))
	}
	gdlBin, err := filepath.Abs("./bin/gdl")
	if err != nil {
		panic(err)
	}
	if _, err := os.Stat(gdlBin); err != nil {
		fmt.Fprintln(os.Stderr, "bin/gdl not found; run `make build` first")
		os.Exit(1)
	}
	aria2Bin, err := exec.LookPath("aria2c")
	if err != nil {
		fmt.Fprintln(os.Stderr, "aria2c not found in PATH")
		os.Exit(1)
	}

	tmpDir, err := os.MkdirTemp("", "gdl-large-bench-*")
	if err != nil {
		panic(err)
	}
	defer os.RemoveAll(tmpDir)

	fmt.Println("=== gdl vs aria2c 1.37.0 Real Internet Large-File Benchmark Suite (1 GiB – 6.2 GiB) ===")
	fmt.Println("Each test runs identical flags, alternates order across rounds, and verifies identical SHA-256 + Peak RSS.")

	flags := []string{"-x16", "-s16", "-k1M", "--file-allocation=falloc"}
	var results []largeResult

	// 1. Arch Linux Official ISO 1.24 GiB (2 alternating rounds)
	if name := "1. Arch Linux ISO 1.24 GiB (archlinux-x86_64.iso, -x16 -s16)"; matches(name) {
		results = append(results, benchLargeURL(
			name,
			"https://geo.mirror.pkgbuild.com/iso/latest/archlinux-x86_64.iso",
			flags, aria2Bin, gdlBin, tmpDir, 2,
		))
	}

	// 2. Fedora 41 Workstation Live ISO 2.29 GiB (resolve GeoDNS redirect once for fair mirror parity)
	if name := "2. Fedora 41 Workstation ISO 2.29 GiB (-x16 -s16)"; matches(name) {
		results = append(results, benchLargeURL(
			name,
			"https://download.fedoraproject.org/pub/fedora/linux/releases/41/Workstation/x86_64/iso/Fedora-Workstation-Live-x86_64-41-1.4.iso",
			flags, aria2Bin, gdlBin, tmpDir, 2,
		))
	}

	// 3. Ubuntu 24.04.5 Live Server ISO 3.80 GiB
	if name := "3. Ubuntu 24.04.5 Server ISO 3.80 GiB (-x16 -s16)"; matches(name) {
		results = append(results, benchLargeURL(
			name,
			"https://releases.ubuntu.com/24.04/ubuntu-24.04.5-live-server-amd64.iso",
			flags, aria2Bin, gdlBin, tmpDir, 1,
		))
	}

	// 4. Ubuntu 24.04.4 Desktop ISO 6.20 GiB
	if name := "4. Ubuntu 24.04.4 Desktop ISO 6.20 GiB (-x16 -s16)"; matches(name) {
		results = append(results, benchLargeURL(
			name,
			"https://releases.ubuntu.com/24.04/ubuntu-24.04.4-desktop-amd64.iso",
			flags, aria2Bin, gdlBin, tmpDir, 1,
		))
	}

	// 5. Large-File Resume: 50% of 1.24 GiB Arch Linux ISO (-c -x16 -s16)
	if name := "5. Real Internet Resume 50% of 1.24 GiB (Arch ISO, -c -x16 -s16)"; matches(name) {
		results = append(results, benchLargeResume(
			name,
			"https://geo.mirror.pkgbuild.com/iso/latest/archlinux-x86_64.iso",
			aria2Bin, gdlBin, tmpDir,
		))
	}

	fmt.Println("\n| # | Real Internet Large-File Benchmark | aria2c 1.37.0 | gdl | Speedup | Peak RSS (aria2c / gdl) | CPU Time (aria2c / gdl) | SHA-256 |")
	fmt.Println("|---|------------------------------------|---------------|-----|---------|-------------------------|-------------------------|---------|")
	wins := 0
	for i, r := range results {
		if r.Speedup >= 1.0 {
			wins++
		}
		v := "OK"
		if !r.Verified {
			v = "SIZE"
		}
		fmt.Printf("| %d | %s | %s | %s | **%.2fx** | %.1f MiB / %.1f MiB | %.2fs (%.0f%%) / %.2fs (%.0f%%) | %s |\n",
			i+1, r.Name, r.Aria2Info, r.GdlInfo, r.Speedup,
			r.Aria2RSSMiB, r.GdlRSSMiB,
			r.Aria2CPUSec, r.Aria2CPUPct, r.GdlCPUSec, r.GdlCPUPct, v)
	}
	fmt.Printf("\nReal Internet Large-File Score: gdl won %d / %d benchmarks!\n", wins, len(results))
}

type procMetrics struct {
	dur    time.Duration
	rssMiB float64
	cpuSec float64
}

func runCLI(bin string, args []string) (procMetrics, error) {
	fullArgs := append([]string{"--no-conf", "-q", "--allow-overwrite=true"}, args...)
	cmd := exec.Command(bin, fullArgs...)
	start := time.Now()
	out, err := cmd.CombinedOutput()
	dur := time.Since(start)
	m := procMetrics{dur: dur}
	if cmd.ProcessState != nil {
		if ru, ok := cmd.ProcessState.SysUsage().(*syscall.Rusage); ok {
			m.rssMiB = float64(ru.Maxrss) / 1024.0
			user := float64(ru.Utime.Sec) + float64(ru.Utime.Usec)/1e6
			sys := float64(ru.Stime.Sec) + float64(ru.Stime.Usec)/1e6
			m.cpuSec = user + sys
		}
	}
	if err != nil {
		return m, fmt.Errorf("%s failed (%v): %s", filepath.Base(bin), err, strings.TrimSpace(string(out)))
	}
	return m, nil
}

func fileSHA256(path string) (string, int64, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", 0, err
	}
	defer f.Close()
	h := sha256.New()
	buf := make([]byte, 1<<20)
	n, err := io.CopyBuffer(h, f, buf)
	if err != nil {
		return "", 0, err
	}
	return hex.EncodeToString(h.Sum(nil)), n, nil
}

func median(vals []float64) float64 {
	cp := append([]float64(nil), vals...)
	sort.Float64s(cp)
	n := len(cp)
	if n == 0 {
		return 0
	}
	if n%2 == 1 {
		return cp[n/2]
	}
	return (cp[n/2-1] + cp[n/2]) / 2
}

func resolveFinalURL(rawURL string) string {
	client := &http.Client{Timeout: 10 * time.Second}
	resp, err := client.Head(rawURL)
	if err != nil {
		return rawURL
	}
	defer resp.Body.Close()
	if resp.Request != nil && resp.Request.URL != nil {
		return resp.Request.URL.String()
	}
	return rawURL
}

func benchLargeURL(name, url string, extraFlags []string, aria2Bin, gdlBin, tmpDir string, rounds int) largeResult {
	fmt.Printf("\nRunning %s (%d round(s))...\n", name, rounds)
	resolvedURL := resolveFinalURL(url)
	if resolvedURL != url {
		fmt.Printf("  resolved mirror: %s\n", resolvedURL)
		url = resolvedURL
	}
	var aTimes, gTimes, aRSS, gRSS, aCPU, gCPU, aCPUPct, gCPUPct []float64
	var fileSize int64

	for r := 0; r < rounds; r++ {
		aOut := filepath.Join(tmpDir, fmt.Sprintf("a_%d.bin", r))
		gOut := filepath.Join(tmpDir, fmt.Sprintf("g_%d.bin", r))
		aArgs := append(append([]string{}, extraFlags...), "-d", tmpDir, "-o", filepath.Base(aOut), url)
		gArgs := append(append([]string{}, extraFlags...), "-d", tmpDir, "-o", filepath.Base(gOut), url)

		var am, gm procMetrics
		var err error
		if r%2 == 0 {
			am, err = runCLI(aria2Bin, aArgs)
			if err != nil {
				panic(err)
			}
			gm, err = runCLI(gdlBin, gArgs)
			if err != nil {
				panic(err)
			}
		} else {
			gm, err = runCLI(gdlBin, gArgs)
			if err != nil {
				panic(err)
			}
			am, err = runCLI(aria2Bin, aArgs)
			if err != nil {
				panic(err)
			}
		}
		aTimes = append(aTimes, float64(am.dur.Milliseconds()))
		gTimes = append(gTimes, float64(gm.dur.Milliseconds()))
		aRSS = append(aRSS, am.rssMiB)
		gRSS = append(gRSS, gm.rssMiB)
		aCPU = append(aCPU, am.cpuSec)
		gCPU = append(gCPU, gm.cpuSec)
		aCPUPct = append(aCPUPct, am.cpuSec/max(am.dur.Seconds(), 1e-6)*100)
		gCPUPct = append(gCPUPct, gm.cpuSec/max(gm.dur.Seconds(), 1e-6)*100)

		aHash, aSize, err := fileSHA256(aOut)
		if err != nil {
			panic(err)
		}
		gHash, gSize, err := fileSHA256(gOut)
		if err != nil {
			panic(err)
		}
		if aSize != gSize || aSize == 0 {
			panic(fmt.Sprintf("size mismatch: aria2=%d gdl=%d", aSize, gSize))
		}
		if aHash != gHash {
			panic(fmt.Sprintf("sha256 mismatch: aria2=%s gdl=%s", aHash, gHash))
		}
		fileSize = aSize
		fmt.Printf("  round %d: aria2c=%.2fs (%.1f MiB/s, %.1f MiB RSS, %.2fs CPU / %.0f%%) | gdl=%.2fs (%.1f MiB/s, %.1f MiB RSS, %.2fs CPU / %.0f%%) -> %.2fx [SHA-256 OK]\n",
			r+1,
			am.dur.Seconds(), float64(aSize)/(1024*1024)/am.dur.Seconds(), am.rssMiB, am.cpuSec, am.cpuSec/max(am.dur.Seconds(), 1e-6)*100,
			gm.dur.Seconds(), float64(gSize)/(1024*1024)/gm.dur.Seconds(), gm.rssMiB, gm.cpuSec, gm.cpuSec/max(gm.dur.Seconds(), 1e-6)*100,
			am.dur.Seconds()/gm.dur.Seconds(),
		)
		_ = os.Remove(aOut)
		_ = os.Remove(gOut)
	}

	aMed := median(aTimes)
	gMed := median(gTimes)
	aMBs := float64(fileSize) / (1024 * 1024) / (aMed / 1000.0)
	gMBs := float64(fileSize) / (1024 * 1024) / (gMed / 1000.0)
	return largeResult{
		Name:        name,
		SizeBytes:   fileSize,
		Aria2Ms:     aMed,
		GdlMs:       gMed,
		Aria2Info:   fmt.Sprintf("%.2fs (%.1f MiB/s)", aMed/1000.0, aMBs),
		GdlInfo:     fmt.Sprintf("%.2fs (%.1f MiB/s)", gMed/1000.0, gMBs),
		Aria2RSSMiB: median(aRSS),
		GdlRSSMiB:   median(gRSS),
		Aria2CPUSec: median(aCPU),
		GdlCPUSec:   median(gCPU),
		Aria2CPUPct: median(aCPUPct),
		GdlCPUPct:   median(gCPUPct),
		Speedup:     aMed / gMed,
		Verified:    true,
	}
}

func benchLargeResume(name, url, aria2Bin, gdlBin, tmpDir string) largeResult {
	fmt.Printf("\nRunning %s...\n", name)
	fullPath := filepath.Join(tmpDir, "ovh_full.dat")
	if _, err := runCLI(gdlBin, []string{"-x16", "-s16", "-k1M", "--file-allocation=falloc", "-d", tmpDir, "-o", "ovh_full.dat", url}); err != nil {
		panic(err)
	}
	fullHash, fullSize, err := fileSHA256(fullPath)
	if err != nil {
		panic(err)
	}
	half := fullSize / 2

	aPart := filepath.Join(tmpDir, "resume_a.dat")
	gPart := filepath.Join(tmpDir, "resume_g.dat")
	if err := copyPrefix(fullPath, aPart, half); err != nil {
		panic(err)
	}
	if err := copyPrefix(fullPath, gPart, half); err != nil {
		panic(err)
	}
	_ = os.Remove(fullPath)

	am, err := runCLI(aria2Bin, []string{"-c", "-x16", "-s16", "-k1M", "--file-allocation=none", "-d", tmpDir, "-o", filepath.Base(aPart), url})
	if err != nil {
		panic(err)
	}
	gm, err := runCLI(gdlBin, []string{"-c", "-x16", "-s16", "-k1M", "--file-allocation=none", "-d", tmpDir, "-o", filepath.Base(gPart), url})
	if err != nil {
		panic(err)
	}

	ah, _, _ := fileSHA256(aPart)
	gh, _, _ := fileSHA256(gPart)
	if ah != fullHash || gh != fullHash {
		panic(fmt.Sprintf("resume hash mismatch: full=%s aria2=%s gdl=%s", fullHash, ah, gh))
	}
	_ = os.Remove(aPart)
	_ = os.Remove(gPart)

	aMs := float64(am.dur.Milliseconds())
	gMs := float64(gm.dur.Milliseconds())
	remBytes := float64(fullSize - half)
	aMBs := remBytes / (1024 * 1024) / (aMs / 1000.0)
	gMBs := remBytes / (1024 * 1024) / (gMs / 1000.0)
	aPct := am.cpuSec / max(am.dur.Seconds(), 1e-6) * 100
	gPct := gm.cpuSec / max(gm.dur.Seconds(), 1e-6) * 100
	fmt.Printf("  aria2c=%.2fs (%.1f MiB/s, %.1f MiB RSS, %.2fs CPU / %.0f%%) | gdl=%.2fs (%.1f MiB/s, %.1f MiB RSS, %.2fs CPU / %.0f%%) -> %.2fx [SHA-256 OK]\n",
		aMs/1000.0, aMBs, am.rssMiB, am.cpuSec, aPct, gMs/1000.0, gMBs, gm.rssMiB, gm.cpuSec, gPct, aMs/gMs)

	return largeResult{
		Name:        name,
		SizeBytes:   fullSize - half,
		Aria2Ms:     aMs,
		GdlMs:       gMs,
		Aria2Info:   fmt.Sprintf("%.2fs (%.1f MiB/s)", aMs/1000.0, aMBs),
		GdlInfo:     fmt.Sprintf("%.2fs (%.1f MiB/s)", gMs/1000.0, gMBs),
		Aria2RSSMiB: am.rssMiB,
		GdlRSSMiB:   gm.rssMiB,
		Aria2CPUSec: am.cpuSec,
		GdlCPUSec:   gm.cpuSec,
		Aria2CPUPct: aPct,
		GdlCPUPct:   gPct,
		Speedup:     aMs / gMs,
		Verified:    true,
	}
}

func copyPrefix(src, dst string, n int64) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.Create(dst)
	if err != nil {
		return err
	}
	defer out.Close()
	buf := make([]byte, 1<<20)
	_, err = io.CopyBuffer(out, io.LimitReader(in, n), buf)
	return err
}
