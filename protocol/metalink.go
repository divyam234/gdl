package protocol

import (
	"encoding/xml"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/divyam234/gdl/checksum"
)

// MetalinkFilter controls Metalink file/mirror filtering and protocol preference.
type MetalinkFilter struct {
	BaseURI           string
	Language          string
	Location          string // comma-separated country codes, e.g. "us,jp"
	OS                string
	Version           string
	PreferredProtocol string // "http", "https", "ftp", "none"
	UniqueProtocol    bool
}

// MetalinkEntry represents a single non-torrent file described in a Metalink v3 or v4 document.
type MetalinkEntry struct {
	Filename string
	Size     int64
	URIs     []string
	Checksum checksum.Spec
}

type metalinkV4 struct {
	XMLName xml.Name       `xml:"metalink"`
	Files   []metaV4File   `xml:"file"`
	V3Files []metaV3File   `xml:"files>file"`
}

type metaV4File struct {
	Name     string      `xml:"name,attr"`
	Size     int64       `xml:"size"`
	Language string      `xml:"language"`
	OS       string      `xml:"os"`
	Version  string      `xml:"version"`
	Hashes   []metaHash  `xml:"hash"`
	URLs     []metaV4URL `xml:"url"`
}

type metaV4URL struct {
	Priority int    `xml:"priority,attr"`
	Location string `xml:"location,attr"`
	Value    string `xml:",chardata"`
}

type metaV3File struct {
	Name      string      `xml:"name,attr"`
	Size      int64       `xml:"size"`
	Language  string      `xml:"language"`
	OS        string      `xml:"os"`
	Version   string      `xml:"version"`
	Hashes    []metaHash  `xml:"verification>hash"`
	Resources []metaV3URL `xml:"resources>url"`
}

type metaV3URL struct {
	Type       string `xml:"type,attr"`
	Preference int    `xml:"preference,attr"`
	Location   string `xml:"location,attr"`
	Value      string `xml:",chardata"`
}

type metaHash struct {
	Type  string `xml:"type,attr"`
	Value string `xml:",chardata"`
}

// ParseMetalinkFile parses a Metalink v3/v4 XML file, returning only HTTP/HTTPS/FTP/SFTP mirrors
// and silently skipping any BitTorrent/magnet entries.
func ParseMetalinkFile(path string) ([]MetalinkEntry, error) {
	return ParseMetalinkFileWithOptions(path, MetalinkFilter{})
}

// ParseMetalinkFileWithOptions parses a Metalink v3/v4 XML file applying aria2c metalink filters.
func ParseMetalinkFileWithOptions(path string, filter MetalinkFilter) ([]MetalinkEntry, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return ParseMetalinkWithOptions(data, filter)
}

// ParseMetalink parses Metalink v3/v4 XML bytes into non-torrent download entries.
func ParseMetalink(data []byte) ([]MetalinkEntry, error) {
	return ParseMetalinkWithOptions(data, MetalinkFilter{})
}

// ParseMetalinkWithOptions parses Metalink v3/v4 XML bytes with aria2c filtering and protocol sorting.
func ParseMetalinkWithOptions(data []byte, filter MetalinkFilter) ([]MetalinkEntry, error) {
	var doc metalinkV4
	if err := xml.Unmarshal(data, &doc); err != nil {
		return nil, err
	}

	var baseURL *url.URL
	if filter.BaseURI != "" {
		baseURL, _ = url.Parse(filter.BaseURI)
	}
	locs := parseLocationSet(filter.Location)
	prefProto := strings.ToLower(strings.TrimSpace(filter.PreferredProtocol))

	resolveURI := func(raw string) string {
		v := strings.TrimSpace(raw)
		if v == "" {
			return ""
		}
		if baseURL != nil && !strings.Contains(v, "://") {
			if rel, err := url.Parse(v); err == nil {
				v = baseURL.ResolveReference(rel).String()
			}
		}
		return v
	}

	type cand struct {
		uri      string
		location string
		score    int // lower is better
	}

	filterCands := func(cands []cand) []string {
		if len(cands) == 0 {
			return nil
		}
		// Apply location filter if specified and at least one candidate matches.
		if len(locs) > 0 {
			var matched []cand
			for _, c := range cands {
				if locs[strings.ToLower(strings.TrimSpace(c.location))] {
					matched = append(matched, c)
				}
			}
			if len(matched) > 0 {
				cands = matched
			}
		}
		// Sort by preferred protocol first, then original score.
		sort.SliceStable(cands, func(i, j int) bool {
			if prefProto != "" && prefProto != "none" {
				pi := strings.HasPrefix(strings.ToLower(cands[i].uri), prefProto+"://")
				pj := strings.HasPrefix(strings.ToLower(cands[j].uri), prefProto+"://")
				if pi != pj {
					return pi
				}
			}
			return cands[i].score < cands[j].score
		})
		if filter.UniqueProtocol && len(cands) > 0 {
			firstScheme := uriScheme(cands[0].uri)
			var uniq []cand
			for _, c := range cands {
				if uriScheme(c.uri) == firstScheme {
					uniq = append(uniq, c)
				}
			}
			cands = uniq
		}
		out := make([]string, 0, len(cands))
		for _, c := range cands {
			out = append(out, c.uri)
		}
		return out
	}

	fileMatches := func(lang, osName, ver string) bool {
		if filter.Language != "" && lang != "" && !strings.EqualFold(strings.TrimSpace(lang), strings.TrimSpace(filter.Language)) {
			return false
		}
		if filter.OS != "" && osName != "" && !strings.EqualFold(strings.TrimSpace(osName), strings.TrimSpace(filter.OS)) {
			return false
		}
		if filter.Version != "" && ver != "" && !strings.EqualFold(strings.TrimSpace(ver), strings.TrimSpace(filter.Version)) {
			return false
		}
		return true
	}

	var entries []MetalinkEntry
	for _, f := range doc.Files {
		if !fileMatches(f.Language, f.OS, f.Version) {
			continue
		}
		var cands []cand
		for _, u := range f.URLs {
			v := resolveURI(u.Value)
			if isSupportedMirror(v) {
				prio := u.Priority
				if prio <= 0 {
					prio = 999999
				}
				cands = append(cands, cand{uri: v, location: u.Location, score: prio})
			}
		}
		uris := filterCands(cands)
		if len(uris) == 0 {
			continue
		}
		entries = append(entries, MetalinkEntry{
			Filename: sanitizeMetalinkFilename(f.Name),
			Size:     f.Size,
			URIs:     uris,
			Checksum: pickBestHash(f.Hashes),
		})
	}

	for _, f := range doc.V3Files {
		if !fileMatches(f.Language, f.OS, f.Version) {
			continue
		}
		var cands []cand
		for _, u := range f.Resources {
			if strings.EqualFold(u.Type, "bittorrent") {
				continue
			}
			v := resolveURI(u.Value)
			if isSupportedMirror(v) {
				cands = append(cands, cand{uri: v, location: u.Location, score: -u.Preference})
			}
		}
		uris := filterCands(cands)
		if len(uris) == 0 {
			continue
		}
		entries = append(entries, MetalinkEntry{
			Filename: sanitizeMetalinkFilename(f.Name),
			Size:     f.Size,
			URIs:     uris,
			Checksum: pickBestHash(f.Hashes),
		})
	}
	return entries, nil
}

func sanitizeMetalinkFilename(raw string) string {
	s := strings.ReplaceAll(strings.TrimSpace(raw), "\\", "/")
	// Strip Windows drive prefix (e.g. "C:") if present.
	if len(s) >= 2 && s[1] == ':' && ((s[0] >= 'a' && s[0] <= 'z') || (s[0] >= 'A' && s[0] <= 'Z')) {
		s = s[2:]
	}
	s = strings.TrimLeft(s, "/")
	var safe []string
	for _, seg := range strings.Split(s, "/") {
		seg = strings.TrimSpace(seg)
		if seg == "" || seg == "." || seg == ".." {
			continue
		}
		safe = append(safe, seg)
	}
	if len(safe) == 0 {
		return ""
	}
	return filepath.Join(safe...)
}

func parseLocationSet(s string) map[string]bool {
	if strings.TrimSpace(s) == "" {
		return nil
	}
	m := make(map[string]bool)
	for _, part := range strings.Split(s, ",") {
		p := strings.ToLower(strings.TrimSpace(part))
		if p != "" {
			m[p] = true
		}
	}
	return m
}

func uriScheme(u string) string {
	if idx := strings.Index(u, "://"); idx > 0 {
		return strings.ToLower(u[:idx])
	}
	return ""
}

func isSupportedMirror(u string) bool {
	lu := strings.ToLower(u)
	return strings.HasPrefix(lu, "http://") ||
		strings.HasPrefix(lu, "https://") ||
		strings.HasPrefix(lu, "ftp://") ||
		strings.HasPrefix(lu, "sftp://")
}

func pickBestHash(hashes []metaHash) checksum.Spec {
	pref := []string{"sha-256", "sha256", "sha-512", "sha512", "sha-1", "sha1", "md5"}
	for _, want := range pref {
		for _, h := range hashes {
			if strings.EqualFold(strings.TrimSpace(h.Type), want) {
				if spec, err := checksum.Parse(h.Type + "=" + strings.TrimSpace(h.Value)); err == nil {
					return spec
				}
			}
		}
	}
	return checksum.Spec{}
}
