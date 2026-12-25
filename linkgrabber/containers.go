package linkgrabber

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
)

// Standard well-known public keys used by RSDF and CCF link container formats.
var (
	rsdfKeyHex = "8c35192d964dc3182c6f84f3252239eb4a320d2500000000"
	rsdfIVHex  = "a3d5a33cb95ac1f5cbdb1ad25cb0a7aa"

	ccfKeyHex = "12154572112583651833275645184567"
	ccfIVHex  = "12154572112583651833275645184567"
	// Well-known public client credentials for JDownloader's remote dlcrypt key-exchange service.
	defaultDLCJDServiceURL = "https://service.jdownloader.org/dlcrypt/service.php"
	defaultDLCDcryptURL    = "http://dcrypt.it/decrypt/paste"
	defaultDLCDestType     = "pylo"
	defaultDLCAppKey       = "cb99b5cbc24db398"
	defaultDLCAppIV        = "9bc24cb995cb8db3"
	dlcKeySuffixLen        = 88
)

// ContainerResult holds URLs and optional package metadata extracted from a link container.
type ContainerResult struct {
	Format      string   `json:"format"`
	PackageName string   `json:"packageName,omitempty"`
	URLs        []string `json:"urls"`
}

// DLCDecryptConfig configures remote decryption for server-encrypted .dlc containers.
type DLCDecryptConfig struct {
	HTTPClient    *http.Client
	JDServiceURL  string
	DcryptURL     string
	DestType      string
	AppKey        []byte
	AppIV         []byte
	DisableRemote bool
}

// DefaultDLCDecryptConfig returns the default remote dlcrypt configuration
// (JDownloader dlcrypt key-exchange primary with dcrypt.it fallback).
func DefaultDLCDecryptConfig() DLCDecryptConfig {
	return DLCDecryptConfig{
		HTTPClient:   &http.Client{Timeout: 15 * time.Second},
		JDServiceURL: defaultDLCJDServiceURL,
		DcryptURL:    defaultDLCDcryptURL,
		DestType:     defaultDLCDestType,
		AppKey:       []byte(defaultDLCAppKey),
		AppIV:        []byte(defaultDLCAppIV),
	}
}

func resolveDLCConfig(cfg *DLCDecryptConfig) DLCDecryptConfig {
	out := DefaultDLCDecryptConfig()
	if cfg == nil {
		return out
	}
	if cfg.HTTPClient != nil {
		out.HTTPClient = cfg.HTTPClient
	}
	if strings.TrimSpace(cfg.JDServiceURL) != "" {
		out.JDServiceURL = strings.TrimSpace(cfg.JDServiceURL)
	}
	if strings.TrimSpace(cfg.DcryptURL) != "" {
		out.DcryptURL = strings.TrimSpace(cfg.DcryptURL)
	}
	if strings.TrimSpace(cfg.DestType) != "" {
		out.DestType = strings.TrimSpace(cfg.DestType)
	}
	if len(cfg.AppKey) > 0 {
		out.AppKey = cfg.AppKey
	}
	if len(cfg.AppIV) > 0 {
		out.AppIV = cfg.AppIV
	}
	out.DisableRemote = cfg.DisableRemote
	return out
}

// DecodeContainer decodes a .dlc, .ccf, .rsdf, or plain-text link list.
// formatHint may be "dlc", "ccf", "rsdf", "txt", or empty (auto-detect).
func DecodeContainer(data []byte, formatHint string) (*ContainerResult, error) {
	return DecodeContainerContext(context.Background(), data, formatHint, nil)
}

// DecodeContainerContext decodes a .dlc, .ccf, .rsdf, or plain-text link list with context support
// for remote dlcrypt decryption of server-encrypted .dlc containers.
func DecodeContainerContext(ctx context.Context, data []byte, formatHint string, cfg *DLCDecryptConfig) (*ContainerResult, error) {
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
		return DecodeDLCContext(ctx, trimmed, cfg)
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
	if res, err := DecodeDLCContext(ctx, trimmed, cfg); err == nil && len(res.URLs) > 0 {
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

// DecodeDLC decodes a DLC container (local XML, base64-wrapped XML, or server-encrypted DLC via remote dlcrypt).
func DecodeDLC(data []byte) (*ContainerResult, error) {
	return DecodeDLCContext(context.Background(), data, nil)
}

// DecodeDLCContext decodes a DLC container offline when possible, and falls back to remote
// JDownloader dlcrypt key-exchange (with dcrypt.it fallback) for server-encrypted .dlc files.
func DecodeDLCContext(ctx context.Context, data []byte, cfg *DLCDecryptConfig) (*ContainerResult, error) {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 {
		return nil, fmt.Errorf("empty DLC container")
	}
	// 1. Direct unencrypted DLC XML
	if bytes.Contains(trimmed, []byte("<dlc")) || bytes.Contains(trimmed, []byte("<package")) {
		return parseContainerXML("dlc", trimmed)
	}
	// 2. Base64-encoded unencrypted DLC XML
	if dec, err := base64.StdEncoding.DecodeString(string(trimmed)); err == nil {
		if res, xerr := parseContainerXML("dlc", dec); xerr == nil && len(res.URLs) > 0 {
			return res, nil
		}
	}

	resolved := resolveDLCConfig(cfg)
	if resolved.DisableRemote {
		return nil, fmt.Errorf("DLC container requires remote dlcrypt decryption (disabled)")
	}
	if !looksLikeEncryptedDLC(trimmed) {
		return nil, fmt.Errorf("payload is not a valid DLC container")
	}

	// 3. Remote JDownloader dlcrypt key-exchange (primary)
	jdRes, jdErr := decryptDLCRemoteJD(ctx, string(trimmed), resolved)
	if jdErr == nil && len(jdRes.URLs) > 0 {
		return jdRes, nil
	}

	// 4. Fallback to dcrypt.it paste API
	if resolved.DcryptURL != "" {
		dcRes, dcErr := decryptDLCRemoteDcrypt(ctx, string(trimmed), resolved)
		if dcErr == nil && len(dcRes.URLs) > 0 {
			return dcRes, nil
		}
		return nil, fmt.Errorf("remote DLC decryption failed (dlcrypt: %v; dcrypt.it: %v)", jdErr, dcErr)
	}
	return nil, fmt.Errorf("remote DLC decryption failed: %w", jdErr)
}

var (
	dlcRCTagRE      = regexp.MustCompile(`(?is)<rc>([\s\S]+?)</rc>`)
	dlcTextareaRE   = regexp.MustCompile(`(?is)<textarea[^>]*>([\s\S]+?)</textarea>`)
	dlcB64ChunkRE   = regexp.MustCompile(`[A-Za-z0-9+/=]{64,}`)
	dlcEncryptedRE  = regexp.MustCompile(`^[A-Za-z0-9+/=_\-\r\n\t ]+$`)
)

func looksLikeEncryptedDLC(b []byte) bool {
	s := strings.TrimSpace(string(b))
	if len(s) < dlcKeySuffixLen+16 {
		return false
	}
	if strings.Contains(s, "://") || strings.HasPrefix(s, "<") {
		return false
	}
	return dlcEncryptedRE.MatchString(s)
}

func cleanDLCBase64(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '+' || c == '/' || c == '=':
			b.WriteByte(c)
		case c == '-':
			b.WriteByte('+')
		case c == '_':
			b.WriteByte('/')
		}
	}
	cleaned := b.String()
	if idx := strings.LastIndexByte(cleaned, '='); idx != -1 {
		cleaned = cleaned[:idx+1]
	}
	for len(cleaned)%4 != 0 {
		cleaned += "="
	}
	return cleaned
}

func decodeDLCBase64(s string) ([]byte, error) {
	return base64.StdEncoding.DecodeString(cleanDLCBase64(s))
}

func decryptDLCRemoteJD(ctx context.Context, rawDLC string, cfg DLCDecryptConfig) (*ContainerResult, error) {
	// Strip whitespace so the trailing 88-char DLC key is exact.
	compact := strings.Map(func(r rune) rune {
		if r == ' ' || r == '\r' || r == '\n' || r == '\t' {
			return -1
		}
		return r
	}, rawDLC)
	if len(compact) < dlcKeySuffixLen+16 {
		return nil, fmt.Errorf("DLC payload too short (%d chars)", len(compact))
	}

	dlcKey := compact[len(compact)-dlcKeySuffixLen:]
	encPayload, err := decodeDLCBase64(compact[:len(compact)-dlcKeySuffixLen])
	if err != nil {
		return nil, fmt.Errorf("decode DLC ciphertext: %w", err)
	}
	if len(encPayload) == 0 || len(encPayload)%aes.BlockSize != 0 {
		return nil, fmt.Errorf("invalid DLC ciphertext length %d", len(encPayload))
	}

	sep := "?"
	if strings.Contains(cfg.JDServiceURL, "?") {
		sep = "&"
	}
	reqURL := fmt.Sprintf("%s%ssrcType=dlc&destType=%s&data=%s",
		cfg.JDServiceURL, sep, url.QueryEscape(cfg.DestType), url.QueryEscape(dlcKey))

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, reqURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (compatible; gdl)")
	req.Header.Set("Accept", "*/*")

	resp, err := cfg.HTTPClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("dlcrypt request: %w", err)
	}
	defer resp.Body.Close()

	bodyBytes, err := io.ReadAll(io.LimitReader(resp.Body, 256*1024))
	if err != nil {
		return nil, fmt.Errorf("read dlcrypt response: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("dlcrypt HTTP %d", resp.StatusCode)
	}

	rcB64 := extractDLCRC(strings.TrimSpace(string(bodyBytes)))
	if rcB64 == "" {
		return nil, fmt.Errorf("dlcrypt response missing <rc> key")
	}

	rcBytes, err := decodeDLCBase64(rcB64)
	if err != nil {
		return nil, fmt.Errorf("decode dlcrypt rc: %w", err)
	}
	if len(rcBytes) == 0 || len(rcBytes)%aes.BlockSize != 0 {
		return nil, fmt.Errorf("invalid dlcrypt rc length %d", len(rcBytes))
	}

	appBlock, err := aes.NewCipher(cfg.AppKey)
	if err != nil {
		return nil, fmt.Errorf("dlcrypt app cipher: %w", err)
	}
	decryptedRC := make([]byte, len(rcBytes))
	cipher.NewCBCDecrypter(appBlock, cfg.AppIV).CryptBlocks(decryptedRC, rcBytes)

	type keyIV struct {
		key []byte
		iv  []byte
	}
	var candidates []keyIV
	switch len(decryptedRC) {
	case 16:
		candidates = append(candidates, keyIV{key: decryptedRC, iv: decryptedRC})
	case 32:
		candidates = append(candidates, keyIV{key: decryptedRC[:16], iv: decryptedRC[16:32]})
		if hexKey, herr := hex.DecodeString(string(decryptedRC)); herr == nil && len(hexKey) == 16 {
			candidates = append(candidates, keyIV{key: hexKey, iv: hexKey})
		}
	default:
		trimmedRC := unpadBytes(decryptedRC)
		if len(trimmedRC) == 16 {
			candidates = append(candidates, keyIV{key: trimmedRC, iv: trimmedRC})
		} else {
			return nil, fmt.Errorf("unexpected decrypted dlcrypt key length %d", len(decryptedRC))
		}
	}

	var lastErr error
	for _, cand := range candidates {
		dataBlock, cerr := aes.NewCipher(cand.key)
		if cerr != nil {
			lastErr = cerr
			continue
		}
		plain := make([]byte, len(encPayload))
		cipher.NewCBCDecrypter(dataBlock, cand.iv).CryptBlocks(plain, encPayload)
		plain = bytes.TrimSpace(bytes.TrimRight(plain, "\x00"))
		if len(plain) == 0 {
			lastErr = fmt.Errorf("empty decrypted DLC payload")
			continue
		}

		var xmlBytes []byte
		if plain[0] == '<' {
			xmlBytes = plain
		} else if dec, derr := decodeDLCBase64(string(plain)); derr == nil && len(dec) > 0 {
			xmlBytes = bytes.TrimRight(dec, "\x00")
		} else if chunk := dlcB64ChunkRE.FindString(string(plain)); chunk != "" {
			if dec, derr := decodeDLCBase64(chunk); derr == nil && len(dec) > 0 {
				xmlBytes = bytes.TrimRight(dec, "\x00")
			}
		}
		if len(xmlBytes) == 0 {
			lastErr = fmt.Errorf("decrypted DLC payload is neither XML nor base64")
			continue
		}
		res, perr := parseContainerXML("dlc", xmlBytes)
		if perr == nil && len(res.URLs) > 0 {
			return res, nil
		}
		lastErr = perr
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("could not decrypt DLC payload")
	}
	return nil, lastErr
}

func extractDLCRC(raw string) string {
	if m := dlcRCTagRE.FindStringSubmatch(raw); len(m) == 2 {
		return strings.TrimSpace(m[1])
	}
	if strings.HasPrefix(raw, "{") {
		var obj struct {
			RC string `json:"rc"`
		}
		if err := json.Unmarshal([]byte(raw), &obj); err == nil && strings.TrimSpace(obj.RC) != "" {
			return strings.TrimSpace(obj.RC)
		}
	}
	if len(raw) >= 20 && dlcEncryptedRE.MatchString(raw) && !strings.Contains(raw, "<") {
		return raw
	}
	return ""
}

func decryptDLCRemoteDcrypt(ctx context.Context, rawDLC string, cfg DLCDecryptConfig) (*ContainerResult, error) {
	form := url.Values{}
	form.Set("content", strings.TrimSpace(rawDLC))

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, cfg.DcryptURL, strings.NewReader(form.Encode()))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Referer", "http://dcrypt.it/")
	req.Header.Set("User-Agent", "Mozilla/5.0 (compatible; gdl)")

	resp, err := cfg.HTTPClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("dcrypt.it request: %w", err)
	}
	defer resp.Body.Close()

	bodyBytes, err := io.ReadAll(io.LimitReader(resp.Body, 1024*1024))
	if err != nil {
		return nil, fmt.Errorf("read dcrypt.it response: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("dcrypt.it HTTP %d", resp.StatusCode)
	}

	payload := strings.TrimSpace(string(bodyBytes))
	if m := dlcTextareaRE.FindStringSubmatch(payload); len(m) == 2 {
		payload = strings.TrimSpace(m[1])
	}

	var parsed struct {
		Success struct {
			Links []string `json:"links"`
		} `json:"success"`
		FormErrors map[string][]string `json:"form_errors"`
	}
	if err := json.Unmarshal([]byte(payload), &parsed); err != nil {
		return nil, fmt.Errorf("parse dcrypt.it JSON: %w", err)
	}

	seen := make(map[string]bool, len(parsed.Success.Links))
	var urls []string
	for _, u := range parsed.Success.Links {
		u = strings.TrimSpace(u)
		if (strings.HasPrefix(u, "http://") || strings.HasPrefix(u, "https://")) && !seen[u] {
			seen[u] = true
			urls = append(urls, u)
		}
	}
	if len(urls) == 0 {
		return nil, fmt.Errorf("dcrypt.it returned no links")
	}
	return &ContainerResult{Format: "dlc", URLs: urls}, nil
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
		u = strings.TrimPrefix(u, "<![CDATA[")
		u = strings.TrimSuffix(u, "]]>")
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
