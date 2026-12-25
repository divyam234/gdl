package scheduler

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

const OptionsKey = "gdl-schedule-rules"

// Rule defines a time-window bandwidth limit or queue pause/resume rule.
type Rule struct {
	ID            string `json:"id"`
	Name          string `json:"name"`
	Enabled       bool   `json:"enabled"`
	Days          []int  `json:"days,omitempty"` // 0=Sun..6=Sat; empty means every day
	StartTime     string `json:"startTime"`      // "HH:MM" 24-hour
	EndTime       string `json:"endTime"`        // "HH:MM" 24-hour (may wrap past midnight)
	Action        string `json:"action"`         // "limit", "pause", "resume"
	DownloadLimit int64  `json:"downloadLimit"`  // bytes/sec when Action=="limit"
	UploadLimit   int64  `json:"uploadLimit"`    // bytes/sec when Action=="limit"
	Priority      int    `json:"priority"`       // higher wins when overlapping
}

// Service manages bandwidth and queue scheduling rules.
type Service struct {
	mu    sync.RWMutex
	rules []Rule
}

// NewService creates an empty scheduler service.
func NewService() *Service {
	return &Service{}
}

func newID() string {
	var b [6]byte
	_, _ = rand.Read(b[:])
	return "sch-" + hex.EncodeToString(b[:])
}

func parseHHMM(s string) (int, error) {
	parts := strings.Split(strings.TrimSpace(s), ":")
	if len(parts) != 2 {
		return 0, fmt.Errorf("invalid time %q (expected HH:MM)", s)
	}
	h, err := strconv.Atoi(parts[0])
	if err != nil || h < 0 || h > 23 {
		return 0, fmt.Errorf("invalid hour in %q", s)
	}
	m, err := strconv.Atoi(parts[1])
	if err != nil || m < 0 || m > 59 {
		return 0, fmt.Errorf("invalid minute in %q", s)
	}
	return h*60 + m, nil
}

// List returns all configured schedule rules sorted by priority desc, name asc.
func (s *Service) List() []Rule {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]Rule, len(s.rules))
	copy(out, s.rules)
	sort.Slice(out, func(i, j int) bool {
		if out[i].Priority != out[j].Priority {
			return out[i].Priority > out[j].Priority
		}
		return out[i].Name < out[j].Name
	})
	return out
}

// Save creates or updates a schedule rule.
func (s *Service) Save(r Rule) (Rule, error) {
	r.Name = strings.TrimSpace(r.Name)
	if r.Name == "" {
		return Rule{}, fmt.Errorf("schedule rule name is required")
	}
	if _, err := parseHHMM(r.StartTime); err != nil {
		return Rule{}, err
	}
	if _, err := parseHHMM(r.EndTime); err != nil {
		return Rule{}, err
	}
	r.Action = strings.ToLower(strings.TrimSpace(r.Action))
	switch r.Action {
	case "limit", "pause", "resume":
	default:
		return Rule{}, fmt.Errorf("unsupported schedule action %q (use limit, pause, or resume)", r.Action)
	}
	for _, d := range r.Days {
		if d < 0 || d > 6 {
			return Rule{}, fmt.Errorf("invalid weekday %d (must be 0..6)", d)
		}
	}
	if r.ID == "" {
		r.ID = newID()
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.rules {
		if s.rules[i].ID == r.ID {
			s.rules[i] = r
			return r, nil
		}
	}
	s.rules = append(s.rules, r)
	return r, nil
}

// Delete removes a rule by ID.
func (s *Service) Delete(id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.rules {
		if s.rules[i].ID == id {
			s.rules = append(s.rules[:i], s.rules[i+1:]...)
			return true
		}
	}
	return false
}

// Matches returns true if rule r applies at time t.
func (r Rule) Matches(t time.Time) bool {
	if !r.Enabled {
		return false
	}
	startMin, err1 := parseHHMM(r.StartTime)
	endMin, err2 := parseHHMM(r.EndTime)
	if err1 != nil || err2 != nil {
		return false
	}
	curMin := t.Hour()*60 + t.Minute()

	dayMatches := func(wd time.Weekday) bool {
		if len(r.Days) == 0 {
			return true
		}
		for _, d := range r.Days {
			if d == int(wd) {
				return true
			}
		}
		return false
	}

	if startMin == endMin {
		// Full 24h window on matching days.
		return dayMatches(t.Weekday())
	}
	if startMin < endMin {
		return dayMatches(t.Weekday()) && curMin >= startMin && curMin < endMin
	}
	// Overnight window: e.g. 23:00 -> 07:00
	if curMin >= startMin {
		return dayMatches(t.Weekday())
	}
	if curMin < endMin {
		prevDay := (t.Weekday() + 6) % 7
		return dayMatches(prevDay)
	}
	return false
}

// Evaluate returns the highest-priority enabled rule matching now, or nil.
func (s *Service) Evaluate(now time.Time) *Rule {
	rules := s.List()
	for i := range rules {
		if rules[i].Matches(now) {
			matched := rules[i]
			return &matched
		}
	}
	return nil
}

// Start runs a background loop evaluating rules every interval and invoking apply
// whenever the active rule changes (or becomes nil).
func (s *Service) Start(ctx context.Context, interval time.Duration, apply func(active *Rule)) {
	if interval <= 0 {
		interval = 30 * time.Second
	}
	if apply == nil {
		return
	}
	var lastKey string
	eval := func() {
		active := s.Evaluate(time.Now())
		key := ""
		if active != nil {
			key = fmt.Sprintf("%s|%s|%d|%d", active.ID, active.Action, active.DownloadLimit, active.UploadLimit)
		}
		if key != lastKey {
			lastKey = key
			apply(active)
		}
	}
	eval()
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			eval()
		}
	}
}

// LoadFromOptions restores persisted schedule rules from SQLite options.
func (s *Service) LoadFromOptions(opts map[string]string) {
	raw, ok := opts[OptionsKey]
	if !ok || strings.TrimSpace(raw) == "" {
		return
	}
	var rules []Rule
	if err := json.Unmarshal([]byte(raw), &rules); err != nil {
		return
	}
	s.mu.Lock()
	s.rules = rules
	s.mu.Unlock()
}

// SaveToOptions serializes schedule rules for SQLite options persistence.
func (s *Service) SaveToOptions() map[string]string {
	s.mu.RLock()
	b, _ := json.Marshal(s.rules)
	s.mu.RUnlock()
	return map[string]string{OptionsKey: string(b)}
}
