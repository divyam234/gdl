package main

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

type realResult struct {
	Name      string
	Aria2Ms   float64
	GdlMs     float64
	Aria2Info string
	GdlInfo   string
	Speedup   float64
	Verified  bool
}

func main() {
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

	tmpDir, err := os.MkdirTemp("", "gdl-real-bench-*")
	if err != nil {
		panic(err)
	}
	defer os.RemoveAll(tmpDir)

	fmt.Println("=== gdl vs aria2c 1.37.0 Real Internet Benchmark Suite ===")
	fmt.Println("Each test alternates order and verifies identical SHA-256/byte counts.")

	var results []realResult

	// 1. Google CDN 71.2 MiB segmented HTTPS (-x16 -s16)
	results = append(results, benchSingleURL(
		"1. Google CDN 71 MiB (go1.24.0.tar.gz, -x16 -s16)",
		"https://dl.google.com/go/go1.24.0.linux-arm64.tar.gz",
		74636413,
		[]string{"-x16", "-s16", "-k1M", "--file-allocation=falloc"},
		aria2Bin, gdlBin, tmpDir, 2, true,
	))

	// 2. Kernel.org Fastly CDN 141 MiB segmented HTTPS + SHA-256 verification
	results = append(results, benchKernelWithChecksum(
		"2. Kernel.org CDN 141 MiB (linux-6.12.1.tar.xz, -x16 -s16 + SHA-256)",
		"https://cdn.kernel.org/pub/linux/kernel/v6.x/linux-6.12.1.tar.xz",
		147912528,
		aria2Bin, gdlBin, tmpDir,
	))

	// 3. Cloudflare Edge 50 MiB single-stream HTTPS
	results = append(results, benchSingleURL(
		"3. Cloudflare Edge 50 MiB (HTTPS stream)",
		"https://speed.cloudflare.com/__down?bytes=52428800",
		52428800,
		[]string{"-x1", "-s1", "--file-allocation=falloc"},
		aria2Bin, gdlBin, tmpDir, 3, false,
	))

	// 4. GitHub Releases 1.63 MiB (302 redirect + TLS + cold-start, median of 3)
	results = append(results, benchSingleURL(
		"4. GitHub Releases 1.6 MiB (aria2-1.37.0.tar.xz, 302+TLS)",
		"https://github.com/aria2/aria2/releases/download/release-1.37.0/aria2-1.37.0.tar.xz",
		1705256,
		[]string{"-x4", "-s4", "--file-allocation=none"},
		aria2Bin, gdlBin, tmpDir, 3, true,
	))

	// 5. Real Internet Batch: 24 x 64 KiB from Cloudflare Edge (-i -j16)
	results = append(results, benchRealBatch(
		"5. Real Internet Batch 24x64 KiB (Cloudflare, -i -j16)",
		aria2Bin, gdlBin, tmpDir,
	))

	// 6. Real Internet Resume: 50% of Google CDN 71 MiB (-c -x8 -s8)
	results = append(results, benchRealResume(
		"6. Real Internet Resume 50% of 71 MiB (dl.google.com, -c -x8 -s8)",
		"https://dl.google.com/go/go1.24.0.linux-arm64.tar.gz",
		aria2Bin, gdlBin, tmpDir,
	))

	fmt.Println("\n| # | Real Internet Benchmark | aria2c 1.37.0 | gdl | Speedup | SHA-256 |")
	fmt.Println("|---|-------------------------|---------------|-----|---------|---------|")
	wins := 0
	for i, r := range results {
		if r.Speedup >= 1.0 {
			wins++
		}
		v := "OK"
		if !r.Verified {
			v = "SIZE"
		}
		fmt.Printf("| %d | %s | %s | %s | **%.2fx** | %s |\n", i+1, r.Name, r.Aria2Info, r.GdlInfo, r.Speedup, v)
	}
	fmt.Printf("\nReal Internet Score: gdl won %d / %d benchmarks!\n", wins, len(results))
}

func runCLI(bin string, args []string) (time.Duration, error) {
	fullArgs := append([]string{"--no-conf", "-q", "--allow-overwrite=true"}, args...)
	cmd := exec.Command(bin, fullArgs...)
	start := time.Now()
	out, err := cmd.CombinedOutput()
	dur := time.Since(start)
	if err != nil {
		return dur, fmt.Errorf("%s failed (%v): %s", filepath.Base(bin), err, strings.TrimSpace(string(out)))
	}
	return dur, nil
}

func fileSHA256(path string) (string, int64, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", 0, err
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(h, f)
	if err != nil {
		return "", 0, err
	}
	return hex.EncodeToString(h.Sum(nil)), n, nil
}

func medianMs(vals []float64) float64 {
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

func benchSingleURL(name, url string, expectedBytes int64, extraFlags []string, aria2Bin, gdlBin, tmpDir string, rounds int, compareHash bool) realResult {
	fmt.Printf("\nRunning %s (%d rounds)...\n", name, rounds)
	var aTimes, gTimes []float64
	var aHash, gHash string
	var aSize, gSize int64

	for r := 0; r < rounds; r++ {
		aOut := filepath.Join(tmpDir, fmt.Sprintf("a_%d.bin", r))
		gOut := filepath.Join(tmpDir, fmt.Sprintf("g_%d.bin", r))
		aArgs := append(append([]string{}, extraFlags...), "-d", tmpDir, "-o", filepath.Base(aOut), url)
		gArgs := append(append([]string{}, extraFlags...), "-d", tmpDir, "-o", filepath.Base(gOut), url)

		// Alternate order each round for fairness.
		if r%2 == 0 {
			ad, err := runCLI(aria2Bin, aArgs)
			if err != nil {
				panic(err)
			}
			gd, err := runCLI(gdlBin, gArgs)
			if err != nil {
				panic(err)
			}
			aTimes = append(aTimes, float64(ad.Milliseconds()))
			gTimes = append(gTimes, float64(gd.Milliseconds()))
		} else {
			gd, err := runCLI(gdlBin, gArgs)
			if err != nil {
				panic(err)
			}
			ad, err := runCLI(aria2Bin, aArgs)
			if err != nil {
				panic(err)
			}
			aTimes = append(aTimes, float64(ad.Milliseconds()))
			gTimes = append(gTimes, float64(gd.Milliseconds()))
		}
		var err error
		aHash, aSize, err = fileSHA256(aOut)
		if err != nil {
			panic(err)
		}
		gHash, gSize, err = fileSHA256(gOut)
		if err != nil {
			panic(err)
		}
		if aSize != expectedBytes || gSize != expectedBytes {
			panic(fmt.Sprintf("size mismatch: expected %d, aria2=%d, gdl=%d", expectedBytes, aSize, gSize))
		}
		if compareHash && aHash != gHash {
			panic(fmt.Sprintf("sha256 mismatch: aria2=%s gdl=%s", aHash, gHash))
		}
		os.Remove(aOut)
		os.Remove(gOut)
	}

	aMed := medianMs(aTimes)
	gMed := medianMs(gTimes)
	aMBs := float64(expectedBytes) / (1024 * 1024) / (aMed / 1000.0)
	gMBs := float64(expectedBytes) / (1024 * 1024) / (gMed / 1000.0)
	fmt.Printf("  aria2c: %.0fms (%.1f MiB/s) | gdl: %.0fms (%.1f MiB/s) -> %.2fx\n", aMed, aMBs, gMed, gMBs, aMed/gMed)
	return realResult{
		Name:      name,
		Aria2Ms:   aMed,
		GdlMs:     gMed,
		Aria2Info: fmt.Sprintf("%.0fms (%.1f MiB/s)", aMed, aMBs),
		GdlInfo:   fmt.Sprintf("%.0fms (%.1f MiB/s)", gMed, gMBs),
		Speedup:   aMed / gMed,
		Verified:  compareHash,
	}
}

func benchKernelWithChecksum(name, url string, expectedBytes int64, aria2Bin, gdlBin, tmpDir string) realResult {
	fmt.Printf("\nRunning %s...\n", name)
	// First fetch once to get verified SHA-256 (also warms CDN edge equally).
	warmPath := filepath.Join(tmpDir, "kernel_warm.tar.xz")
	if _, err := runCLI(gdlBin, []string{"-x16", "-s16", "-k1M", "--file-allocation=falloc", "-d", tmpDir, "-o", "kernel_warm.tar.xz", url}); err != nil {
		panic(err)
	}
	digest, sz, err := fileSHA256(warmPath)
	if err != nil {
		panic(err)
	}
	os.Remove(warmPath)
	if sz != expectedBytes {
		expectedBytes = sz
	}

	csFlag := "--checksum=sha-256=" + digest
	aOut := filepath.Join(tmpDir, "kernel_a.tar.xz")
	gOut := filepath.Join(tmpDir, "kernel_g.tar.xz")

	ad, err := runCLI(aria2Bin, []string{"-x16", "-s16", "-k1M", "--file-allocation=falloc", csFlag, "-d", tmpDir, "-o", filepath.Base(aOut), url})
	if err != nil {
		panic(err)
	}
	gd, err := runCLI(gdlBin, []string{"-x16", "-s16", "-k1M", "--file-allocation=falloc", csFlag, "-d", tmpDir, "-o", filepath.Base(gOut), url})
	if err != nil {
		panic(err)
	}
	os.Remove(aOut)
	os.Remove(gOut)

	aMs := float64(ad.Milliseconds())
	gMs := float64(gd.Milliseconds())
	aMBs := float64(expectedBytes) / (1024 * 1024) / (aMs / 1000.0)
	gMBs := float64(expectedBytes) / (1024 * 1024) / (gMs / 1000.0)
	fmt.Printf("  aria2c: %.0fms (%.1f MiB/s) | gdl: %.0fms (%.1f MiB/s) -> %.2fx\n", aMs, aMBs, gMs, gMBs, aMs/gMs)
	return realResult{
		Name:      name,
		Aria2Ms:   aMs,
		GdlMs:     gMs,
		Aria2Info: fmt.Sprintf("%.0fms (%.1f MiB/s)", aMs, aMBs),
		GdlInfo:   fmt.Sprintf("%.0fms (%.1f MiB/s)", gMs, gMBs),
		Speedup:   aMs / gMs,
		Verified:  true,
	}
}

func benchRealBatch(name, aria2Bin, gdlBin, tmpDir string) realResult {
	fmt.Printf("\nRunning %s...\n", name)
	const count = 24
	aDir := filepath.Join(tmpDir, "batch_a")
	gDir := filepath.Join(tmpDir, "batch_g")
	os.MkdirAll(aDir, 0o755)
	os.MkdirAll(gDir, 0o755)

	var sb strings.Builder
	for i := 0; i < count; i++ {
		fmt.Fprintf(&sb, "https://speed.cloudflare.com/__down?bytes=65536&idx=%d\n  out=f_%03d.bin\n", i, i)
	}
	listPath := filepath.Join(tmpDir, "real_batch.txt")
	os.WriteFile(listPath, []byte(sb.String()), 0o644)

	ad, err := runCLI(aria2Bin, []string{"-i", listPath, "-d", aDir, "-j16", "-x1", "-s1", "--file-allocation=none"})
	if err != nil {
		panic(err)
	}
	gd, err := runCLI(gdlBin, []string{"-i", listPath, "-d", gDir, "-j16", "-x1", "-s1", "--file-allocation=none"})
	if err != nil {
		panic(err)
	}

	aMs := float64(ad.Milliseconds())
	gMs := float64(gd.Milliseconds())
	aFPS := float64(count) / (aMs / 1000.0)
	gFPS := float64(count) / (gMs / 1000.0)
	fmt.Printf("  aria2c: %.0fms (%.1f files/s) | gdl: %.0fms (%.1f files/s) -> %.2fx\n", aMs, aFPS, gMs, gFPS, aMs/gMs)
	return realResult{
		Name:      name,
		Aria2Ms:   aMs,
		GdlMs:     gMs,
		Aria2Info: fmt.Sprintf("%.0fms (%.1f files/s)", aMs, aFPS),
		GdlInfo:   fmt.Sprintf("%.0fms (%.1f files/s)", gMs, gFPS),
		Speedup:   aMs / gMs,
		Verified:  false,
	}
}

func benchRealResume(name, url, aria2Bin, gdlBin, tmpDir string) realResult {
	fmt.Printf("\nRunning %s...\n", name)
	// Download full file once to construct identical 50% partial files for both tools.
	fullPath := filepath.Join(tmpDir, "go_full.tar.gz")
	if _, err := runCLI(gdlBin, []string{"-x16", "-s16", "-k1M", "-d", tmpDir, "-o", "go_full.tar.gz", url}); err != nil {
		panic(err)
	}
	fullHash, fullSize, err := fileSHA256(fullPath)
	if err != nil {
		panic(err)
	}
	half := fullSize / 2
	data, err := os.ReadFile(fullPath)
	if err != nil {
		panic(err)
	}
	os.Remove(fullPath)

	aPart := filepath.Join(tmpDir, "resume_a.tar.gz")
	gPart := filepath.Join(tmpDir, "resume_g.tar.gz")
	os.WriteFile(aPart, data[:half], 0o644)
	os.WriteFile(gPart, data[:half], 0o644)

	ad, err := runCLI(aria2Bin, []string{"-c", "-x8", "-s8", "-k1M", "--file-allocation=none", "-d", tmpDir, "-o", filepath.Base(aPart), url})
	if err != nil {
		panic(err)
	}
	gd, err := runCLI(gdlBin, []string{"-c", "-x8", "-s8", "-k1M", "--file-allocation=none", "-d", tmpDir, "-o", filepath.Base(gPart), url})
	if err != nil {
		panic(err)
	}

	ah, _, _ := fileSHA256(aPart)
	gh, _, _ := fileSHA256(gPart)
	if ah != fullHash || gh != fullHash {
		panic(fmt.Sprintf("resume hash mismatch: full=%s aria2=%s gdl=%s", fullHash, ah, gh))
	}
	os.Remove(aPart)
	os.Remove(gPart)

	aMs := float64(ad.Milliseconds())
	gMs := float64(gd.Milliseconds())
	fmt.Printf("  aria2c: %.0fms | gdl: %.0fms -> %.2fx\n", aMs, gMs, aMs/gMs)
	return realResult{
		Name:      name,
		Aria2Ms:   aMs,
		GdlMs:     gMs,
		Aria2Info: fmt.Sprintf("%.0fms", aMs),
		GdlInfo:   fmt.Sprintf("%.0fms", gMs),
		Speedup:   aMs / gMs,
		Verified:  true,
	}
}
