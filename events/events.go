package events

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"
)

const OptionsKey = "gdl-event-hooks"

const (
	EventTaskComplete    = "onTaskComplete"
	EventPackageComplete = "onPackageComplete"
	EventExtractComplete = "onExtractComplete"
	EventError           = "onError"
	EventQueueEmpty      = "onQueueEmpty"
)

// Hook defines an HTTP webhook or shell command triggered by lifecycle events.
type Hook struct {
	ID         string            `json:"id"`
	Name       string            `json:"name"`
	Enabled    bool              `json:"enabled"`
	Event      string            `json:"event"` // onTaskComplete, onPackageComplete, onExtractComplete, onError, onQueueEmpty
	Type       string            `json:"type"`  // "webhook" or "command"
	URL        string            `json:"url,omitempty"`
	Headers    map[string]string `json:"headers,omitempty"`
	Command    string            `json:"command,omitempty"`
	Args       []string          `json:"args,omitempty"`
	TimeoutSec int               `json:"timeoutSec,omitempty"`
}

// Payload is delivered as JSON to webhooks and as GDL_* env vars to commands.
type Payload struct {
	Event       string `json:"event"`
	GID         string `json:"gid,omitempty"`
	PackageID   string `json:"packageId,omitempty"`
	PackageName string `json:"packageName,omitempty"`
	Filename    string `json:"filename,omitempty"`
	Path        string `json:"path,omitempty"`
	Error       string `json:"error,omitempty"`
	Timestamp   string `json:"timestamp"`
}

// Service manages and dispatches lifecycle event hooks.
type Service struct {
	mu         sync.RWMutex
	hooks      []Hook
	httpClient *http.Client
}

// NewService creates an event hook service.
func NewService() *Service {
	return &Service{
		httpClient: &http.Client{Timeout: 15 * time.Second},
	}
}

func newID() string {
	var b [6]byte
	_, _ = rand.Read(b[:])
	return "ev-" + hex.EncodeToString(b[:])
}

func validEvent(ev string) bool {
	switch ev {
	case EventTaskComplete, EventPackageComplete, EventExtractComplete, EventError, EventQueueEmpty:
		return true
	default:
		return false
	}
}

// List returns all configured hooks.
func (s *Service) List() []Hook {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]Hook, len(s.hooks))
	copy(out, s.hooks)
	return out
}

// Save creates or updates an event hook.
func (s *Service) Save(h Hook) (Hook, error) {
	h.Name = strings.TrimSpace(h.Name)
	if h.Name == "" {
		return Hook{}, fmt.Errorf("hook name is required")
	}
	if !validEvent(h.Event) {
		return Hook{}, fmt.Errorf("unsupported event %q", h.Event)
	}
	h.Type = strings.ToLower(strings.TrimSpace(h.Type))
	switch h.Type {
	case "webhook":
		h.URL = strings.TrimSpace(h.URL)
		if !strings.HasPrefix(h.URL, "http://") && !strings.HasPrefix(h.URL, "https://") {
			return Hook{}, fmt.Errorf("webhook URL must start with http:// or https://")
		}
	case "command":
		h.Command = strings.TrimSpace(h.Command)
		if h.Command == "" {
			return Hook{}, fmt.Errorf("command path is required")
		}
	default:
		return Hook{}, fmt.Errorf("unsupported hook type %q (use webhook or command)", h.Type)
	}
	if h.TimeoutSec <= 0 {
		h.TimeoutSec = 15
	}
	if h.ID == "" {
		h.ID = newID()
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.hooks {
		if s.hooks[i].ID == h.ID {
			s.hooks[i] = h
			return h, nil
		}
	}
	s.hooks = append(s.hooks, h)
	return h, nil
}

// Delete removes a hook by ID.
func (s *Service) Delete(id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.hooks {
		if s.hooks[i].ID == id {
			s.hooks = append(s.hooks[:i], s.hooks[i+1:]...)
			return true
		}
	}
	return false
}

// Trigger fires all enabled hooks matching event.
func (s *Service) Trigger(ctx context.Context, event string, payload Payload) []error {
	payload.Event = event
	if payload.Timestamp == "" {
		payload.Timestamp = time.Now().UTC().Format(time.RFC3339)
	}
	s.mu.RLock()
	var matched []Hook
	for _, h := range s.hooks {
		if h.Enabled && h.Event == event {
			matched = append(matched, h)
		}
	}
	s.mu.RUnlock()

	var errs []error
	for _, h := range matched {
		if err := s.execute(ctx, h, payload); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", h.Name, err))
		}
	}
	return errs
}

// TestHook runs a single hook by ID with a synthetic test payload.
func (s *Service) TestHook(ctx context.Context, id string) error {
	s.mu.RLock()
	var found *Hook
	for i := range s.hooks {
		if s.hooks[i].ID == id {
			cp := s.hooks[i]
			found = &cp
			break
		}
	}
	s.mu.RUnlock()
	if found == nil {
		return fmt.Errorf("hook %q not found", id)
	}
	return s.execute(ctx, *found, Payload{
		Event:       found.Event,
		GID:         "test-gid-0001",
		PackageID:   "pkg-test",
		PackageName: "Test Package",
		Filename:    "example.zip",
		Path:        "/tmp/example.zip",
		Timestamp:   time.Now().UTC().Format(time.RFC3339),
	})
}

func (s *Service) execute(ctx context.Context, h Hook, payload Payload) error {
	timeout := time.Duration(h.TimeoutSec) * time.Second
	if timeout <= 0 {
		timeout = 15 * time.Second
	}
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	if h.Type == "webhook" {
		body, err := json.Marshal(payload)
		if err != nil {
			return err
		}
		req, err := http.NewRequestWithContext(runCtx, http.MethodPost, h.URL, bytes.NewReader(body))
		if err != nil {
			return err
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("User-Agent", "gdl-webhook/1.0")
		for k, v := range h.Headers {
			req.Header.Set(k, v)
		}
		resp, err := s.httpClient.Do(req)
		if err != nil {
			return err
		}
		defer resp.Body.Close()
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			return fmt.Errorf("webhook returned HTTP %d", resp.StatusCode)
		}
		return nil
	}

	// Command execution
	cmd := exec.CommandContext(runCtx, h.Command, h.Args...)
	cmd.Env = append(os.Environ(),
		"GDL_EVENT="+payload.Event,
		"GDL_GID="+payload.GID,
		"GDL_PACKAGE_ID="+payload.PackageID,
		"GDL_PACKAGE_NAME="+payload.PackageName,
		"GDL_FILENAME="+payload.Filename,
		"GDL_PATH="+payload.Path,
		"GDL_ERROR="+payload.Error,
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		msg := strings.TrimSpace(string(out))
		if msg != "" {
			return fmt.Errorf("%w: %s", err, msg)
		}
		return err
	}
	return nil
}

// LoadFromOptions restores persisted hooks from SQLite options.
func (s *Service) LoadFromOptions(opts map[string]string) {
	raw, ok := opts[OptionsKey]
	if !ok || strings.TrimSpace(raw) == "" {
		return
	}
	var hooks []Hook
	if err := json.Unmarshal([]byte(raw), &hooks); err != nil {
		return
	}
	s.mu.Lock()
	s.hooks = hooks
	s.mu.Unlock()
}

// SaveToOptions serializes hooks for SQLite options persistence.
func (s *Service) SaveToOptions() map[string]string {
	s.mu.RLock()
	b, _ := json.Marshal(s.hooks)
	s.mu.RUnlock()
	return map[string]string{OptionsKey: string(b)}
}
