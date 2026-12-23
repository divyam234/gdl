package bt

import (
	"crypto/sha1"
	"encoding/base32"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

// InfoHash is a 20-byte SHA-1 BitTorrent v1 info hash.
type InfoHash [20]byte

func (h InfoHash) Hex() string {
	return hex.EncodeToString(h[:])
}

func (h InfoHash) IsZero() bool {
	var z InfoHash
	return h == z
}

// ParseInfoHash parses a 40-char hex or 32-char base32 info hash.
func ParseInfoHash(s string) (InfoHash, error) {
	var h InfoHash
	s = strings.TrimSpace(s)
	switch len(s) {
	case 40:
		b, err := hex.DecodeString(s)
		if err != nil {
			return h, fmt.Errorf("bt: invalid hex info hash: %w", err)
		}
		copy(h[:], b)
		return h, nil
	case 32:
		b, err := base32.StdEncoding.DecodeString(strings.ToUpper(s))
		if err != nil {
			return h, fmt.Errorf("bt: invalid base32 info hash: %w", err)
		}
		if len(b) != 20 {
			return h, errors.New("bt: decoded base32 info hash is not 20 bytes")
		}
		copy(h[:], b)
		return h, nil
	default:
		return h, fmt.Errorf("bt: unsupported info hash length %d", len(s))
	}
}

// FileSpec describes a single file inside a torrent.
type FileSpec struct {
	Index  int      // 1-based index (matches aria2c)
	Path   []string // relative path segments
	Length int64
	Offset int64 // byte offset in concatenated torrent stream
}

func (f FileSpec) RelPath() string {
	return filepath.Join(f.Path...)
}

// Metainfo represents a parsed .torrent file or BEP 9 info dictionary.
type Metainfo struct {
	InfoHash     InfoHash
	RawInfo      []byte
	Name         string
	PieceLength  int64
	Pieces       [][20]byte
	Files        []FileSpec
	TotalLength  int64
	IsMultiFile  bool
	Private      bool
	Announce     string
	AnnounceList [][]string
	URLList      []string // BEP 19 WebSeeds
	Comment      string
	CreatedBy    string
	CreationDate int64
}

func (m *Metainfo) NumPieces() int {
	return len(m.Pieces)
}

func (m *Metainfo) PieceSize(index int) int64 {
	if index < 0 || index >= len(m.Pieces) {
		return 0
	}
	if index == len(m.Pieces)-1 {
		rem := m.TotalLength % m.PieceLength
		if rem != 0 {
			return rem
		}
	}
	return m.PieceLength
}

// Trackers returns a deduplicated flat list of all tracker URLs across announce and announce-list.
func (m *Metainfo) Trackers() []string {
	seen := make(map[string]struct{})
	var out []string
	add := func(u string) {
		u = strings.TrimSpace(u)
		if u == "" {
			return
		}
		if _, ok := seen[u]; ok {
			return
		}
		seen[u] = struct{}{}
		out = append(out, u)
	}
	for _, tier := range m.AnnounceList {
		for _, u := range tier {
			add(u)
		}
	}
	add(m.Announce)
	return out
}

// ParseMetainfo parses a complete .torrent file.
func ParseMetainfo(data []byte) (*Metainfo, error) {
	dict, rawInfo, err := DecodeDictWithRawInfo(data)
	if err != nil {
		return nil, fmt.Errorf("bt: parse torrent: %w", err)
	}
	if len(rawInfo) == 0 {
		return nil, errors.New("bt: missing info dictionary")
	}
	infoDict := asDict(dict["info"])
	if infoDict == nil {
		return nil, errors.New("bt: info field is not a dictionary")
	}
	meta, err := parseInfoDict(infoDict, rawInfo)
	if err != nil {
		return nil, err
	}
	meta.Announce = asString(dict["announce"])
	if al := asList(dict["announce-list"]); len(al) > 0 {
		for _, tierAny := range al {
			tierList := asList(tierAny)
			var tier []string
			for _, uAny := range tierList {
				if u := strings.TrimSpace(asString(uAny)); u != "" {
					tier = append(tier, u)
				}
			}
			if len(tier) > 0 {
				meta.AnnounceList = append(meta.AnnounceList, tier)
			}
		}
	}
	if meta.Announce != "" && len(meta.AnnounceList) == 0 {
		meta.AnnounceList = [][]string{{meta.Announce}}
	}
	// BEP 19 url-list can be a single string or a list of strings.
	if ul := dict["url-list"]; ul != nil {
		switch x := ul.(type) {
		case string:
			if strings.TrimSpace(x) != "" {
				meta.URLList = append(meta.URLList, strings.TrimSpace(x))
			}
		case []any:
			for _, item := range x {
				if s := strings.TrimSpace(asString(item)); s != "" {
					meta.URLList = append(meta.URLList, s)
				}
			}
		}
	}
	meta.Comment = asString(dict["comment"])
	meta.CreatedBy = asString(dict["created by"])
	if cd, ok := asInt64(dict["creation date"]); ok {
		meta.CreationDate = cd
	}
	return meta, nil
}

// ParseInfoBytes parses a raw BEP 9 info dictionary (from ut_metadata) into a Metainfo.
func ParseInfoBytes(rawInfo []byte) (*Metainfo, error) {
	val, err := Decode(rawInfo)
	if err != nil {
		return nil, fmt.Errorf("bt: parse info bytes: %w", err)
	}
	infoDict := asDict(val)
	if infoDict == nil {
		return nil, errors.New("bt: info bytes did not decode to dictionary")
	}
	return parseInfoDict(infoDict, rawInfo)
}

func parseInfoDict(infoDict map[string]any, rawInfo []byte) (*Metainfo, error) {
	name := sanitizePathSegment(asString(infoDict["name"]))
	if name == "" {
		name = "torrent"
	}
	pieceLen, ok := asInt64(infoDict["piece length"])
	if !ok || pieceLen <= 0 {
		return nil, errors.New("bt: invalid or missing piece length")
	}
	piecesRaw := asString(infoDict["pieces"])
	if len(piecesRaw) == 0 || len(piecesRaw)%20 != 0 {
		return nil, fmt.Errorf("bt: invalid pieces length %d", len(piecesRaw))
	}
	numPieces := len(piecesRaw) / 20
	pieces := make([][20]byte, numPieces)
	for i := 0; i < numPieces; i++ {
		copy(pieces[i][:], piecesRaw[i*20:(i+1)*20])
	}

	rawCopy := make([]byte, len(rawInfo))
	copy(rawCopy, rawInfo)
	meta := &Metainfo{
		InfoHash:    sha1.Sum(rawCopy),
		RawInfo:     rawCopy,
		Name:        name,
		PieceLength: pieceLen,
		Pieces:      pieces,
	}
	if priv, ok := asInt64(infoDict["private"]); ok && priv == 1 {
		meta.Private = true
	}

	if filesList := asList(infoDict["files"]); len(filesList) > 0 {
		meta.IsMultiFile = true
		var offset int64
		for i, fAny := range filesList {
			fd := asDict(fAny)
			if fd == nil {
				return nil, errors.New("bt: invalid file entry in multi-file torrent")
			}
			length, ok := asInt64(fd["length"])
			if !ok || length < 0 {
				return nil, errors.New("bt: invalid file length in multi-file torrent")
			}
			pathList := asList(fd["path"])
			if len(pathList) == 0 {
				return nil, errors.New("bt: empty file path in multi-file torrent")
			}
			segs := make([]string, 0, len(pathList)+1)
			segs = append(segs, name)
			for _, pAny := range pathList {
				seg := sanitizePathSegment(asString(pAny))
				if seg != "" {
					segs = append(segs, seg)
				}
			}
			meta.Files = append(meta.Files, FileSpec{
				Index:  i + 1,
				Path:   segs,
				Length: length,
				Offset: offset,
			})
			offset += length
		}
		meta.TotalLength = offset
	} else {
		length, ok := asInt64(infoDict["length"])
		if !ok || length < 0 {
			return nil, errors.New("bt: invalid or missing length in single-file torrent")
		}
		meta.TotalLength = length
		meta.Files = []FileSpec{{
			Index:  1,
			Path:   []string{name},
			Length: length,
			Offset: 0,
		}}
	}

	expectedPieces := (meta.TotalLength + pieceLen - 1) / pieceLen
	if meta.TotalLength == 0 {
		expectedPieces = 0
	}
	if int64(numPieces) < expectedPieces {
		return nil, fmt.Errorf("bt: piece count %d smaller than expected %d", numPieces, expectedPieces)
	}
	return meta, nil
}

func sanitizePathSegment(seg string) string {
	seg = strings.ReplaceAll(seg, "\\", "_")
	seg = strings.ReplaceAll(seg, "/", "_")
	seg = strings.TrimSpace(seg)
	if seg == "" || seg == "." || seg == ".." {
		return "_"
	}
	return seg
}

// Magnet represents a parsed magnet:? URI.
type Magnet struct {
	InfoHash    InfoHash
	DisplayName string
	Trackers    []string
	WebSeeds    []string
	Peers       []string // x.pe direct peer hints (host:port)
	ExactLength int64
}

// ParseMagnet parses a magnet URI (BEP 9).
func ParseMagnet(uri string) (*Magnet, error) {
	if !IsMagnet(uri) {
		return nil, errors.New("bt: not a magnet URI")
	}
	u, err := url.Parse(uri)
	if err != nil {
		return nil, fmt.Errorf("bt: invalid magnet URI: %w", err)
	}
	q := u.Query()
	m := &Magnet{
		DisplayName: q.Get("dn"),
	}
	var foundHash bool
	for _, xt := range q["xt"] {
		lower := strings.ToLower(xt)
		if strings.HasPrefix(lower, "urn:btih:") {
			h, err := ParseInfoHash(xt[len("urn:btih:"):])
			if err != nil {
				return nil, err
			}
			m.InfoHash = h
			foundHash = true
			break
		}
	}
	if !foundHash {
		return nil, errors.New("bt: magnet URI missing urn:btih info hash")
	}
	seenTr := make(map[string]struct{})
	for _, tr := range q["tr"] {
		tr = strings.TrimSpace(tr)
		if tr == "" {
			continue
		}
		if _, ok := seenTr[tr]; !ok {
			seenTr[tr] = struct{}{}
			m.Trackers = append(m.Trackers, tr)
		}
	}
	for _, ws := range q["ws"] {
		if ws = strings.TrimSpace(ws); ws != "" {
			m.WebSeeds = append(m.WebSeeds, ws)
		}
	}
	for _, pe := range q["x.pe"] {
		if pe = strings.TrimSpace(pe); pe != "" {
			m.Peers = append(m.Peers, pe)
		}
	}
	if xl := q.Get("xl"); xl != "" {
		if n, err := strconv.ParseInt(xl, 10, 64); err == nil && n > 0 {
			m.ExactLength = n
		}
	}
	return m, nil
}

// IsMagnet reports whether s is a magnet: URI.
func IsMagnet(s string) bool {
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(s)), "magnet:")
}

// IsTorrentPath reports whether s looks like a .torrent file path or URL.
func IsTorrentPath(s string) bool {
	s = strings.TrimSpace(s)
	lower := strings.ToLower(s)
	if idx := strings.IndexAny(lower, "?#"); idx >= 0 {
		lower = lower[:idx]
	}
	return strings.HasSuffix(lower, ".torrent")
}

// IsTorrentSource reports whether s is a magnet URI or .torrent path/URL.
func IsTorrentSource(s string) bool {
	return IsMagnet(s) || IsTorrentPath(s)
}

// BuildTorrent creates a valid .torrent file from a local file or directory.
func BuildTorrent(rootPath string, pieceLength int64, trackers []string, comment string) ([]byte, *Metainfo, error) {
	if pieceLength <= 0 {
		pieceLength = 256 * 1024
	}
	fi, err := os.Stat(rootPath)
	if err != nil {
		return nil, nil, err
	}
	baseName := filepath.Base(rootPath)
	info := map[string]any{
		"name":         baseName,
		"piece length": pieceLength,
	}

	var inputFiles []string
	var fileEntries []any
	if fi.IsDir() {
		err = filepath.Walk(rootPath, func(p string, st os.FileInfo, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if st.IsDir() {
				return nil
			}
			inputFiles = append(inputFiles, p)
			return nil
		})
		if err != nil {
			return nil, nil, err
		}
		sort.Strings(inputFiles)
		for _, p := range inputFiles {
			rel, err := filepath.Rel(rootPath, p)
			if err != nil {
				return nil, nil, err
			}
			st, err := os.Stat(p)
			if err != nil {
				return nil, nil, err
			}
			segs := strings.Split(filepath.ToSlash(rel), "/")
			anySegs := make([]any, len(segs))
			for i, s := range segs {
				anySegs[i] = s
			}
			fileEntries = append(fileEntries, map[string]any{
				"length": st.Size(),
				"path":   anySegs,
			})
		}
		info["files"] = fileEntries
	} else {
		inputFiles = []string{rootPath}
		info["length"] = fi.Size()
	}

	// Hash all files concatenated in pieceLength chunks.
	var piecesBuf []byte
	buf := make([]byte, pieceLength)
	filled := 0
	for _, p := range inputFiles {
		f, err := os.Open(p)
		if err != nil {
			return nil, nil, err
		}
		for {
			n, rerr := f.Read(buf[filled:])
			if n > 0 {
				filled += n
				if int64(filled) == pieceLength {
					sum := sha1.Sum(buf[:filled])
					piecesBuf = append(piecesBuf, sum[:]...)
					filled = 0
				}
			}
			if rerr == io.EOF {
				break
			}
			if rerr != nil {
				f.Close()
				return nil, nil, rerr
			}
		}
		f.Close()
	}
	if filled > 0 {
		sum := sha1.Sum(buf[:filled])
		piecesBuf = append(piecesBuf, sum[:]...)
	}
	info["pieces"] = string(piecesBuf)

	root := map[string]any{
		"info":          info,
		"created by":    "gdl",
		"creation date": time.Now().Unix(),
	}
	if comment != "" {
		root["comment"] = comment
	}
	if len(trackers) > 0 {
		root["announce"] = trackers[0]
		if len(trackers) > 1 {
			al := make([]any, 0, len(trackers))
			for _, tr := range trackers {
				al = append(al, []any{tr})
			}
			root["announce-list"] = al
		}
	}
	encoded, err := Encode(root)
	if err != nil {
		return nil, nil, err
	}
	meta, err := ParseMetainfo(encoded)
	if err != nil {
		return nil, nil, err
	}
	return encoded, meta, nil
}
