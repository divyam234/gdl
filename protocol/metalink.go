package protocol

import (
	"encoding/xml"
	"os"
	"sort"
	"strings"

	"github.com/divyam234/gdl/checksum"
)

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
	Name   string       `xml:"name,attr"`
	Size   int64        `xml:"size"`
	Hashes []metaHash   `xml:"hash"`
	URLs   []metaV4URL  `xml:"url"`
}

type metaV4URL struct {
	Priority int    `xml:"priority,attr"`
	Value    string `xml:",chardata"`
}

type metaV3File struct {
	Name      string       `xml:"name,attr"`
	Size      int64        `xml:"size"`
	Hashes    []metaHash   `xml:"verification>hash"`
	Resources []metaV3URL  `xml:"resources>url"`
}

type metaV3URL struct {
	Type       string `xml:"type,attr"`
	Preference int    `xml:"preference,attr"`
	Value      string `xml:",chardata"`
}

type metaHash struct {
	Type  string `xml:"type,attr"`
	Value string `xml:",chardata"`
}

// ParseMetalinkFile parses a Metalink v3/v4 XML file, returning only HTTP/HTTPS/FTP/SFTP mirrors
// and silently skipping any BitTorrent/magnet entries.
func ParseMetalinkFile(path string) ([]MetalinkEntry, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return ParseMetalink(data)
}

// ParseMetalink parses Metalink v3/v4 XML bytes into non-torrent download entries.
func ParseMetalink(data []byte) ([]MetalinkEntry, error) {
	var doc metalinkV4
	if err := xml.Unmarshal(data, &doc); err != nil {
		return nil, err
	}

	var entries []MetalinkEntry
	for _, f := range doc.Files {
		sort.SliceStable(f.URLs, func(i, j int) bool {
			return f.URLs[i].Priority < f.URLs[j].Priority
		})
		var uris []string
		for _, u := range f.URLs {
			v := strings.TrimSpace(u.Value)
			if isSupportedMirror(v) {
				uris = append(uris, v)
			}
		}
		if len(uris) == 0 {
			continue
		}
		entries = append(entries, MetalinkEntry{
			Filename: f.Name,
			Size:     f.Size,
			URIs:     uris,
			Checksum: pickBestHash(f.Hashes),
		})
	}

	for _, f := range doc.V3Files {
		sort.SliceStable(f.Resources, func(i, j int) bool {
			return f.Resources[i].Preference > f.Resources[j].Preference
		})
		var uris []string
		for _, u := range f.Resources {
			if strings.EqualFold(u.Type, "bittorrent") {
				continue
			}
			v := strings.TrimSpace(u.Value)
			if isSupportedMirror(v) {
				uris = append(uris, v)
			}
		}
		if len(uris) == 0 {
			continue
		}
		entries = append(entries, MetalinkEntry{
			Filename: f.Name,
			Size:     f.Size,
			URIs:     uris,
			Checksum: pickBestHash(f.Hashes),
		})
	}
	return entries, nil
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
