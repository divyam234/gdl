package packagizer

import (
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
)

const OptionKeyRules = "gdl-packagizer-rules"

// Rule defines a JDownloader-style Packagizer regex rule that transforms
// download attributes when URL, SourceURL, Filename, or Size matches.
type Rule struct {
	ID               string `json:"id"`
	Name             string `json:"name"`
	Enabled          bool   `json:"enabled"`
	Priority         int    `json:"priority"` // higher runs first; later matching rules only fill unset fields unless Override is true
	URLPattern       string `json:"urlPattern,omitempty"`
	SourceURLPattern string `json:"sourceUrlPattern,omitempty"`
	FilenamePattern  string `json:"filenamePattern,omitempty"`
	MinSize          int64  `json:"minSize,omitempty"`
	MaxSize          int64  `json:"maxSize,omitempty"`
	SetDir           string `json:"setDir,omitempty"`
	SetPackageName   string `json:"setPackageName,omitempty"`
	SetCategory      string `json:"setCategory,omitempty"`
	SetFilename      string `json:"setFilename,omitempty"`
	SetSplit         int    `json:"setSplit,omitempty"`
	AutoExtract      *bool  `json:"autoExtract,omitempty"`
}

// Input represents the candidate link attributes evaluated by Packagizer rules.
type Input struct {
	URL         string
	SourceURL   string
	Filename    string
	Size        int64
	Dir         string
	PackageName string
	Category    string
	Split       int
}

// Output holds the transformed attributes after applying matching rules.
type Output struct {
	Dir          string
	PackageName  string
	Category     string
	Filename     string
	Split        int
	AutoExtract  *bool
	MatchedRules []string
}

type compiledRule struct {
	rule       Rule
	urlRE      *regexp.Regexp
	sourceRE   *regexp.Regexp
	filenameRE *regexp.Regexp
}

// Service manages Packagizer rules and evaluates them against incoming links.
type Service struct {
	mu       sync.RWMutex
	compiled []compiledRule
}

// NewService creates an empty Packagizer service.
func NewService() *Service {
	return &Service{}
}

func compileRule(r Rule) (compiledRule, error) {
	cr := compiledRule{rule: r}
	var err error
	if strings.TrimSpace(r.URLPattern) != "" {
		if cr.urlRE, err = regexp.Compile(r.URLPattern); err != nil {
			return cr, fmt.Errorf("invalid urlPattern %q: %w", r.URLPattern, err)
		}
	}
	if strings.TrimSpace(r.SourceURLPattern) != "" {
		if cr.sourceRE, err = regexp.Compile(r.SourceURLPattern); err != nil {
			return cr, fmt.Errorf("invalid sourceUrlPattern %q: %w", r.SourceURLPattern, err)
		}
	}
	if strings.TrimSpace(r.FilenamePattern) != "" {
		if cr.filenameRE, err = regexp.Compile(r.FilenamePattern); err != nil {
			return cr, fmt.Errorf("invalid filenamePattern %q: %w", r.FilenamePattern, err)
		}
	}
	return cr, nil
}

// List returns all configured Packagizer rules ordered by Priority descending, then Name.
func (s *Service) List() []Rule {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]Rule, len(s.compiled))
	for i, c := range s.compiled {
		out[i] = c.rule
	}
	return out
}

// Save inserts or updates a rule (by ID). If ID is empty, one is generated.
func (s *Service) Save(r Rule) (Rule, error) {
	r.Name = strings.TrimSpace(r.Name)
	if r.Name == "" {
		return Rule{}, fmt.Errorf("rule name is required")
	}
	cr, err := compileRule(r)
	if err != nil {
		return Rule{}, err
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if strings.TrimSpace(r.ID) == "" {
		r.ID = fmt.Sprintf("rule-%d", len(s.compiled)+1)
		// Ensure uniqueness
		existing := make(map[string]bool, len(s.compiled))
		for _, c := range s.compiled {
			existing[c.rule.ID] = true
		}
		for idx := len(s.compiled) + 1; existing[r.ID]; idx++ {
			r.ID = fmt.Sprintf("rule-%d", idx)
		}
		cr.rule.ID = r.ID
	}

	updated := false
	for i := range s.compiled {
		if s.compiled[i].rule.ID == r.ID {
			s.compiled[i] = cr
			updated = true
			break
		}
	}
	if !updated {
		s.compiled = append(s.compiled, cr)
	}
	s.sortLocked()
	return cr.rule, nil
}

// Delete removes a rule by ID. Returns true if a rule was deleted.
func (s *Service) Delete(id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.compiled {
		if s.compiled[i].rule.ID == id {
			s.compiled = append(s.compiled[:i], s.compiled[i+1:]...)
			return true
		}
	}
	return false
}

func (s *Service) sortLocked() {
	sort.SliceStable(s.compiled, func(i, j int) bool {
		if s.compiled[i].rule.Priority != s.compiled[j].rule.Priority {
			return s.compiled[i].rule.Priority > s.compiled[j].rule.Priority
		}
		return strings.ToLower(s.compiled[i].rule.Name) < strings.ToLower(s.compiled[j].rule.Name)
	})
}

// Apply evaluates all enabled rules in priority order against in and returns the resulting attributes.
// Capture groups ($1, $2, ...) from URLPattern or FilenamePattern are expanded in SetDir, SetPackageName, and SetFilename.
func (s *Service) Apply(in Input) Output {
	out := Output{
		Dir:         in.Dir,
		PackageName: in.PackageName,
		Category:    in.Category,
		Filename:    in.Filename,
		Split:       in.Split,
	}

	s.mu.RLock()
	rules := make([]compiledRule, len(s.compiled))
	copy(rules, s.compiled)
	s.mu.RUnlock()

	for _, cr := range rules {
		r := cr.rule
		if !r.Enabled {
			continue
		}
		if r.MinSize > 0 && (in.Size <= 0 || in.Size < r.MinSize) {
			continue
		}
		if r.MaxSize > 0 && in.Size > r.MaxSize {
			continue
		}

		var captures []string
		if cr.urlRE != nil {
			m := cr.urlRE.FindStringSubmatch(in.URL)
			if m == nil {
				continue
			}
			captures = m
		}
		if cr.sourceRE != nil {
			m := cr.sourceRE.FindStringSubmatch(in.SourceURL)
			if m == nil {
				continue
			}
			if len(captures) == 0 {
				captures = m
			}
		}
		if cr.filenameRE != nil {
			m := cr.filenameRE.FindStringSubmatch(out.Filename)
			if m == nil {
				continue
			}
			if len(captures) == 0 {
				captures = m
			}
		}

		out.MatchedRules = append(out.MatchedRules, r.ID)
		if r.SetDir != "" {
			out.Dir = expandCaptures(r.SetDir, captures, out.Filename)
		}
		if r.SetPackageName != "" {
			out.PackageName = expandCaptures(r.SetPackageName, captures, out.Filename)
		}
		if r.SetCategory != "" {
			out.Category = r.SetCategory
		}
		if r.SetFilename != "" {
			out.Filename = expandCaptures(r.SetFilename, captures, out.Filename)
		}
		if r.SetSplit > 0 {
			out.Split = r.SetSplit
		}
		if r.AutoExtract != nil {
			v := *r.AutoExtract
			out.AutoExtract = &v
		}
	}
	return out
}

func expandCaptures(tmpl string, captures []string, filename string) string {
	res := strings.ReplaceAll(tmpl, "<filename>", filename)
	for i := len(captures) - 1; i >= 1; i-- {
		res = strings.ReplaceAll(res, "$"+strconv.Itoa(i), captures[i])
	}
	return res
}

// LoadFromOptions restores persisted Packagizer rules from SQLite options.
func (s *Service) LoadFromOptions(opts map[string]string) {
	raw, ok := opts[OptionKeyRules]
	if !ok || strings.TrimSpace(raw) == "" {
		return
	}
	var rules []Rule
	if err := json.Unmarshal([]byte(raw), &rules); err != nil {
		return
	}
	var compiled []compiledRule
	for _, r := range rules {
		if cr, err := compileRule(r); err == nil {
			compiled = append(compiled, cr)
		}
	}
	s.mu.Lock()
	s.compiled = compiled
	s.sortLocked()
	s.mu.Unlock()
}

// SaveToOptions serializes Packagizer rules into an options map for SQLite persistence.
func (s *Service) SaveToOptions() map[string]string {
	rules := s.List()
	b, _ := json.Marshal(rules)
	return map[string]string{
		OptionKeyRules: string(b),
	}
}
