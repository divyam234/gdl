package engine

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/divyam234/gdl/checksum"
	"github.com/divyam234/gdl/state"
)

func TestExecuteIgnoredRangeFallback(t *testing.T) {
	payload := make([]byte, 256<<10)
	for i := range payload {
		payload[i] = byte(i*37 + i/251)
	}
	sum := sha256.Sum256(payload)
	for _, mode := range []string{"fresh", "control", "plain", "control-required", "plain-required", "transient", "cancelled", "forbidden"} {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			var fullRequests atomic.Int32
			var ignoredRequests atomic.Int32
			var once sync.Once
			nonzero := make(chan struct{})
			var mu sync.Mutex
			attempts := make(map[int64]int)
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("Authorization") != "Bearer test" {
					w.WriteHeader(http.StatusUnauthorized)
					return
				}
				w.Header().Set("Accept-Ranges", "bytes")
				rangeHeader := r.Header.Get("Range")
				if rangeHeader == "" {
					fullRequests.Add(1)
					if r.Header.Get("If-Range") != "" || r.Header.Get("If-None-Match") != "" {
						w.WriteHeader(http.StatusPreconditionFailed)
						return
					}
					w.Header().Set("Content-Length", fmt.Sprint(len(payload)))
					_, _ = w.Write(payload)
					return
				}
				var start, end int64
				_, _ = fmt.Sscanf(rangeHeader, "bytes=%d-%d", &start, &end)
				if start == 0 {
					// Keep the initial probe blocked until a different worker has
					// requested a nonzero segment. Fallback must cancel this body.
					w.Header().Set("Content-Length", fmt.Sprint(len(payload)))
					w.Header().Set("Content-Range", fmt.Sprintf("bytes 0-%d/%d", len(payload)-1, len(payload)))
					w.WriteHeader(http.StatusPartialContent)
					w.(http.Flusher).Flush()
					select {
					case <-nonzero:
						if mode != "transient" {
							<-r.Context().Done()
							return
						}
					case <-r.Context().Done():
						return
					}
					_, _ = w.Write(payload)
					return
				}
				once.Do(func() { close(nonzero) })
				if mode == "cancelled" {
					cancel()
					return
				}
				if mode == "forbidden" {
					w.WriteHeader(http.StatusForbidden)
					return
				}
				mu.Lock()
				attempts[start]++
				attempt := attempts[start]
				mu.Unlock()
				if mode == "transient" && attempt > 1 {
					w.Header().Set("Content-Length", fmt.Sprint(end-start+1))
					w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, len(payload)))
					w.WriteHeader(http.StatusPartialContent)
					_, _ = w.Write(payload[start : end+1])
					return
				}
				ignoredRequests.Add(1)
				w.Header().Set("Content-Length", fmt.Sprint(len(payload)))
				// Return deliberately incorrect bytes to ensure none of this
				// full-file response is ever written at a segment's offset.
				_, _ = w.Write(bytes.Repeat([]byte{0xee}, len(payload)))
			}))
			defer srv.Close()

			dir := t.TempDir()
			outPath := filepath.Join(dir, "file.bin")
			resumed := strings.HasPrefix(mode, "control") || strings.HasPrefix(mode, "plain")
			required := strings.HasSuffix(mode, "required") || mode == "fresh"
			if resumed {
				if err := os.WriteFile(outPath, payload[:4096], 0o600); err != nil {
					t.Fatal(err)
				}
				if strings.HasPrefix(mode, "control") {
					if err := state.Save(state.ControlPath(outPath), &state.ControlFile{
						TotalSize: int64(len(payload)), Completed: []state.Range{{Start: 0, End: 4096}},
					}); err != nil {
						t.Fatal(err)
					}
				}
			}
			headers := http.Header{"Authorization": {"Bearer test"}, "Range": {"bytes=999-"}, "If-Range": {"old-etag"}}
			res, err := Execute(ctx, JobConfig{
				URIs: []string{srv.URL + "/file.bin"}, Dir: dir, Out: "file.bin",
				Split: 4, MaxConnPerServ: 4, MinSplitSize: 4096, MaxTries: 2,
				RetryWait: time.Millisecond, Headers: headers,
				Continue: true, AlwaysResume: &required, RemoveControl: true,
				Checksum:         checksum.Spec{Algorithm: "sha-256", Digest: hex.EncodeToString(sum[:])},
				AutoSaveInterval: time.Millisecond, ProgressTick: time.Millisecond,
				OnProgress: func(ProgressSnapshot) {},
			})
			if mode == "cancelled" || mode == "forbidden" {
				if fullRequests.Load() != 0 {
					t.Fatal("cancellation and unrelated HTTP errors must not trigger fallback")
				}
				if mode == "cancelled" {
					if !errors.Is(err, context.Canceled) {
						t.Fatalf("cancelled error = %v", err)
					}
				} else {
					var statusErr *HTTPStatusError
					if !errors.As(err, &statusErr) || statusErr.StatusCode != http.StatusForbidden {
						t.Fatalf("forbidden error = %v", err)
					}
				}
				return
			}
			if resumed && required {
				if !errors.Is(err, errRangeIgnored) {
					t.Fatalf("resume-required error = %v", err)
				}
				if fullRequests.Load() != 0 {
					t.Fatal("must not restart a resume-required download")
				}
				got, readErr := os.ReadFile(outPath)
				if readErr != nil || !bytes.Equal(got, payload[:4096]) {
					t.Fatalf("resume-required download lost existing data: %v", readErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if ignoredRequests.Load() == 0 {
				t.Fatal("test did not exercise an ignored nonzero range")
			}
			wantFull := int32(1)
			if mode == "transient" {
				wantFull = 0
			}
			if fullRequests.Load() != wantFull {
				t.Fatalf("full stream requests = %d, want %d", fullRequests.Load(), wantFull)
			}
			if res.Resumed {
				t.Fatal("a fresh fallback must not report resumed")
			}
			got, err := os.ReadFile(res.OutPath)
			if err != nil || !bytes.Equal(got, payload) {
				t.Fatalf("downloaded bytes differ: %v", err)
			}
			if headers.Get("Range") != "bytes=999-" || headers.Get("If-Range") != "old-etag" {
				t.Fatal("fallback mutated caller headers")
			}
			for _, cp := range []string{state.ControlPath(outPath), state.Aria2ControlPath(outPath)} {
				if _, err := os.Stat(cp); !os.IsNotExist(err) {
					t.Fatalf("stale control file remains: %s (%v)", cp, err)
				}
			}
		})
	}
}
