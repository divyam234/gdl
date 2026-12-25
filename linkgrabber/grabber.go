package linkgrabber

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/divyam234/gdl/packagizer"
)

// OnlineStatus describes the pre-queue availability probe result for a grabbed link.
type OnlineStatus string

const (
	StatusOnline  OnlineStatus = "online"
	StatusOffline OnlineStatus = "offline"
	StatusUnknown OnlineStatus = "unknown"
)

// GrabbedItem represents a single staged link in LinkGrabber prior to queuing.
type GrabbedItem struct {
	ID          string       `json:"id"`
	URL         string       `json:"url"`
	FinalURL    string       `json:"finalUrl,omitempty"`
	SourceURL   string       `json:"sourceUrl,omitempty"`
	Filename    string       `json:"filename"`
	Size        int64        `json:"size"`
	Online      OnlineStatus `json:"online"`
	StatusCode  int          `json:"statusCode,omitempty"`
	PackageName string       `json:"packageName"`
	Dir         string       `json:"dir,omitempty"`
	Category    string       `json:"category,omitempty"`
	Split       int          `json:"split,omitempty"`
	Selected    bool         `json:"selected"`
	Error       string       `json:"error,omitempty"`
	AddedAt     int64        `json:"addedAt"`
}

// GrabOptions controls probing, filtering, and default metadata during Grab.
type GrabOptions struct {
	SourceURL         string   `json:"sourceUrl,omitempty"`
	PackageName       string   `json:"packageName,omitempty"`
	Dir               string   `json:"dir,omitempty"`
	Category          string   `json:"category,omitempty"`
	SkipProbe         bool     `json:"skipProbe,omitempty"`
	ExcludeRegex      string   `json:"excludeRegex,omitempty"`
	IncludeRegex      string   `json:"includeRegex,omitempty"`
	ExcludeExtensions []string `json:"excludeExtensions,omitempty"`
	MinSize           int64    `json:"minSize,omitempty"`
	MaxSize           int64    `json:"maxSize,omitempty"`
}

// ItemPatch describes editable fields for Update.
type ItemPatch struct {
	Filename    *string `json:"filename,omitempty"`
	PackageName *string `json:"packageName,omitempty"`
	Dir         *string `json:"dir,omitempty"`
	Category    *string `json:"category,omitempty"`
	Split       *int    `json:"split,omitempty"`
	Selected    *bool   `json:"selected,omitempty"`
}

// Service manages the LinkGrabber staging queue.
type Service struct {
	mu         sync.RWMutex
	items      []*GrabbedItem
	httpClient *http.Client
	pkgRules   *packagizer.Service
}

// NewService creates a new LinkGrabber service.
func NewService(pkgRules *packagizer.Service) *Service {
	return &Service{
		httpClient: &http.Client{
			Timeout: 12 * time.Second,
		},
		pkgRules: pkgRules,
	}
}

// SetHTTPClient overrides the HTTP client (useful in tests or with proxy routing).
func (s *Service) SetHTTPClient(c *http.Client) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if c != nil {
		s.httpClient = c
	}
}

// Grab parses raw URLs (or raw text containing URLs), unwraps pastebin/raw-link pages
// and redirect chains, probes each URL via HEAD for size/filename/online status,
// deduplicates against existing staged items, applies filters & Packagizer rules,
// and appends the newly staged items.
func (s *Service) Grab(ctx context.Context, rawInputs []string, opts GrabOptions) ([]GrabbedItem, error) {
	var excludeRE, includeRE *regexp.Regexp
	var err error
	if strings.TrimSpace(opts.ExcludeRegex) != "" {
		if excludeRE, err = regexp.Compile(opts.ExcludeRegex); err != nil {
			return nil, fmt.Errorf("invalid excludeRegex: %w", err)
		}
	}
	if strings.TrimSpace(opts.IncludeRegex) != "" {
		if includeRE, err = regexp.Compile(opts.IncludeRegex); err != nil {
			return nil, fmt.Errorf("invalid includeRegex: %w", err)
		}
	}
	excludedExts := make(map[string]bool, len(opts.ExcludeExtensions))
	for _, ext := range opts.ExcludeExtensions {
		e := strings.ToLower(strings.TrimPrefix(strings.TrimSpace(ext), "."))
		if e != "" {
			excludedExts[e] = true
		}
	}

	// Extract all http/https URLs from raw inputs.
	var candidates []string
	seenInput := make(map[string]bool)
	for _, raw := range rawInputs {
		for _, u := range ExtractURLs(raw) {
			if !seenInput[u] {
				seenInput[u] = true
				candidates = append(candidates, u)
			}
		}
	}
	if len(candidates) == 0 {
		return []GrabbedItem{}, nil
	}

	// Expand pastebin / raw text link lists before probing.
	expanded := s.expandTextContainers(ctx, candidates, opts.SkipProbe)

	// Deduplicate against currently staged URLs.
	s.mu.RLock()
	existing := make(map[string]bool, len(s.items))
	for _, it := range s.items {
		existing[it.URL] = true
		if it.FinalURL != "" {
			existing[it.FinalURL] = true
		}
	}
	client := s.httpClient
	s.mu.RUnlock()

	var unique []string
	for _, u := range expanded {
		if !existing[u] {
			existing[u] = true
			unique = append(unique, u)
		}
	}
	if len(unique) == 0 {
		return []GrabbedItem{}, nil
	}

	// Probe concurrently (bounded to 6 workers).
	type probeRes struct {
		item *GrabbedItem
	}
	results := make([]*GrabbedItem, len(unique))
	sem := make(chan struct{}, 6)
	var wg sync.WaitGroup
	now := time.Now().Unix()

	for i, rawURL := range unique {
		wg.Add(1)
		go func(idx int, target string) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()

			it := &GrabbedItem{
				ID:          newID(),
				URL:         target,
				FinalURL:    target,
				SourceURL:   opts.SourceURL,
				Filename:    filenameFromURL(target),
				Online:      StatusUnknown,
				PackageName: opts.PackageName,
				Dir:         opts.Dir,
				Category:    opts.Category,
				Selected:    true,
				AddedAt:     now,
			}

			if !opts.SkipProbe {
				probeURL(ctx, client, it)
			}

			if it.PackageName == "" {
				it.PackageName = defaultPackageName(it.FinalURL, it.Filename)
			}

			if s.pkgRules != nil {
				out := s.pkgRules.Apply(packagizer.Input{
					URL:         it.FinalURL,
					SourceURL:   it.SourceURL,
					Filename:    it.Filename,
					Size:        it.Size,
					Dir:         it.Dir,
					PackageName: it.PackageName,
					Category:    it.Category,
					Split:       it.Split,
				})
				it.Dir = out.Dir
				it.PackageName = out.PackageName
				it.Category = out.Category
				it.Filename = out.Filename
				it.Split = out.Split
			}

			results[idx] = it
		}(i, rawURL)
	}
	wg.Wait()

	// Filter and commit to staged list.
	added := make([]GrabbedItem, 0, len(results))
	s.mu.Lock()
	for _, it := range results {
		if it == nil {
			continue
		}
		if excludeRE != nil && (excludeRE.MatchString(it.URL) || excludeRE.MatchString(it.Filename)) {
			continue
		}
		if includeRE != nil && !includeRE.MatchString(it.URL) && !includeRE.MatchString(it.Filename) {
			continue
		}
		if opts.MinSize > 0 && it.Size > 0 && it.Size < opts.MinSize {
			continue
		}
		if opts.MaxSize > 0 && it.Size > opts.MaxSize {
			continue
		}
		if len(excludedExts) > 0 {
			ext := strings.ToLower(strings.TrimPrefix(filepath.Ext(it.Filename), "."))
			if excludedExts[ext] {
				continue
			}
		}
		s.items = append(s.items, it)
		added = append(added, *it)
	}
	s.mu.Unlock()
	return added, nil
}

func (s *Service) expandTextContainers(ctx context.Context, urls []string, skipProbe bool) []string {
	if skipProbe {
		return urls
	}
	s.mu.RLock()
	client := s.httpClient
	s.mu.RUnlock()

	var out []string
	seen := make(map[string]bool)
	add := func(u string) {
		if !seen[u] {
			seen[u] = true
			out = append(out, u)
		}
	}

	for _, u := range urls {
		if isPastebinOrRawList(u) {
			req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
			if err == nil {
				resp, err := client.Do(req)
				if err == nil {
					ct := strings.ToLower(resp.Header.Get("Content-Type"))
					if resp.StatusCode >= 200 && resp.StatusCode < 300 && strings.Contains(ct, "text/plain") {
						body, _ := io.ReadAll(io.LimitReader(resp.Body, 512*1024))
						_ = resp.Body.Close()
						extracted := ExtractURLs(string(body))
						if len(extracted) > 0 {
							for _, eu := range extracted {
								add(eu)
							}
							continue
						}
					} else {
						_ = resp.Body.Close()
					}
				}
			}
		}
		add(u)
	}
	return out
}

func isPastebinOrRawList(rawURL string) bool {
	u, err := url.Parse(rawURL)
	if err != nil {
		return false
	}
	host := strings.ToLower(u.Hostname())
	p := strings.ToLower(u.Path)
	if (strings.Contains(host, "pastebin.com") && strings.HasPrefix(p, "/raw/")) ||
		(strings.Contains(host, "rentry.") && strings.HasSuffix(p, "/raw")) ||
		(strings.Contains(host, "paste.ee") && strings.HasPrefix(p, "/r/")) ||
		strings.HasSuffix(p, "/raw-links.txt") {
		return true
	}
	return false
}

func probeURL(ctx context.Context, client *http.Client, it *GrabbedItem) {
	req, err := http.NewRequestWithContext(ctx, http.MethodHead, it.URL, nil)
	if err != nil {
		it.Online = StatusOffline
		it.Error = err.Error()
		return
	}
	resp, err := client.Do(req)
	if err != nil {
		it.Online = StatusUnknown
		it.Error = err.Error()
		return
	}
	_ = resp.Body.Close()

	// Some servers reject HEAD with 405 Method Not Allowed; retry with Range GET 0-0.
	if resp.StatusCode == http.StatusMethodNotAllowed || resp.StatusCode == http.StatusNotImplemented {
		getReq, gerr := http.NewRequestWithContext(ctx, http.MethodGet, it.URL, nil)
		if gerr == nil {
			getReq.Header.Set("Range", "bytes=0-0")
			if gresp, gerr := client.Do(getReq); gerr == nil {
				_ = gresp.Body.Close()
				resp = gresp
			}
		}
	}

	it.StatusCode = resp.StatusCode
	if resp.Request != nil && resp.Request.URL != nil {
		it.FinalURL = resp.Request.URL.String()
	}
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		it.Online = StatusOnline
	} else if resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusGone {
		it.Online = StatusOffline
		it.Selected = false
	} else {
		it.Online = StatusUnknown
	}

	if resp.ContentLength > 0 {
		it.Size = resp.ContentLength
	}
	if cd := resp.Header.Get("Content-Disposition"); cd != "" {
		if _, params, err := mime.ParseMediaType(cd); err == nil {
			if fn := strings.TrimSpace(params["filename"]); fn != "" {
				it.Filename = filepath.Base(fn)
			}
		}
	}
	if it.Filename == "" || it.Filename == "download" {
		it.Filename = filenameFromURL(it.FinalURL)
	}
}

func filenameFromURL(rawURL string) string {
	u, err := url.Parse(rawURL)
	if err != nil {
		return "download"
	}
	base := path.Base(u.Path)
	if base == "" || base == "." || base == "/" {
		return "download"
	}
	if unesc, err := url.PathUnescape(base); err == nil && unesc != "" {
		base = unesc
	}
	return base
}

func defaultPackageName(rawURL, filename string) string {
	if u, err := url.Parse(rawURL); err == nil && u.Hostname() != "" {
		return u.Hostname()
	}
	if filename != "" {
		return strings.TrimSuffix(filename, filepath.Ext(filename))
	}
	return "Downloads"
}

func newID() string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return "lg-" + hex.EncodeToString(b[:])
}

// List returns a snapshot of all currently staged items.
func (s *Service) List() []GrabbedItem {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]GrabbedItem, len(s.items))
	for i, it := range s.items {
		out[i] = *it
	}
	return out
}

// Update patches a staged item by ID.
func (s *Service) Update(id string, patch ItemPatch) (GrabbedItem, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, it := range s.items {
		if it.ID == id {
			if patch.Filename != nil {
				it.Filename = strings.TrimSpace(*patch.Filename)
			}
			if patch.PackageName != nil {
				it.PackageName = strings.TrimSpace(*patch.PackageName)
			}
			if patch.Dir != nil {
				it.Dir = strings.TrimSpace(*patch.Dir)
			}
			if patch.Category != nil {
				it.Category = strings.TrimSpace(*patch.Category)
			}
			if patch.Split != nil {
				it.Split = *patch.Split
			}
			if patch.Selected != nil {
				it.Selected = *patch.Selected
			}
			return *it, nil
		}
	}
	return GrabbedItem{}, fmt.Errorf("staged item %q not found", id)
}

// Remove deletes staged items by ID.
func (s *Service) Remove(ids []string) int {
	idSet := make(map[string]bool, len(ids))
	for _, id := range ids {
		idSet[id] = true
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	kept := make([]*GrabbedItem, 0, len(s.items))
	removed := 0
	for _, it := range s.items {
		if idSet[it.ID] {
			removed++
		} else {
			kept = append(kept, it)
		}
	}
	s.items = kept
	return removed
}

// Clear empties the staging queue and returns how many items were removed.
func (s *Service) Clear() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := len(s.items)
	s.items = nil
	return n
}

// TakeForConfirm removes and returns either the specified IDs (if non-empty)
// or all currently Selected items.
func (s *Service) TakeForConfirm(ids []string) []GrabbedItem {
	idSet := make(map[string]bool, len(ids))
	for _, id := range ids {
		idSet[id] = true
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var taken []GrabbedItem
	var kept []*GrabbedItem
	for _, it := range s.items {
		match := false
		if len(idSet) > 0 {
			match = idSet[it.ID]
		} else {
			match = it.Selected
		}
		if match {
			taken = append(taken, *it)
		} else {
			kept = append(kept, it)
		}
	}
	s.items = kept
	return taken
}
