package clipboard

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"time"
)

var urlRe = regexp.MustCompile(`(?i)\b(?:https?://[^\s<>"'\)\]]+|magnet:\?[^\s<>"'\)\]]+)`)

// ExtractURLs parses HTTP/HTTPS/magnet links from arbitrary clipboard text.
func ExtractURLs(text string) []string {
	matches := urlRe.FindAllString(text, -1)
	seen := make(map[string]struct{}, len(matches))
	out := make([]string, 0, len(matches))
	for _, m := range matches {
		m = strings.TrimRight(m, ".,;:!?")
		if m == "" {
			continue
		}
		if _, dup := seen[m]; dup {
			continue
		}
		seen[m] = struct{}{}
		out = append(out, m)
	}
	return out
}

// DefaultReader reads plain text from the OS clipboard using native CLI utilities (zero CGO).
func DefaultReader(ctx context.Context) (string, error) {
	run := func(name string, args ...string) (string, error) {
		p, err := exec.LookPath(name)
		if err != nil {
			return "", err
		}
		out, err := exec.CommandContext(ctx, p, args...).Output()
		if err != nil {
			return "", err
		}
		return string(out), nil
	}

	switch runtime.GOOS {
	case "darwin":
		return run("pbpaste")
	case "windows":
		return run("powershell.exe", "-NoProfile", "-Command", "Get-Clipboard")
	default:
		if os.Getenv("WAYLAND_DISPLAY") != "" {
			if txt, err := run("wl-paste", "--no-newline"); err == nil {
				return txt, nil
			}
		}
		if txt, err := run("xclip", "-o", "-selection", "clipboard"); err == nil {
			return txt, nil
		}
		if txt, err := run("xsel", "--clipboard", "--output"); err == nil {
			return txt, nil
		}
		if txt, err := run("wl-paste", "--no-newline"); err == nil {
			return txt, nil
		}
		return "", errors.New("no clipboard utility found (install wl-paste, xclip, or xsel)")
	}
}

// Watcher polls the OS clipboard and invokes OnURLs whenever new URLs are copied.
type Watcher struct {
	interval time.Duration
	reader   func(context.Context) (string, error)
	onURLs   func([]string)

	mu          sync.Mutex
	initialized bool
	lastText    string
}

// NewWatcher creates a clipboard observer. If reader is nil, DefaultReader is used.
func NewWatcher(interval time.Duration, reader func(context.Context) (string, error), onURLs func([]string)) *Watcher {
	if interval <= 0 {
		interval = time.Second
	}
	if reader == nil {
		reader = DefaultReader
	}
	return &Watcher{
		interval: interval,
		reader:   reader,
		onURLs:   onURLs,
	}
}

// PollOnce reads the clipboard once. The very first call seeds the baseline so
// pre-existing clipboard contents are not accidentally queued at startup.
func (w *Watcher) PollOnce(ctx context.Context) []string {
	txt, err := w.reader(ctx)
	if err != nil {
		return nil
	}
	w.mu.Lock()
	if !w.initialized {
		w.initialized = true
		w.lastText = txt
		w.mu.Unlock()
		return nil
	}
	if txt == w.lastText {
		w.mu.Unlock()
		return nil
	}
	w.lastText = txt
	w.mu.Unlock()

	urls := ExtractURLs(txt)
	if len(urls) > 0 && w.onURLs != nil {
		w.onURLs(urls)
	}
	return urls
}

// Run polls the clipboard until ctx is canceled.
func (w *Watcher) Run(ctx context.Context) {
	w.PollOnce(ctx)
	ticker := time.NewTicker(w.interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			w.PollOnce(ctx)
		}
	}
}
