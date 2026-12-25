package clipboard

import (
	"context"
	"sync"
	"testing"
	"time"
)

func TestExtractURLs(t *testing.T) {
	text := "Check https://example.com/file.zip, and https://example.com/file.zip! Also magnet:?xt=urn:btih:abcdef1234567890."
	urls := ExtractURLs(text)
	if len(urls) != 2 {
		t.Fatalf("expected 2 unique URLs, got %d: %v", len(urls), urls)
	}
	if urls[0] != "https://example.com/file.zip" {
		t.Fatalf("unexpected url[0]: %q", urls[0])
	}
	if urls[1] != "magnet:?xt=urn:btih:abcdef1234567890" {
		t.Fatalf("unexpected url[1]: %q", urls[1])
	}
}

func TestWatcherIgnoresInitialAndDeduplicates(t *testing.T) {
	var mu sync.Mutex
	cur := "https://stale.example.com/old.iso"
	var received [][]string

	w := NewWatcher(10*time.Millisecond, func(ctx context.Context) (string, error) {
		mu.Lock()
		defer mu.Unlock()
		return cur, nil
	}, func(urls []string) {
		received = append(received, urls)
	})

	// Initial poll seeds baseline without triggering
	if got := w.PollOnce(context.Background()); len(got) != 0 {
		t.Fatalf("expected initial poll to be ignored, got %v", got)
	}
	// Unchanged poll does nothing
	if got := w.PollOnce(context.Background()); len(got) != 0 {
		t.Fatalf("expected unchanged poll to be ignored, got %v", got)
	}

	// Copy new URL
	mu.Lock()
	cur = "download this: https://cdn.example.com/archive.7z"
	mu.Unlock()

	got := w.PollOnce(context.Background())
	if len(got) != 1 || got[0] != "https://cdn.example.com/archive.7z" {
		t.Fatalf("unexpected polled URLs: %v", got)
	}
	if len(received) != 1 {
		t.Fatalf("expected callback invoked once, got %d", len(received))
	}
}
