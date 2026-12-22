package ratelimit

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"
)

func TestLimiterUnlimitedAndNil(t *testing.T) {
	ctx := context.Background()

	var nilLimiter *Limiter
	if err := nilLimiter.Wait(ctx, 1<<20); err != nil {
		t.Fatalf("nil Limiter.Wait returned %v", err)
	}

	for _, rate := range []int64{0, -1, -5000} {
		l := New(rate)
		if l.Limit() != 0 {
			t.Fatalf("New(%d).Limit() = %d, want 0", rate, l.Limit())
		}
		start := time.Now()
		if err := l.Wait(ctx, 10<<20); err != nil {
			t.Fatalf("unlimited Wait returned %v", err)
		}
		if time.Since(start) > 50*time.Millisecond {
			t.Fatalf("unlimited Wait took too long: %v", time.Since(start))
		}
	}

	l := New(1024)
	if err := l.Wait(ctx, 0); err != nil {
		t.Fatalf("Wait(0) returned %v", err)
	}
	if err := l.Wait(ctx, -10); err != nil {
		t.Fatalf("Wait(-10) returned %v", err)
	}
}

func TestLimiterRateAccuracyAndBurstClamp(t *testing.T) {
	ctx := context.Background()

	// Rate > 64 KiB/s -> burst clamped to max(rate/4, 64 KiB)
	l := New(400_000) // 400 KB/s, starts with 0 tokens
	if l.Limit() != 400_000 {
		t.Fatalf("Limit() = %d, want 400000", l.Limit())
	}

	start := time.Now()
	// Consume 100 KB at 400 KB/s -> ~250ms expected
	if err := l.Wait(ctx, 100_000); err != nil {
		t.Fatalf("Wait(100000) error: %v", err)
	}
	elapsed := time.Since(start)
	if elapsed < 150*time.Millisecond {
		t.Fatalf("Wait(100000) at 400KB/s completed too fast: %v", elapsed)
	}

	// Small rate < 64 KiB/s -> burst capped to bytesPerSec
	low := New(16_384) // 16 KiB/s
	if low.Limit() != 16_384 {
		t.Fatalf("low.Limit() = %d", low.Limit())
	}
	start = time.Now()
	if err := low.Wait(ctx, 2048); err != nil {
		t.Fatalf("low.Wait error: %v", err)
	}
	if time.Since(start) < 60*time.Millisecond {
		t.Fatalf("low.Wait completed too fast: %v", time.Since(start))
	}
}

func TestLimiterContextCancellation(t *testing.T) {
	l := New(1024) // 1 KiB/s
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Millisecond)
	defer cancel()

	start := time.Now()
	err := l.Wait(ctx, 100_000) // would take ~100s
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected DeadlineExceeded, got %v", err)
	}
	if time.Since(start) > 500*time.Millisecond {
		t.Fatalf("Wait did not respect ctx cancellation promptly: %v", time.Since(start))
	}
}

func TestLimiterDynamicSetLimit(t *testing.T) {
	l := New(1024) // very slow
	ctx := context.Background()

	// Lower to unlimited while a goroutine is waiting
	done := make(chan error, 1)
	go func() {
		done <- l.Wait(ctx, 50_000)
	}()

	time.Sleep(25 * time.Millisecond)
	l.SetLimit(0) // unlock to unlimited
	if l.Limit() != 0 {
		t.Fatalf("Limit() after SetLimit(0) = %d", l.Limit())
	}

	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Wait after SetLimit(0) returned %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Wait did not unblock after SetLimit(0)")
	}

	// Tighten limit clamps tokens
	l.SetLimit(1_000_000)
	time.Sleep(50 * time.Millisecond)
	l.SetLimit(10_000)
	if l.Limit() != 10_000 {
		t.Fatalf("Limit() = %d, want 10000", l.Limit())
	}
	l.SetLimit(-50)
	if l.Limit() != 0 {
		t.Fatalf("Limit() after negative SetLimit = %d, want 0", l.Limit())
	}
}

func TestLimiterConcurrentRace(t *testing.T) {
	l := New(2_000_000) // 2 MB/s
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	var wg sync.WaitGroup
	for i := 0; i < 12; i++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for j := 0; j < 20; j++ {
				if err := l.Wait(ctx, 4096); err != nil {
					t.Errorf("worker %d Wait error: %v", id, err)
					return
				}
			}
		}(i)
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		for _, rate := range []int64{4_000_000, 1_500_000, 0, 5_000_000} {
			l.SetLimit(rate)
			_ = l.Limit()
			time.Sleep(5 * time.Millisecond)
		}
	}()
	wg.Wait()
}
