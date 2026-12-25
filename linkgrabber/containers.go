package linkgrabber

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"encoding/base64"
	"encoding/hex"
	"encoding/xml"
	"fmt"
	"net/url"
	"regexp"
	"strings"
)

// Standard well-known public keys used by RSDF and CCF link container formats.
var (
	rsdfKeyHex = "8c35192d964dc3182c6f84f3252239eb4a320d2500000000"
	rsdfIVHex  = "a3d5a33cb95ac1f5cbdb1ad25cb0a7aa"

	ccfKeyHex = "12154572112583651833275645184567"
	ccfIVHex  = "12154572112583651833275645184567"
)

// ContainerResult holds URLs and optional package metadata extracted from a link container.
type ContainerResult struct {
	Format      string   `json:"format"`
	PackageName string   `json:"packageName,omitempty"`
	URLs        []string `json:"urls"`
}

// DecodeContainer decodes a .dlc, .ccf, .rsdf, or plain-text link list.
// formatHint may be "dlc", "ccf", "rsdf", "txt", or empty (auto-detect).
func DecodeContainer(data []byte, formatHint string) (*ContainerResult, error) {
	hint := strings.ToLower(strings.TrimPrefix(strings.TrimSpace(formatHint), "."))
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 {
		return nil, fmt.Errorf("empty container data")
	}

	switch hint {
	case "rsdf":
		return DecodeRSDF(trimmed)
	case "ccf":
		return DecodeCCF(trimmed)
	case "dlc":
		return DecodeDLC(trimmed)
	case "txt", "list":
		urls := ExtractURLs(string(trimmed))
		return &ContainerResult{Format: "txt", URLs: urls}, nil
	}

	// Auto-detect
	if res, err := DecodeRSDF(trimmed); err == nil && len(res.URLs) > 0 {
		return res, nil
	}
	if res, err := DecodeCCF(trimmed); err == nil && len(res.URLs) > 0 {
		return res, nil
	}
	if res, err := DecodeDLC(trimmed); err == nil && len(res.URLs) > 0 {
		return res, nil
	}
	urls := ExtractURLs(string(trimmed))
	if len(urls) > 0 {
		return &ContainerResult{Format: "txt", URLs: urls}, nil
	}
	return nil, fmt.Errorf("could not decode container (unsupported format or invalid payload)")
}

// DecodeRSDF decodes an RSDF container (hex-encoded -> AES-192-CFB/CBC -> base64 lines -> URLs).
func DecodeRSDF(data []byte) (*ContainerResult, error) {
	clean := strings.Map(func(r rune) rune {
		if (r >= '0' && r <= '9') || (r >= 'a' && r <= 'f') || (r >= 'A' && r <= 'F') {
			return r
		}
		return -1
	}, string(data))
	if len(clean) < 32 || len(clean)%2 != 0 {
		return nil, fmt.Errorf("invalid RSDF hex payload")
	}
	raw, err := hex.DecodeString(clean)
	if err != nil {
		return nil, fmt.Errorf("rsdf hex decode: %w", err)
	}
	key, _ := hex.DecodeString(rsdfKeyHex)
	iv, _ := hex.DecodeString(rsdfIVHex)
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}

	// Try CFB (standard RSDF) first, then CBC.
	plain := make([]byte, len(raw))
	cipher.NewCFBDecrypter(block, iv).XORKeyStream(plain, raw)
	urls := parseRSDFPlain(plain)
	if len(urls) == 0 && len(raw)%aes.BlockSize == 0 {
		plainCBC := make([]byte, len(raw))
		cipher.NewCBCDecrypter(block, iv).CryptBlocks(plainCBC, raw)
		urls = parseRSDFPlain(unpadBytes(plainCBC))
	}
	if len(urls) == 0 {
		return nil, fmt.Errorf("rsdf contained no valid URLs")
	}
	return &ContainerResult{Format: "rsdf", URLs: urls}, nil
}

func parseRSDFPlain(plain []byte) []string {
	var urls []string
	seen := make(map[string]bool)
	for _, line := range strings.Split(string(plain), "\n") {
		line = strings.TrimSpace(strings.TrimRight(line, "\r\x00"))
		if line == "" {
			continue
		}
		// Standard RSDF lines are prefixed with "CCF: " or raw base64.
		if decoded, err := base64.StdEncoding.DecodeString(line); err == nil {
			line = strings.TrimSpace(string(decoded))
		}
		line = strings.TrimPrefix(line, "CCF: ")
		for _, u := range ExtractURLs(line) {
			if !seen[u] {
				seen[u] = true
				urls = append(urls, u)
			}
		}
	}
	return urls
}

// DecodeCCF decodes a CCF container (AES-128-CBC -> CryptLoad XML).
func DecodeCCF(data []byte) (*ContainerResult, error) {
	if len(data) < aes.BlockSize || len(data)%aes.BlockSize != 0 {
		// Might be base64-encoded CCF
		if dec, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(data))); err == nil && len(dec) >= aes.BlockSize && len(dec)%aes.BlockSize == 0 {
			data = dec
		} else {
			return nil, fmt.Errorf("invalid CCF payload length")
		}
	}
	key, _ := hex.DecodeString(ccfKeyHex)
	iv, _ := hex.DecodeString(ccfIVHex)
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	plain := make([]byte, len(data))
	cipher.NewCBCDecrypter(block, iv).CryptBlocks(plain, data)
	plain = unpadBytes(plain)
	return parseContainerXML("ccf", plain)
}

// DecodeDLC decodes a DLC container (XML or base64-wrapped DLC XML).
// Note: Proprietary JDownloader server-encrypted DLCs require JD's remote key service,
// while local/unencrypted DLC XML (or base64-encoded DLC XML) is decoded offline directly.
func DecodeDLC(data []byte) (*ContainerResult, error) {
	trimmed := bytes.TrimSpace(data)
	// Direct XML
	if bytes.Contains(trimmed, []byte("<dlc")) || bytes.Contains(trimmed, []byte("<package")) {
		return parseContainerXML("dlc", trimmed)
	}
	// Base64-encoded XML
	if dec, err := base64.StdEncoding.DecodeString(string(trimmed)); err == nil {
		if res, xerr := parseContainerXML("dlc", dec); xerr == nil && len(res.URLs) > 0 {
			return res, nil
		}
	}
	return nil, fmt.Errorf("DLC container requires remote key decryption or is not valid DLC XML")
}

type xmlContainer struct {
	Packages []xmlPackage `xml:"content>package"`
	Direct   []xmlPackage `xml:"Packages>Package"`
}

type xmlPackage struct {
	Name  string    `xml:"name,attr"`
	Files []xmlFile `xml:"file"`
	URLs  []string  `xml:"Download>Url"`
}

type xmlFile struct {
	URL string `xml:"url"`
}

func parseContainerXML(format string, raw []byte) (*ContainerResult, error) {
	var parsed xmlContainer
	if err := xml.Unmarshal(raw, &parsed); err != nil {
		// Fallback: regex URL extraction from XML-like payload
		urls := ExtractURLs(string(raw))
		if len(urls) == 0 {
			return nil, fmt.Errorf("%s xml parse: %w", format, err)
		}
		return &ContainerResult{Format: format, URLs: urls}, nil
	}
	res := &ContainerResult{Format: format}
	seen := make(map[string]bool)
	addURL := func(u string) {
		u = strings.TrimSpace(u)
		if decoded, err := base64.StdEncoding.DecodeString(u); err == nil {
			cand := strings.TrimSpace(string(decoded))
			if strings.HasPrefix(cand, "http://") || strings.HasPrefix(cand, "https://") {
				u = cand
			}
		}
		if strings.HasPrefix(u, "http://") || strings.HasPrefix(u, "https://") {
			if !seen[u] {
				seen[u] = true
				res.URLs = append(res.URLs, u)
			}
		}
	}
	for _, pkg := range append(parsed.Packages, parsed.Direct...) {
		if res.PackageName == "" && pkg.Name != "" {
			if dec, err := base64.StdEncoding.DecodeString(pkg.Name); err == nil && isPrintableASCII(dec) {
				res.PackageName = strings.TrimSpace(string(dec))
			} else {
				res.PackageName = strings.TrimSpace(pkg.Name)
			}
		}
		for _, f := range pkg.Files {
			addURL(f.URL)
		}
		for _, u := range pkg.URLs {
			addURL(u)
		}
	}
	if len(res.URLs) == 0 {
		// Fallback to scanning raw text
		for _, u := range ExtractURLs(string(raw)) {
			addURL(u)
		}
	}
	if len(res.URLs) == 0 {
		return nil, fmt.Errorf("%s container contained no URLs", format)
	}
	return res, nil
}

func isPrintableASCII(b []byte) bool {
	if len(b) == 0 {
		return false
	}
	for _, c := range b {
		if c < 0x20 || c > 0x7e {
			return false
		}
	}
	return true
}

var (
	cnlHexKeyRE = regexp.MustCompile(`['"]([0-9a-fA-F]{32})['"]`)
	urlExtractRE = regexp.MustCompile(`https?://[^\s"'<>\]\)]+`)
)

// ParseClickNLoad decrypts a Click'n'Load v2 payload (`POST /flash/addcrypted2`).
// jk is the JavaScript snippet returning a 32-char hex AES-128 key (e.g. `function f(){ return '0123...';}`).
// crypted is the base64-encoded AES-128-CBC ciphertext (IV = key).
func ParseClickNLoad(cryptedB64, jk string) ([]string, error) {
	keyHex := ""
	if m := cnlHexKeyRE.FindStringSubmatch(jk); len(m) == 2 {
		keyHex = m[1]
	} else {
		trimmed := strings.TrimSpace(jk)
		if len(trimmed) == 32 {
			if _, err := hex.DecodeString(trimmed); err == nil {
				keyHex = trimmed
			}
		}
	}
	if keyHex == "" {
		return nil, fmt.Errorf("could not extract 32-char hex AES key from jk parameter")
	}
	key, err := hex.DecodeString(keyHex)
	if err != nil {
		return nil, fmt.Errorf("invalid hex key: %w", err)
	}

	// Some Click'n'Load clients URL-encode or leave spaces instead of '+' in base64.
	cleanB64 := strings.ReplaceAll(strings.TrimSpace(cryptedB64), " ", "+")
	if unesc, err := url.QueryUnescape(cleanB64); err == nil && len(unesc) > 0 {
		if _, berr := base64.StdEncoding.DecodeString(strings.ReplaceAll(unesc, " ", "+")); berr == nil {
			cleanB64 = strings.ReplaceAll(unesc, " ", "+")
		}
	}
	ciphertext, err := base64.StdEncoding.DecodeString(cleanB64)
	if err != nil {
		return nil, fmt.Errorf("decode crypted base64: %w", err)
	}
	if len(ciphertext) == 0 || len(ciphertext)%aes.BlockSize != 0 {
		return nil, fmt.Errorf("invalid crypted payload length %d", len(ciphertext))
	}

	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	plain := make([]byte, len(ciphertext))
	cipher.NewCBCDecrypter(block, key).CryptBlocks(plain, ciphertext)
	plain = unpadBytes(plain)

	urls := ExtractURLs(string(plain))
	if len(urls) == 0 {
		return nil, fmt.Errorf("decrypted Click'n'Load payload contained no URLs")
	}
	return urls, nil
}

// ExtractURLs scans arbitrary text and returns deduplicated http/https URLs.
func ExtractURLs(text string) []string {
	matches := urlExtractRE.FindAllString(text, -1)
	seen := make(map[string]bool, len(matches))
	out := make([]string, 0, len(matches))
	for _, m := range matches {
		m = strings.TrimRight(m, ".,;:")
		if m == "" || seen[m] {
			continue
		}
		seen[m] = true
		out = append(out, m)
	}
	return out
}

func unpadBytes(b []byte) []byte {
	b = bytes.TrimRight(b, "\x00")
	if len(b) == 0 {
		return b
	}
	pad := int(b[len(b)-1])
	if pad > 0 && pad <= aes.BlockSize && pad <= len(b) {
		allMatch := true
		for i := len(b) - pad; i < len(b); i++ {
			if int(b[i]) != pad {
				allMatch = false
				break
			}
		}
		if allMatch {
			return b[:len(b)-pad]
		}
	}
	return b
}
