package hoster

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
)

var (
	megaNewFileRE = regexp.MustCompile(`mega\.(?:co\.)?nz/file/([A-Za-z0-9_-]+)#([A-Za-z0-9_-]+)`)
	megaOldFileRE = regexp.MustCompile(`mega\.(?:co\.)?nz/#!([A-Za-z0-9_-]+)!([A-Za-z0-9_-]+)`)
)

// MegaResolver resolves public Mega.nz file links and provides pure-Go AES-128-CTR decryption.
type MegaResolver struct {
	APIBase string // defaults to https://g.api.mega.co.nz/cs
}

func (r *MegaResolver) Name() string      { return "mega" }
func (r *MegaResolver) Domains() []string { return []string{"mega.nz", "mega.co.nz"} }

func (r *MegaResolver) Match(u *url.URL) bool {
	h := strings.ToLower(u.Hostname())
	return h == "mega.nz" || strings.HasSuffix(h, ".mega.nz") || h == "mega.co.nz" || strings.HasSuffix(h, ".mega.co.nz")
}

// DecodeMegaKey decodes a 32-byte base64url Mega file key into its 16-byte AES key and 8-byte CTR nonce.
func DecodeMegaKey(keyB64 string) (aesKey []byte, nonce []byte, err error) {
	raw, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(keyB64, "="))
	if err != nil {
		return nil, nil, fmt.Errorf("mega key base64url decode: %w", err)
	}
	if len(raw) != 32 {
		return nil, nil, fmt.Errorf("mega key must be 32 bytes, got %d", len(raw))
	}
	aesKey = make([]byte, 16)
	for i := 0; i < 16; i++ {
		aesKey[i] = raw[i] ^ raw[i+16]
	}
	nonce = make([]byte, 8)
	copy(nonce, raw[16:24])
	return aesKey, nonce, nil
}

// DecryptMegaAttributes decrypts Mega's AES-128-CBC (zero IV) `MEGA{...}` attribute payload.
func DecryptMegaAttributes(atB64 string, aesKey []byte) (string, error) {
	ct, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(atB64, "="))
	if err != nil {
		return "", fmt.Errorf("mega attr decode: %w", err)
	}
	if len(ct) == 0 || len(ct)%aes.BlockSize != 0 {
		return "", fmt.Errorf("invalid mega attr length %d", len(ct))
	}
	block, err := aes.NewCipher(aesKey)
	if err != nil {
		return "", err
	}
	plain := make([]byte, len(ct))
	cipher.NewCBCDecrypter(block, make([]byte, aes.BlockSize)).CryptBlocks(plain, ct)
	plain = bytes.TrimRight(plain, "\x00")
	if !bytes.HasPrefix(plain, []byte("MEGA")) {
		return "", fmt.Errorf("mega attribute missing MEGA prefix (wrong key?)")
	}
	var attrs struct {
		Name string `json:"n"`
	}
	if err := json.Unmarshal(plain[4:], &attrs); err != nil {
		return "", fmt.Errorf("mega attr json: %w", err)
	}
	return attrs.Name, nil
}

// DecryptMegaStream wraps an encrypted Mega.nz download stream with a pure-Go AES-128-CTR decrypter.
func DecryptMegaStream(src io.Reader, aesKey, nonce []byte) (io.Reader, error) {
	if len(aesKey) != 16 || len(nonce) != 8 {
		return nil, fmt.Errorf("mega stream requires 16-byte key and 8-byte nonce")
	}
	block, err := aes.NewCipher(aesKey)
	if err != nil {
		return nil, err
	}
	iv := make([]byte, 16)
	copy(iv[:8], nonce)
	return &cipher.StreamReader{
		S: cipher.NewCTR(block, iv),
		R: src,
	}, nil
}

// DecryptMegaFile decrypts a downloaded Mega.nz file in place using AES-128-CTR
// (streaming via a sibling temp file followed by an atomic rename).
func DecryptMegaFile(filePath, keyHex, nonceHex string) error {
	aesKey, err := hex.DecodeString(strings.TrimSpace(keyHex))
	if err != nil {
		return fmt.Errorf("decode mega key hex: %w", err)
	}
	nonce, err := hex.DecodeString(strings.TrimSpace(nonceHex))
	if err != nil {
		return fmt.Errorf("decode mega nonce hex: %w", err)
	}
	src, err := os.Open(filePath)
	if err != nil {
		return fmt.Errorf("open mega file: %w", err)
	}
	dec, err := DecryptMegaStream(src, aesKey, nonce)
	if err != nil {
		_ = src.Close()
		return err
	}
	tmpPath := filePath + ".mega.tmp"
	dst, err := os.OpenFile(tmpPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		_ = src.Close()
		return fmt.Errorf("create mega temp file: %w", err)
	}
	if _, err := io.Copy(dst, dec); err != nil {
		_ = dst.Close()
		_ = src.Close()
		_ = os.Remove(tmpPath)
		return fmt.Errorf("decrypt mega file: %w", err)
	}
	if err := dst.Close(); err != nil {
		_ = src.Close()
		_ = os.Remove(tmpPath)
		return fmt.Errorf("close mega temp file: %w", err)
	}
	_ = src.Close()
	if err := os.Rename(tmpPath, filePath); err != nil {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("replace mega file: %w", err)
	}
	return nil
}

func (r *MegaResolver) Resolve(ctx context.Context, client *http.Client, rawURL string, _ *Account) (*ResolvedResult, error) {
	var fileID, keyB64 string
	if m := megaNewFileRE.FindStringSubmatch(rawURL); len(m) == 3 {
		fileID, keyB64 = m[1], m[2]
	} else if m := megaOldFileRE.FindStringSubmatch(rawURL); len(m) == 3 {
		fileID, keyB64 = m[1], m[2]
	} else {
		return nil, fmt.Errorf("unsupported Mega URL format (expected mega.nz/file/<id>#<key>)")
	}

	aesKey, nonce, err := DecodeMegaKey(keyB64)
	if err != nil {
		return nil, err
	}

	apiBase := r.APIBase
	if apiBase == "" {
		apiBase = "https://g.api.mega.co.nz/cs"
	}
	reqBody, _ := json.Marshal([]map[string]any{
		{"a": "g", "g": 1, "p": fileID},
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, apiBase+"?id=1", bytes.NewReader(reqBody))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("mega api request: %w", err)
	}
	defer resp.Body.Close()

	var apiResp []struct {
		Size int64  `json:"s"`
		At   string `json:"at"`
		G    string `json:"g"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&apiResp); err != nil || len(apiResp) == 0 || apiResp[0].G == "" {
		return nil, fmt.Errorf("mega api returned no download URL")
	}

	filename := fileID + ".bin"
	if apiResp[0].At != "" {
		if name, derr := DecryptMegaAttributes(apiResp[0].At, aesKey); derr == nil && name != "" {
			filename = name
		}
	}

	return &ResolvedResult{
		Provider:    "mega",
		PackageName: filename,
		Files: []ResolvedFile{
			{
				URL:          apiResp[0].G,
				Filename:     filename,
				Size:         apiResp[0].Size,
				MegaKeyHex:   hex.EncodeToString(aesKey),
				MegaNonceHex: hex.EncodeToString(nonce),
			},
		},
	}, nil
}
