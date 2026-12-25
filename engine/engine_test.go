package engine

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/divyam234/gdl/checksum"
	"github.com/divyam234/gdl/ratelimit"
	"github.com/divyam234/gdl/state"
)

// --- MirrorSelector tests ---

func TestMirrorSelectorModesAndEdgeCases(t *testing.T) {
	t.Run("empty and single", func(t *testing.T) {
		empty := NewMirrorSelector(nil, "")
		if idx, uri := empty.Acquire(4); idx != -1 || uri != "" {
			t.Fatalf("empty Acquire = (%d, %q)", idx, uri)
		}
		// Out-of-bounds Release/Report are safe no-ops
		empty.Release(-1)
		empty.Release(5)
		empty.ReportSpeed(0, 100, 1000)
		empty.ReportFailure(0)

		single := NewMirrorSelector([]string{"http://a"}, "adaptive")
		idx, uri := single.Acquire(1)
		if idx != 0 || uri != "http://a" {
			t.Fatalf("single Acquire = (%d, %q)", idx, uri)
		}
		single.Release(0)
		single.Release(0) // extra release does not go negative
		if snap := single.Snapshot(); snap[0].ActiveConns != 0 {
			t.Fatalf("ActiveConns = %d, want 0", snap[0].ActiveConns)
		}
	})

	t.Run("inorder round-robin cooldown and busy fallback", func(t *testing.T) {
		sel := NewMirrorSelector([]string{"http://m0", "http://m1", "http://m2"}, "inorder")
		i0, _ := sel.Acquire(1)
		i1, _ := sel.Acquire(1)
		i2, _ := sel.Acquire(1)
		if i0 != 0 || i1 != 1 || i2 != 2 {
			t.Fatalf("inorder sequence = %d,%d,%d", i0, i1, i2)
		}
		// All at maxPerServer=1 -> fallback still picks next cursor
		i3, _ := sel.Acquire(1)
		if i3 != 0 {
			t.Fatalf("busy fallback = %d, want 0", i3)
		}
		sel.Release(0)
		sel.Release(0)
		sel.Release(1)
		sel.Release(2)

		// Put m0 on cooldown -> skipped in favor of m1
		sel.ReportFailure(0)
		next, _ := sel.Acquire(4)
		if next == 0 {
			t.Fatalf("expected cooldown mirror 0 to be skipped, got %d", next)
		}
	})

	t.Run("adaptive probing EWMA scoring and failure recovery", func(t *testing.T) {
		sel := NewMirrorSelector([]string{"http://slow", "http://fast", "http://broken"}, "adaptive")
		// Probes untested mirrors first
		a, _ := sel.Acquire(4)
		b, _ := sel.Acquire(4)
		c, _ := sel.Acquire(4)
		if a != 0 || b != 1 || c != 2 {
			t.Fatalf("probe order = %d,%d,%d", a, b, c)
		}
		sel.ReportSpeed(0, 1000, 100_000)
		sel.ReportSpeed(1, 50000, 5_000_000)
		sel.ReportSpeed(1, 50000, 7_000_000) // triggers EWMA smoothing branch
		sel.ReportFailure(2)
		sel.Release(0)
		sel.Release(1)
		sel.Release(2)

		if best := sel.BestSpeed(); best < 5_000_000 {
			t.Fatalf("BestSpeed = %v", best)
		}
		// Adaptive should pick fast mirror (1)
		picked, _ := sel.Acquire(4)
		if picked != 1 {
			t.Fatalf("adaptive picked %d, want 1 (fast)", picked)
		}
		sel.Release(picked)

		// Put all mirrors on cooldown -> falls back to least-loaded
		sel.ReportFailure(0)
		sel.ReportFailure(1)
		idx, _ := sel.Acquire(1)
		if idx < 0 || idx > 2 {
			t.Fatalf("cooldown fallback invalid idx %d", idx)
		}
	})

	t.Run("concurrent race safety", func(t *testing.T) {
		sel := NewMirrorSelector([]string{"http://a", "http://b", "http://c"}, "adaptive")
		var wg sync.WaitGroup
		for g := 0; g < 16; g++ {
			wg.Add(1)
			go func(id int) {
				defer wg.Done()
				for i := 0; i < 50; i++ {
					idx, _ := sel.Acquire(4)
					if i%5 == 0 {
						sel.ReportFailure(idx)
					} else {
						sel.ReportSpeed(idx, 4096, float64(1000*(id+1)))
					}
					_ = sel.BestSpeed()
					_ = sel.Snapshot()
					sel.Release(idx)
				}
			}(g)
		}
		wg.Wait()
	})
}

// --- Scheduler tests ---

func TestSchedulerWorkStealingAndCompletion(t *testing.T) {
	t.Run("defaults and zero missing", func(t *testing.T) {
		sc := NewScheduler(0, 0, 0, nil, nil)
		if !sc.Done() || sc.ClaimFirst() != nil || sc.ClaimNext() != nil || sc.ActiveCount() != 0 {
			t.Fatal("empty scheduler invariants violated")
		}
	})

	t.Run("work stealing 4KiB alignment and partial requeue", func(t *testing.T) {
		total := int64(4 << 20) // 4 MiB
		sc := NewScheduler(total, 256<<10, 1, []state.Range{{Start: 0, End: total}}, nil)

		seg0 := sc.ClaimFirst()
		if seg0 == nil || seg0.Start != 0 || seg0.End() != total {
			t.Fatalf("seg0 = %+v", seg0)
		}
		if sc.ActiveCount() != 1 {
			t.Fatalf("ActiveCount = %d", sc.ActiveCount())
		}
		// Advance 64 KiB
		seg0.Advance(64 << 10)
		if seg0.Offset() != 64<<10 {
			t.Fatalf("Offset = %d", seg0.Offset())
		}

		// Steal from seg0
		stolen := sc.ClaimNext()
		if stolen == nil {
			t.Fatal("expected work-stealing to succeed")
		}
		if stolen.Start%4096 != 0 {
			t.Fatalf("stolen start %d not 4KiB aligned", stolen.Start)
		}
		if seg0.End() != stolen.Start || stolen.End() != total {
			t.Fatalf("split mismatch: seg0=[%d,%d), stolen=[%d,%d)", seg0.Start, seg0.End(), stolen.Start, stolen.End())
		}

		// Check CompletedRanges includes in-flight progress
		cr := sc.CompletedRanges()
		if len(cr) != 1 || cr[0] != (state.Range{Start: 0, End: 64 << 10}) {
			t.Fatalf("in-flight CompletedRanges = %+v", cr)
		}

		// Complete stolen only partially -> remainder requeued at front
		halfStolen := (stolen.End() - stolen.Start) / 2
		stolen.Advance(halfStolen)
		sc.Complete(stolen)

		requeued := sc.ClaimNext()
		if requeued == nil || requeued.Start != stolen.Start+halfStolen || requeued.End() != total {
			t.Fatalf("requeued = %+v", requeued)
		}

		// Finish seg0 (with slight overshoot to test clamping) and requeued
		seg0.Advance(seg0.Remaining() + 100)
		if seg0.Remaining() != 0 {
			t.Fatalf("Remaining after overshoot = %d", seg0.Remaining())
		}
		sc.Complete(seg0)
		requeued.Advance(requeued.Remaining())
		sc.Complete(requeued)

		if !sc.Done() {
			t.Fatal("expected scheduler Done")
		}
		final := sc.CompletedRanges()
		if len(final) != 1 || final[0] != (state.Range{Start: 0, End: total}) {
			t.Fatalf("final CompletedRanges = %+v", final)
		}
	})

	t.Run("concurrent workers stress", func(t *testing.T) {
		total := int64(8 << 20)
		sc := NewScheduler(total, 128<<10, 4, []state.Range{{Start: 0, End: total}}, nil)
		var wg sync.WaitGroup
		for w := 0; w < 8; w++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for {
					seg := sc.ClaimNext()
					if seg == nil {
						return
					}
					for seg.Offset() < seg.End() {
						step := int64(16 << 10)
						rem := seg.End() - seg.Offset()
						if rem <= 0 {
							break
						}
						if step > rem {
							step = rem
						}
						seg.Advance(step)
					}
					sc.Complete(seg)
				}
			}()
		}
		wg.Wait()
		if !sc.Done() {
			t.Fatal("scheduler not done after concurrent workers")
		}
		got := sc.CompletedRanges()
		if len(got) != 1 || got[0] != (state.Range{Start: 0, End: total}) {
			t.Fatalf("concurrent CompletedRanges = %+v", got)
		}
	})
}

// --- Cookies & Netrc tests ---

func TestCookiesAndNetrc(t *testing.T) {
	dir := t.TempDir()

	// Empty path returns empty jar
	jar, err := LoadCookiesFile("")
	if err != nil || jar == nil {
		t.Fatalf("LoadCookiesFile('') = %v, %v", jar, err)
	}
	// Missing file returns error
	if _, err := LoadCookiesFile(filepath.Join(dir, "missing.txt")); err == nil {
		t.Fatal("expected error for missing cookies file")
	}

	cookiePath := filepath.Join(dir, "cookies.txt")
	futureExp := time.Now().Add(24 * time.Hour).Unix()
	content := fmt.Sprintf(`# Netscape HTTP Cookie File
# Comment line
malformed	line
.example.com	TRUE	/	FALSE	%d	session	abc123
#HttpOnly_secure.example.com	FALSE	/api	TRUE	%d	token	xyz789
`, futureExp, futureExp)
	if err := os.WriteFile(cookiePath, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	jar, err = LoadCookiesFile(cookiePath)
	if err != nil {
		t.Fatalf("LoadCookiesFile error: %v", err)
	}
	u1, _ := url.Parse("http://example.com/")
	c1 := jar.Cookies(u1)
	if len(c1) != 1 || c1[0].Name != "session" || c1[0].Value != "abc123" {
		t.Fatalf("http cookies = %+v", c1)
	}
	u2, _ := url.Parse("https://secure.example.com/api/v1")
	c2 := jar.Cookies(u2)
	if len(c2) != 2 {
		t.Fatalf("https cookies = %+v, want 2 (domain + host)", c2)
	}

	// SaveCookiesFile no-ops and round-trip with deduplication
	if err := SaveCookiesFile("", jar, nil); err != nil {
		t.Fatalf("SaveCookiesFile empty path: %v", err)
	}
	if err := SaveCookiesFile(filepath.Join(dir, "noop.txt"), nil, nil); err != nil {
		t.Fatalf("SaveCookiesFile nil jar: %v", err)
	}
	savedPath := filepath.Join(dir, "saved.txt")
	if err := SaveCookiesFile(savedPath, jar, []string{"http://example.com/", "http://example.com/dup", "https://secure.example.com/api/v1"}); err != nil {
		t.Fatalf("SaveCookiesFile error: %v", err)
	}
	reloaded, err := LoadCookiesFile(savedPath)
	if err != nil {
		t.Fatalf("reload saved cookies: %v", err)
	}
	if got := reloaded.Cookies(u1); len(got) != 1 || got[0].Value != "abc123" {
		t.Fatalf("reloaded cookies = %+v", got)
	}

	// Netrc tests
	var nilNetrc *Netrc
	if _, _, ok := nilNetrc.Lookup("example.com"); ok {
		t.Fatal("nil Netrc.Lookup should return false")
	}
	missingNetrc, err := LoadNetrc(filepath.Join(dir, "no-netrc"))
	if err != nil {
		t.Fatalf("missing netrc should not error, got %v", err)
	}
	if _, _, ok := missingNetrc.Lookup("example.com"); ok {
		t.Fatal("empty netrc should not match")
	}

	netrcPath := filepath.Join(dir, ".netrc")
	netrcData := `# comment
machine Files.Example.COM
  login alice
  password s3cr3t
  account acct1
  macdef init

default
  login guest
  password anon
`
	if err := os.WriteFile(netrcPath, []byte(netrcData), 0o600); err != nil {
		t.Fatal(err)
	}
	nrc, err := LoadNetrc(netrcPath)
	if err != nil {
		t.Fatalf("LoadNetrc error: %v", err)
	}
	if u, p, ok := nrc.Lookup("files.example.com"); !ok || u != "alice" || p != "s3cr3t" {
		t.Fatalf("Lookup(files.example.com) = (%q, %q, %v)", u, p, ok)
	}
	if u, p, ok := nrc.Lookup("other.example.org"); !ok || u != "guest" || p != "anon" {
		t.Fatalf("Lookup(default) = (%q, %q, %v)", u, p, ok)
	}
}

// --- Transport & PreallocateFile tests ---

func TestTransportAndPrealloc(t *testing.T) {
	// Default + ForceHTTP1 + MinTLS versions
	for _, tc := range []struct {
		ver  string
		want uint16
	}{
		{"", tls.VersionTLS12},
		{"TLSv1.1", tls.VersionTLS11},
		{"TLSv1.2", tls.VersionTLS12},
		{"TLSv1.3", tls.VersionTLS13},
	} {
		tr, err := BuildTransport(TransportConfig{
			CheckCertificate: true,
			MinTLSVersion:    tc.ver,
			DisableIPv6:      true,
			ForceHTTP1:       true,
		})
		if err != nil {
			t.Fatalf("BuildTransport(%q) error: %v", tc.ver, err)
		}
		if tr.TLSClientConfig.MinVersion != tc.want {
			t.Fatalf("MinVersion(%q) = %x, want %x", tc.ver, tr.TLSClientConfig.MinVersion, tc.want)
		}
		if tr.ForceAttemptHTTP2 {
			t.Fatal("ForceHTTP1 should disable ForceAttemptHTTP2")
		}
	}

	// Bad CA cert & invalid PEM & bad client cert/key
	dir := t.TempDir()
	if _, err := BuildTransport(TransportConfig{CACertPath: filepath.Join(dir, "missing.pem")}); err == nil {
		t.Fatal("expected error for missing CA cert")
	}
	badPEM := filepath.Join(dir, "bad.pem")
	_ = os.WriteFile(badPEM, []byte("not a cert"), 0o644)
	if _, err := BuildTransport(TransportConfig{CACertPath: badPEM}); err == nil {
		t.Fatal("expected error for invalid CA PEM")
	}
	if _, err := BuildTransport(TransportConfig{ClientCertPath: badPEM, ClientKeyPath: badPEM}); err == nil {
		t.Fatal("expected error for invalid client cert/key")
	}

	// Proxy routing & NoProxy
	pf := buildProxyFunc(TransportConfig{
		HTTPProxy:        "proxy.local:8080",
		HTTPProxyUser:    "hu",
		HTTPProxyPasswd:  "hp",
		HTTPSProxy:       "https://sproxy.local:8443",
		HTTPSProxyUser:   "su",
		HTTPSProxyPasswd: "sp",
		AllProxy:         "all.local:3128",
		NoProxy:          "internal.corp, localhost",
	})
	reqHTTP, _ := http.NewRequest("GET", "http://example.com/a", nil)
	pu, err := pf(reqHTTP)
	if err != nil || pu.Host != "proxy.local:8080" || pu.User.Username() != "hu" {
		t.Fatalf("http proxy = %v, %v", pu, err)
	}
	reqHTTPS, _ := http.NewRequest("GET", "https://example.com/a", nil)
	pu, err = pf(reqHTTPS)
	if err != nil || pu.Host != "sproxy.local:8443" || pu.User.Username() != "su" {
		t.Fatalf("https proxy = %v, %v", pu, err)
	}
	reqNoProxy, _ := http.NewRequest("GET", "https://sub.internal.corp/a", nil)
	if pu, err := pf(reqNoProxy); err != nil || pu != nil {
		t.Fatalf("NoProxy should return nil, got %v, %v", pu, err)
	}

	// Wildcard NoProxy
	pfStar := buildProxyFunc(TransportConfig{AllProxy: "all.local:3128", NoProxy: "*"})
	if pu, err := pfStar(reqHTTP); err != nil || pu != nil {
		t.Fatalf("NoProxy * should return nil, got %v, %v", pu, err)
	}

	// PreallocateFile modes
	for _, mode := range []string{"none", "trunc", "falloc", "prealloc", "unknown-mode"} {
		f, err := os.Create(filepath.Join(dir, "pre_"+mode+".bin"))
		if err != nil {
			t.Fatal(err)
		}
		if err := PreallocateFile(f, 16384, mode); err != nil {
			t.Errorf("PreallocateFile(%s) error: %v", mode, err)
		}
		_ = f.Close()
	}
	// size <= 0 is no-op
	f0, _ := os.Create(filepath.Join(dir, "zero.bin"))
	if err := PreallocateFile(f0, 0, "falloc"); err != nil {
		t.Fatalf("PreallocateFile(0) error: %v", err)
	}
	_ = f0.Close()
}

// --- Engine Execute HTTP/HTTPS scenarios ---

func TestExecuteValidationAndDryRun(t *testing.T) {
	if _, err := Execute(context.Background(), JobConfig{}); err == nil {
		t.Fatal("expected error for empty URIs")
	}
	// magnet: URIs are rejected by the HTTP engine (handled by bt package);
	// http(s)://...torrent URLs are allowed through so --follow-torrent=false works.
	for _, bad := range []string{"magnet:?xt=urn:btih:abc"} {
		if _, err := Execute(context.Background(), JobConfig{URIs: []string{bad}}); !errors.Is(err, ErrTorrentUnsupported) {
			t.Fatalf("Execute(%q) = %v, want ErrTorrentUnsupported", bad, err)
		}
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/ok":
			w.Header().Set("ETag", `"v1"`)
			w.Header().Set("Last-Modified", "Mon, 02 Jan 2006 15:04:05 GMT")
			w.Header().Set("Content-Length", "12345")
			w.WriteHeader(http.StatusOK)
		case "/304":
			w.WriteHeader(http.StatusNotModified)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	res, err := Execute(context.Background(), JobConfig{URIs: []string{srv.URL + "/ok"}, Dir: t.TempDir(), DryRun: true})
	if err != nil {
		t.Fatalf("DryRun /ok error: %v", err)
	}
	if res.TotalBytes != 12345 || res.ETag != `"v1"` {
		t.Fatalf("DryRun res = %+v", res)
	}

	res304, err := Execute(context.Background(), JobConfig{URIs: []string{srv.URL + "/304"}, Dir: t.TempDir(), DryRun: true})
	if err != nil || !res304.NotModified {
		t.Fatalf("DryRun 304 = %+v, %v", res304, err)
	}

	_, err = Execute(context.Background(), JobConfig{URIs: []string{srv.URL + "/404"}, Dir: t.TempDir(), DryRun: true})
	var httpErr *HTTPStatusError
	if !errors.As(err, &httpErr) || httpErr.StatusCode != 404 {
		t.Fatalf("DryRun 404 err = %v", err)
	}
}

func TestExecuteSingleStreamFeatures(t *testing.T) {
	payload := []byte("hello world from gdl single-stream test payload!")
	sum := sha256.Sum256(payload)
	spec := checksum.Spec{Algorithm: "sha-256", Digest: hex.EncodeToString(sum[:])}
	remoteMod := time.Date(2024, 5, 10, 12, 0, 0, 0, time.UTC)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/gzip":
			if !strings.Contains(r.Header.Get("Accept-Encoding"), "gzip") {
				t.Errorf("expected gzip Accept-Encoding")
			}
			w.Header().Set("Content-Encoding", "gzip")
			gz := gzip.NewWriter(w)
			_, _ = gz.Write(payload)
			_ = gz.Close()
		case "/chunked":
			// No Content-Length, no Accept-Ranges
			flusher, _ := w.(http.Flusher)
			_, _ = w.Write(payload[:15])
			if flusher != nil {
				flusher.Flush()
			}
			_, _ = w.Write(payload[15:])
		case "/headers":
			u, p, ok := r.BasicAuth()
			if !ok || u != "bob" || p != "pw" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			if r.Header.Get("X-Custom") != "val1" || r.Header.Get("Referer") == "" || r.Header.Get("Cache-Control") != "no-cache" {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			w.Header().Set("Content-Disposition", `attachment; filename="from-disp.dat"`)
			w.Header().Set("Last-Modified", remoteMod.Format(http.TimeFormat))
			w.Header().Set("Content-Length", strconv.Itoa(len(payload)))
			_, _ = w.Write(payload)
		case "/cond":
			if r.Header.Get("If-Modified-Since") != "" {
				w.WriteHeader(http.StatusNotModified)
				return
			}
			_, _ = w.Write(payload)
		}
	}))
	defer srv.Close()

	t.Run("gzip and checksum", func(t *testing.T) {
		dir := t.TempDir()
		res, err := Execute(context.Background(), JobConfig{
			URIs:       []string{srv.URL + "/gzip"},
			Dir:        dir,
			Out:        "gz.txt",
			AcceptGzip: true,
			Checksum:   spec,
		})
		if err != nil {
			t.Fatalf("gzip download error: %v", err)
		}
		got, _ := os.ReadFile(res.OutPath)
		if !bytes.Equal(got, payload) {
			t.Fatalf("gzip content = %q", got)
		}
	})

	t.Run("chunked unknown length", func(t *testing.T) {
		dir := t.TempDir()
		res, err := Execute(context.Background(), JobConfig{
			URIs: []string{srv.URL + "/chunked"},
			Dir:  dir,
			Out:  "chunked.txt",
		})
		if err != nil {
			t.Fatalf("chunked error: %v", err)
		}
		got, _ := os.ReadFile(res.OutPath)
		if !bytes.Equal(got, payload) {
			t.Fatalf("chunked content = %q", got)
		}
	})

	t.Run("headers auth content-disposition remote-time and auto-rename", func(t *testing.T) {
		dir := t.TempDir()
		hdr := http.Header{}
		hdr.Set("X-Custom", "val1")
		res, err := Execute(context.Background(), JobConfig{
			URIs:           []string{srv.URL + "/headers"},
			Dir:            dir,
			Headers:        hdr,
			HTTPUser:       "bob",
			HTTPPasswd:     "pw",
			Referer:        "*",
			NoCache:        true,
			RemoteTime:     true,
			AutoFileRename: true,
		})
		if err != nil {
			t.Fatalf("headers download error: %v", err)
		}
		if filepath.Base(res.OutPath) != "from-disp.dat" {
			t.Fatalf("Content-Disposition filename = %q", res.OutPath)
		}
		fi, err := os.Stat(res.OutPath)
		if err != nil {
			t.Fatal(err)
		}
		if !fi.ModTime().UTC().Equal(remoteMod) {
			t.Fatalf("RemoteTime mtime = %v, want %v", fi.ModTime().UTC(), remoteMod)
		}

		// Second download with AutoFileRename creates from-disp.dat.1
		res2, err := Execute(context.Background(), JobConfig{
			URIs:           []string{srv.URL + "/headers"},
			Dir:            dir,
			Headers:        hdr,
			HTTPUser:       "bob",
			HTTPPasswd:     "pw",
			Referer:        "*",
			NoCache:        true,
			AutoFileRename: true,
		})
		if err != nil {
			t.Fatalf("second download error: %v", err)
		}
		if filepath.Base(res2.OutPath) != "from-disp.1.dat" {
			t.Fatalf("AutoFileRename = %q, want from-disp.1.dat", res2.OutPath)
		}
	})

	t.Run("conditional-get 304", func(t *testing.T) {
		dir := t.TempDir()
		existing := filepath.Join(dir, "cond.dat")
		_ = os.WriteFile(existing, payload, 0o644)
		res, err := Execute(context.Background(), JobConfig{
			URIs:           []string{srv.URL + "/cond"},
			Dir:            dir,
			Out:            "cond.dat",
			ConditionalGet: true,
		})
		if err != nil || !res.NotModified {
			t.Fatalf("ConditionalGet = %+v, %v", res, err)
		}
	})
}

func TestExecuteMultiSegmentWorkStealingResumeAndRetries(t *testing.T) {
	// 2 MiB deterministic payload
	payload := make([]byte, 2<<20)
	for i := range payload {
		payload[i] = byte((i*31 + 17) & 0xff)
	}
	sum := sha256.Sum256(payload)
	spec := checksum.Spec{Algorithm: "sha-256", Digest: hex.EncodeToString(sum[:])}

	var transientCount atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/flaky" {
			if transientCount.Add(1) <= 2 {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
		}
		if r.URL.Path == "/404" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		http.ServeContent(w, r, "blob.bin", time.Now(), bytes.NewReader(payload))
	}))
	defer srv.Close()

	t.Run("multi-segment with retries and progress callback", func(t *testing.T) {
		dir := t.TempDir()
		var progressCalls atomic.Int32
		res, err := Execute(context.Background(), JobConfig{
			URIs:          []string{srv.URL + "/flaky"},
			Dir:           dir,
			Out:           "blob.bin",
			Split:         4,
			MinSplitSize:  256 << 10,
			MaxTries:      5,
			RetryWait:     10 * time.Millisecond,
			Checksum:      spec,
			RemoveControl: true,
			ProgressTick:  10 * time.Millisecond,
			OnProgress: func(s ProgressSnapshot) {
				progressCalls.Add(1)
			},
		})
		if err != nil {
			t.Fatalf("multi-segment error: %v", err)
		}
		if res.TotalBytes != int64(len(payload)) {
			t.Fatalf("TotalBytes = %d", res.TotalBytes)
		}
		got, _ := os.ReadFile(res.OutPath)
		if !bytes.Equal(got, payload) {
			t.Fatal("multi-segment payload mismatch")
		}
		if _, err := os.Stat(state.ControlPath(res.OutPath)); !os.IsNotExist(err) {
			t.Fatal("control file should be removed after completion")
		}
	})

	for _, tc := range []struct {
		name     string
		ctrlPath func(string) string
	}{
		{"resume from default .gdl control file with gaps", state.ControlPath},
		{"resume from .aria2 control file with gaps", state.Aria2ControlPath},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			outPath := filepath.Join(dir, "resumed.bin")
			// Pre-populate first 512 KiB and last 512 KiB, leaving middle 1 MiB missing
			f, err := os.Create(outPath)
			if err != nil {
				t.Fatal(err)
			}
			_ = f.Truncate(int64(len(payload)))
			_, _ = f.WriteAt(payload[:512<<10], 0)
			_, _ = f.WriteAt(payload[1536<<10:], 1536<<10)
			_ = f.Close()

			cf := &state.ControlFile{
				PieceLength: 512 << 10,
				TotalSize:   int64(len(payload)),
				Completed: []state.Range{
					{Start: 0, End: 512 << 10},
					{Start: 1536 << 10, End: int64(len(payload))},
				},
			}
			cp := tc.ctrlPath(outPath)
			if err := state.Save(cp, cf); err != nil {
				t.Fatal(err)
			}

			res, err := Execute(context.Background(), JobConfig{
				URIs:          []string{srv.URL + "/ok"},
				Dir:           dir,
				Out:           "resumed.bin",
				Split:         4,
				MinSplitSize:  256 << 10,
				Continue:      true,
				RemoveControl: true,
				Checksum:      spec,
			})
			if err != nil {
				t.Fatalf("resume error: %v", err)
			}
			if !res.Resumed {
				t.Fatal("expected Resumed=true")
			}
			if _, err := os.Stat(cp); !os.IsNotExist(err) {
				t.Fatalf("expected control file %s to be removed after completion", cp)
			}
			got, _ := os.ReadFile(outPath)
			if !bytes.Equal(got, payload) {
				t.Fatal("resumed payload mismatch")
			}
		})
	}

	t.Run("plain partial file resume and 416 already complete", func(t *testing.T) {
		dir := t.TempDir()
		outPath := filepath.Join(dir, "plain.bin")
		// Write first 1 MiB without .aria2 control file
		if err := os.WriteFile(outPath, payload[:1<<20], 0o644); err != nil {
			t.Fatal(err)
		}
		res, err := Execute(context.Background(), JobConfig{
			URIs:     []string{srv.URL + "/ok"},
			Dir:      dir,
			Out:      "plain.bin",
			Split:    1,
			Continue: true,
			Checksum: spec,
		})
		if err != nil || !res.Resumed {
			t.Fatalf("plain resume = %+v, %v", res, err)
		}
		got, _ := os.ReadFile(outPath)
		if !bytes.Equal(got, payload) {
			t.Fatal("plain resumed content mismatch")
		}

		// Calling again with Continue=true hits 416 -> already complete fast path
		res416, err := Execute(context.Background(), JobConfig{
			URIs:     []string{srv.URL + "/ok"},
			Dir:      dir,
			Out:      "plain.bin",
			Split:    1,
			Continue: true,
			Checksum: spec,
		})
		if err != nil || res416.TotalBytes != int64(len(payload)) {
			t.Fatalf("416 already complete = %+v, %v", res416, err)
		}
	})

	t.Run("mirror failover from broken mirror to healthy mirror", func(t *testing.T) {
		dir := t.TempDir()
		res, err := Execute(context.Background(), JobConfig{
			URIs:         []string{srv.URL + "/404", srv.URL + "/ok"},
			Dir:          dir,
			Out:          "failover.bin",
			Split:        2,
			MinSplitSize: 512 << 10,
			MaxTries:     3,
			RetryWait:    5 * time.Millisecond,
			Checksum:     spec,
		})
		if err != nil {
			t.Fatalf("mirror failover error: %v", err)
		}
		got, _ := os.ReadFile(res.OutPath)
		if !bytes.Equal(got, payload) {
			t.Fatal("failover content mismatch")
		}
	})

	t.Run("TLS server with custom CA cert and rate limiter", func(t *testing.T) {
		tlsSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.ServeContent(w, r, "tls.bin", time.Now(), bytes.NewReader(payload[:65536]))
		}))
		defer tlsSrv.Close()

		dir := t.TempDir()
		caPath := filepath.Join(dir, "ca.pem")
		pemBytes := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: tlsSrv.Certificate().Raw})
		if err := os.WriteFile(caPath, pemBytes, 0o644); err != nil {
			t.Fatal(err)
		}
		tr, err := BuildTransport(TransportConfig{
			CheckCertificate: true,
			CACertPath:       caPath,
		})
		if err != nil {
			t.Fatalf("BuildTransport with custom CA: %v", err)
		}
		res, err := Execute(context.Background(), JobConfig{
			URIs:          []string{tlsSrv.URL + "/tls.bin"},
			Dir:           dir,
			Out:           "tls.bin",
			HTTP1Client:   &http.Client{Transport: tr},
			GlobalLimiter: ratelimit.New(5 << 20),
			JobLimiter:    ratelimit.New(5 << 20),
		})
		if err != nil {
			t.Fatalf("TLS custom CA download error: %v", err)
		}
		if res.TotalBytes != 65536 {
			t.Fatalf("TLS TotalBytes = %d", res.TotalBytes)
		}
	})
}

func TestExecuteResumeContentDisposition(t *testing.T) {
	const total = 2 << 20 // 2 MiB
	payload := make([]byte, total)
	for i := range payload {
		payload[i] = byte((i*31 + 7) & 0xff)
	}
	modTime := time.Now().UTC().Truncate(time.Second)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Disposition", `attachment; filename="final-name.bin"`)
		http.ServeContent(w, r, "final-name.bin", modTime, bytes.NewReader(payload))
	}))
	defer srv.Close()

	dir := t.TempDir()
	outPath := filepath.Join(dir, "final-name.bin")
	// Pre-populate the first 1 MiB and its .gdl control file, simulating a paused download
	// where the caller still only has the original URL (/get?id=1) and Out == "".
	if err := os.WriteFile(outPath, payload[:1<<20], 0o644); err != nil {
		t.Fatal(err)
	}
	if err := state.Save(state.ControlPath(outPath), &state.ControlFile{
		URIs:      []string{srv.URL + "/get?id=1"},
		OutPath:   outPath,
		TotalSize: total,
		Completed: []state.Range{{Start: 0, End: 1 << 20}},
	}); err != nil {
		t.Fatal(err)
	}

	res, err := Execute(context.Background(), JobConfig{
		URIs:          []string{srv.URL + "/get?id=1"},
		Dir:           dir,
		Split:         2,
		MinSplitSize:  512 << 10,
		Continue:      true,
		RemoveControl: true,
	})
	if err != nil {
		t.Fatalf("Execute resume failed: %v", err)
	}
	if !res.Resumed {
		t.Fatal("expected Resumed=true")
	}
	if res.Downloaded != 1<<20 {
		t.Fatalf("Downloaded = %d, want %d (remaining half only)", res.Downloaded, 1<<20)
	}
	got, err := os.ReadFile(outPath)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, payload) {
		t.Fatal("resumed file content mismatch")
	}
}

func TestMultiMirror509And403Failover(t *testing.T) {
	const total = 1 << 20 // 1 MiB
	payload := make([]byte, total)
	for i := range payload {
		payload[i] = byte((i*17 + 3) & 0xff)
	}
	modTime := time.Now().UTC().Truncate(time.Second)

	t.Run("healthy mirror succeeds when second mirror always returns 509 under saturated maxPerServer", func(t *testing.T) {
		var badHits atomic.Int32
		badSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			badHits.Add(1)
			w.WriteHeader(509) // Bandwidth Limit Exceeded
		}))
		defer badSrv.Close()

		goodSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			// Hold connection briefly so goodSrv stays saturated at MaxConnPerServ=1 while extra workers run.
			time.Sleep(25 * time.Millisecond)
			http.ServeContent(w, r, "archive.bin", modTime, bytes.NewReader(payload))
		}))
		defer goodSrv.Close()

		dir := t.TempDir()
		res, err := Execute(context.Background(), JobConfig{
			URIs:           []string{badSrv.URL + "/archive.bin", goodSrv.URL + "/archive.bin"},
			Dir:            dir,
			Out:            "archive.bin",
			Split:          4,
			MaxConnPerServ: 1,
			MinSplitSize:   128 << 10,
			MaxTries:       3,
			RetryWait:      5 * time.Millisecond,
			URISelector:    "adaptive",
		})
		if err != nil {
			t.Fatalf("expected failover to healthy mirror, got error: %v", err)
		}
		if res.TotalBytes != total {
			t.Fatalf("TotalBytes = %d, want %d", res.TotalBytes, total)
		}
		got, err := os.ReadFile(res.OutPath)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(got, payload) {
			t.Fatal("downloaded payload mismatch")
		}
		if hits := badHits.Load(); hits > 3 {
			t.Fatalf("bad 509 mirror hit %d times, expected <= 3 due to cooldown sidelining", hits)
		}
	})

	t.Run("healthy mirror succeeds when second mirror returns non-retryable 403", func(t *testing.T) {
		badSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusForbidden)
		}))
		defer badSrv.Close()

		goodSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			time.Sleep(15 * time.Millisecond)
			http.ServeContent(w, r, "archive.bin", modTime, bytes.NewReader(payload))
		}))
		defer goodSrv.Close()

		dir := t.TempDir()
		res, err := Execute(context.Background(), JobConfig{
			URIs:           []string{goodSrv.URL + "/archive.bin", badSrv.URL + "/archive.bin"},
			Dir:            dir,
			Out:            "archive403.bin",
			Split:          4,
			MaxConnPerServ: 1,
			MinSplitSize:   128 << 10,
			MaxTries:       2,
			RetryWait:      5 * time.Millisecond,
			RetryOn403:     false,
		})
		if err != nil {
			t.Fatalf("expected failover around 403 mirror, got error: %v", err)
		}
		got, err := os.ReadFile(res.OutPath)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(got, payload) {
			t.Fatal("downloaded payload mismatch")
		}
	})

	t.Run("all mirrors returning 509 fails cleanly after MaxTries", func(t *testing.T) {
		bad1 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(509)
		}))
		defer bad1.Close()
		bad2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(509)
		}))
		defer bad2.Close()

		_, err := Execute(context.Background(), JobConfig{
			URIs:      []string{bad1.URL + "/a.bin", bad2.URL + "/a.bin"},
			Dir:       t.TempDir(),
			Out:       "fail.bin",
			Split:     2,
			MaxTries:  2,
			RetryWait: 5 * time.Millisecond,
		})
		var httpErr *HTTPStatusError
		if !errors.As(err, &httpErr) || httpErr.StatusCode != 509 {
			t.Fatalf("expected HTTP 509 error, got: %v", err)
		}
	})
}
