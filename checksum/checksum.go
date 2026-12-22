package checksum

import (
	"crypto/md5"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/hex"
	"fmt"
	"hash"
	"hash/adler32"
	"io"
	"os"
	"strings"
	"sync"
)

// Spec represents a parsed aria2c-style checksum specification (e.g. "sha-256=abcdef...").
type Spec struct {
	Algorithm string
	Digest    string
}

var bufPool = sync.Pool{
	New: func() any {
		b := make([]byte, 1<<20) // 1 MiB buffer for high-speed sequential hashing
		return &b
	},
}

// Parse parses an aria2c checksum string like "sha-256=<hex>" or "md5=<hex>".
func Parse(s string) (Spec, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return Spec{}, nil
	}
	idx := strings.IndexByte(s, '=')
	if idx <= 0 || idx == len(s)-1 {
		return Spec{}, fmt.Errorf("invalid checksum format %q (expected TYPE=DIGEST)", s)
	}
	alg := normalizeAlg(s[:idx])
	if _, err := NewHash(alg); err != nil {
		return Spec{}, err
	}
	digest := strings.ToLower(strings.TrimSpace(s[idx+1:]))
	if _, err := hex.DecodeString(digest); err != nil {
		return Spec{}, fmt.Errorf("invalid hex digest in checksum %q: %w", s, err)
	}
	return Spec{Algorithm: alg, Digest: digest}, nil
}

func normalizeAlg(alg string) string {
	alg = strings.ToLower(strings.TrimSpace(alg))
	switch alg {
	case "sha1", "sha-1":
		return "sha-1"
	case "sha224", "sha-224":
		return "sha-224"
	case "sha256", "sha-256":
		return "sha-256"
	case "sha384", "sha-384":
		return "sha-384"
	case "sha512", "sha-512":
		return "sha-512"
	case "md5":
		return "md5"
	case "adler32", "adler-32":
		return "adler32"
	default:
		return alg
	}
}

// NewHash returns a hash.Hash for the normalized algorithm name.
func NewHash(alg string) (hash.Hash, error) {
	switch normalizeAlg(alg) {
	case "md5":
		return md5.New(), nil
	case "sha-1":
		return sha1.New(), nil
	case "sha-224":
		return sha256.New224(), nil
	case "sha-256":
		return sha256.New(), nil
	case "sha-384":
		return sha512.New384(), nil
	case "sha-512":
		return sha512.New(), nil
	case "adler32":
		return adler32.New(), nil
	default:
		return nil, fmt.Errorf("unsupported checksum algorithm: %q", alg)
	}
}

// ComputeFile computes the lowercase hex digest of the file at path.
func ComputeFile(path, alg string) (string, error) {
	h, err := NewHash(alg)
	if err != nil {
		return "", err
	}
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()

	bp := bufPool.Get().(*[]byte)
	defer bufPool.Put(bp)

	if _, err := io.CopyBuffer(h, f, *bp); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// VerifyFile verifies the file at path against spec.
func VerifyFile(path string, spec Spec) error {
	if spec.Algorithm == "" || spec.Digest == "" {
		return nil
	}
	got, err := ComputeFile(path, spec.Algorithm)
	if err != nil {
		return err
	}
	if got != spec.Digest {
		return fmt.Errorf("checksum mismatch (%s): expected %s, got %s", spec.Algorithm, spec.Digest, got)
	}
	return nil
}
