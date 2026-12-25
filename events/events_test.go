package events

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func TestEventsWebhookAndCommand(t *testing.T) {
	var mu sync.Mutex
	var got Payload
	var gotHeader string

	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		gotHeader = r.Header.Get("X-Custom-Token")
		_ = json.NewDecoder(r.Body).Decode(&got)
		w.WriteHeader(http.StatusOK)
	}))
	defer ts.Close()

	svc := NewService()
	wh, err := svc.Save(Hook{
		Name:    "Notify Webhook",
		Enabled: true,
		Event:   EventTaskComplete,
		Type:    "webhook",
		URL:     ts.URL,
		Headers: map[string]string{"X-Custom-Token": "secret-123"},
	})
	if err != nil {
		t.Fatalf("Save webhook: %v", err)
	}

	outFile := filepath.Join(t.TempDir(), "hook-out.txt")
	_, err = svc.Save(Hook{
		Name:    "Touch File",
		Enabled: true,
		Event:   EventTaskComplete,
		Type:    "command",
		Command: "/bin/sh",
		Args:    []string{"-c", "printf '%s|%s' \"$GDL_EVENT\" \"$GDL_GID\" > " + outFile},
	})
	if err != nil {
		t.Fatalf("Save command: %v", err)
	}

	errs := svc.Trigger(context.Background(), EventTaskComplete, Payload{
		GID:      "gid-42",
		Filename: "video.mp4",
		Path:     "/downloads/video.mp4",
	})
	if len(errs) != 0 {
		t.Fatalf("Trigger errors: %v", errs)
	}

	mu.Lock()
	if got.GID != "gid-42" || got.Event != EventTaskComplete || gotHeader != "secret-123" {
		mu.Unlock()
		t.Fatalf("unexpected webhook delivery: %+v header=%q", got, gotHeader)
	}
	mu.Unlock()

	raw, err := os.ReadFile(outFile)
	if err != nil {
		t.Fatalf("ReadFile hook output: %v", err)
	}
	if strings.TrimSpace(string(raw)) != "onTaskComplete|gid-42" {
		t.Fatalf("unexpected command hook output: %q", string(raw))
	}

	if err := svc.TestHook(context.Background(), wh.ID); err != nil {
		t.Fatalf("TestHook: %v", err)
	}

	// Options round-trip
	opts := svc.SaveToOptions()
	svc2 := NewService()
	svc2.LoadFromOptions(opts)
	if len(svc2.List()) != 2 {
		t.Fatalf("expected 2 hooks after reload, got %d", len(svc2.List()))
	}
	if !svc2.Delete(wh.ID) || len(svc2.List()) != 1 {
		t.Fatalf("expected delete to leave 1 hook")
	}
}
