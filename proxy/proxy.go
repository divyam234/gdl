package proxy

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
	"sync"
)

const (
	OptionsKey         = "gdl-proxy-pool"
	MaskedPassword     = "********"
	UnhealthyThreshold = 3
)

// Entry describes a named HTTP/HTTPS/SOCKS5 proxy in the pool.
type Entry struct {
	ID        string   `json:"id"`
	Name      string   `json:"name"`
	URL       string   `json:"url"` // http://host:port, https://host:port, socks5://host:port
	Username  string   `json:"username,omitempty"`
	Password  string   `json:"password,omitempty"`
	Domains   []string `json:"domains,omitempty"` // optional domain patterns (e.g. mega.nz, *.example.com)
	Enabled   bool     `json:"enabled"`
	FailCount int      `json:"failCount"`
	Healthy   bool     `json:"healthy"`
}

// Pool manages named proxies with domain routing, round-robin rotation, and failover.
type Pool struct {
	mu      sync.Mutex
	entries []Entry
	rrIndex int
}

// NewPool creates an empty proxy pool.
func NewPool() *Pool {
	return &Pool{}
}

func newID() string {
	var b [6]byte
	_, _ = rand.Read(b[:])
	return "px-" + hex.EncodeToString(b[:])
}

// List returns all entries including real credentials (internal use).
func (p *Pool) List() []Entry {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := make([]Entry, len(p.entries))
	copy(out, p.entries)
	return out
}

// ListMasked returns all entries with non-empty passwords masked for RPC display.
func (p *Pool) ListMasked() []Entry {
	out := p.List()
	for i := range out {
		if out[i].Password != "" {
			out[i].Password = MaskedPassword
		}
	}
	return out
}

// Save creates or updates a proxy entry.
func (p *Pool) Save(e Entry) (Entry, error) {
	e.Name = strings.TrimSpace(e.Name)
	e.URL = strings.TrimSpace(e.URL)
	if e.Name == "" {
		return Entry{}, fmt.Errorf("proxy name is required")
	}
	u, err := url.Parse(e.URL)
	if err != nil || u.Host == "" {
		return Entry{}, fmt.Errorf("invalid proxy URL %q", e.URL)
	}
	switch strings.ToLower(u.Scheme) {
	case "http", "https", "socks5", "socks5h":
	default:
		return Entry{}, fmt.Errorf("unsupported proxy scheme %q (use http, https, or socks5)", u.Scheme)
	}
	cleanDomains := make([]string, 0, len(e.Domains))
	for _, d := range e.Domains {
		d = strings.ToLower(strings.TrimSpace(d))
		if d != "" {
			cleanDomains = append(cleanDomains, d)
		}
	}
	e.Domains = cleanDomains
	if e.ID == "" {
		e.ID = newID()
		e.Healthy = true
		e.FailCount = 0
	}

	p.mu.Lock()
	defer p.mu.Unlock()
	for i := range p.entries {
		if p.entries[i].ID == e.ID {
			if e.Password == MaskedPassword {
				e.Password = p.entries[i].Password
			}
			// Reset health on explicit config edit.
			e.Healthy = true
			e.FailCount = 0
			p.entries[i] = e
			return e, nil
		}
	}
	e.Healthy = true
	p.entries = append(p.entries, e)
	return e, nil
}

// Delete removes a proxy by ID.
func (p *Pool) Delete(id string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	for i := range p.entries {
		if p.entries[i].ID == id {
			p.entries = append(p.entries[:i], p.entries[i+1:]...)
			return true
		}
	}
	return false
}

func matchDomain(host, pattern string) bool {
	host = strings.ToLower(strings.TrimSpace(host))
	pattern = strings.ToLower(strings.TrimSpace(pattern))
	if pattern == "" {
		return false
	}
	if strings.HasPrefix(pattern, "*.") {
		suffix := pattern[1:] // ".example.com"
		return strings.HasSuffix(host, suffix) || host == pattern[2:]
	}
	return host == pattern || strings.HasSuffix(host, "."+pattern)
}

// Select chooses the best proxy for rawURL:
// 1. Healthy enabled domain-matching proxies (round-robin)
// 2. Healthy enabled default-pool proxies (Domains empty, round-robin)
// 3. Fallback to any enabled domain-matching or default-pool proxy if all are unhealthy
func (p *Pool) Select(rawURL string) (*Entry, bool) {
	host := ""
	if u, err := url.Parse(rawURL); err == nil {
		host = strings.ToLower(u.Hostname())
	}

	p.mu.Lock()
	defer p.mu.Unlock()

	var domainHealthy, domainUnhealthy []Entry
	var defaultHealthy, defaultUnhealthy []Entry

	for _, e := range p.entries {
		if !e.Enabled {
			continue
		}
		if len(e.Domains) > 0 {
			matched := false
			for _, pat := range e.Domains {
				if matchDomain(host, pat) {
					matched = true
					break
				}
			}
			if matched {
				if e.Healthy {
					domainHealthy = append(domainHealthy, e)
				} else {
					domainUnhealthy = append(domainUnhealthy, e)
				}
			}
		} else {
			if e.Healthy {
				defaultHealthy = append(defaultHealthy, e)
			} else {
				defaultUnhealthy = append(defaultUnhealthy, e)
			}
		}
	}

	pick := func(list []Entry) (*Entry, bool) {
		if len(list) == 0 {
			return nil, false
		}
		idx := p.rrIndex % len(list)
		p.rrIndex++
		chosen := list[idx]
		return &chosen, true
	}

	if e, ok := pick(domainHealthy); ok {
		return e, true
	}
	if e, ok := pick(defaultHealthy); ok {
		return e, true
	}
	if e, ok := pick(domainUnhealthy); ok {
		return e, true
	}
	return pick(defaultUnhealthy)
}

// ReportFailure records a connection failure and marks the proxy unhealthy after UnhealthyThreshold failures.
func (p *Pool) ReportFailure(id string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for i := range p.entries {
		if p.entries[i].ID == id {
			p.entries[i].FailCount++
			if p.entries[i].FailCount >= UnhealthyThreshold {
				p.entries[i].Healthy = false
			}
			return
		}
	}
}

// ReportSuccess resets failure count and marks the proxy healthy.
func (p *Pool) ReportSuccess(id string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for i := range p.entries {
		if p.entries[i].ID == id {
			p.entries[i].FailCount = 0
			p.entries[i].Healthy = true
			return
		}
	}
}

// EffectiveURL embeds Username/Password into the proxy URL when configured.
func EffectiveURL(e Entry) string {
	u, err := url.Parse(e.URL)
	if err != nil {
		return e.URL
	}
	if e.Username != "" {
		if e.Password != "" {
			u.User = url.UserPassword(e.Username, e.Password)
		} else {
			u.User = url.User(e.Username)
		}
	}
	return u.String()
}

// LoadFromOptions restores persisted proxies from SQLite options.
func (p *Pool) LoadFromOptions(opts map[string]string) {
	raw, ok := opts[OptionsKey]
	if !ok || strings.TrimSpace(raw) == "" {
		return
	}
	var entries []Entry
	if err := json.Unmarshal([]byte(raw), &entries); err != nil {
		return
	}
	p.mu.Lock()
	p.entries = entries
	p.mu.Unlock()
}

// SaveToOptions serializes proxies for SQLite options persistence.
func (p *Pool) SaveToOptions() map[string]string {
	p.mu.Lock()
	b, _ := json.Marshal(p.entries)
	p.mu.Unlock()
	return map[string]string{OptionsKey: string(b)}
}
