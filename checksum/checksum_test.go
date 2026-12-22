package checksum

import (
	"bytes"
	"crypto/md5"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/hex"
	"hash/adler32"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestParse(t *testing.T) {
	t.Run("empty and whitespace", func(t *testing.T) {
		for _, in := range []string{"", "   ", "\t\n"} {
			spec, err := Parse(in)
			if err != nil {
				t.Fatalf("Parse(%q) unexpected error: %v", in, err)
			}
			if spec.Algorithm != "" || spec.Digest != "" {
				t.Fatalf("Parse(%q) = %+v, want zero Spec", in, spec)
			}
		}
	})

	t.Run("valid algorithms and aliases", func(t *testing.T) {
		cases := []struct {
			in      string
			wantAlg string
			wantDig string
		}{
			{"md5=0123456789ABCDEF", "md5", "0123456789abcdef"},
			{"MD5 = deadbeef ", "md5", "deadbeef"},
			{"sha1=aabbccdd", "sha-1", "aabbccdd"},
			{"sha-1=AABBCCDD", "sha-1", "aabbccdd"},
			{"sha224=00ff", "sha-224", "00ff"},
			{"sha-224=00FF", "sha-224", "00ff"},
			{"sha256=cafe", "sha-256", "cafe"},
			{"SHA-256=CAFE", "sha-256", "cafe"},
			{"sha384=beef", "sha-384", "beef"},
			{"sha-384=BEEF", "sha-384", "beef"},
			{"sha512=1234", "sha-512", "1234"},
			{"sha-512=1234", "sha-512", "1234"},
			{"adler32=00000001", "adler32", "00000001"},
			{"adler-32=00000001", "adler32", "00000001"},
		}
		for _, tc := range cases {
			spec, err := Parse(tc.in)
			if err != nil {
				t.Errorf("Parse(%q) error = %v", tc.in, err)
				continue
			}
			if spec.Algorithm != tc.wantAlg || spec.Digest != tc.wantDig {
				t.Errorf("Parse(%q) = {%q, %q}, want {%q, %q}", tc.in, spec.Algorithm, spec.Digest, tc.wantAlg, tc.wantDig)
			}
		}
	})

	t.Run("invalid specs", func(t *testing.T) {
		invalid := []string{
			"sha-256",
			"=deadbeef",
			"sha-256=",
			"crc32=deadbeef",
			"blake2b=deadbeef",
			"sha-256=not-hex-zzz",
			"md5=abc", // odd length hex
		}
		for _, in := range invalid {
			if _, err := Parse(in); err == nil {
				t.Errorf("Parse(%q) expected error, got nil", in)
			}
		}
	})
}

func TestNewHash(t *testing.T) {
	algs := []string{"md5", "sha1", "sha-1", "sha224", "sha-224", "sha256", "sha-256", "sha384", "sha-384", "sha512", "sha-512", "adler32", "adler-32"}
	for _, alg := range algs {
		h, err := NewHash(alg)
		if err != nil {
			t.Errorf("NewHash(%q) error: %v", alg, err)
			continue
		}
		if h == nil {
			t.Errorf("NewHash(%q) returned nil hash", alg)
		}
	}
	if _, err := NewHash("whirlpool"); err == nil {
		t.Fatal("NewHash(whirlpool) expected error")
	}
}

func TestComputeAndVerifyFile(t *testing.T) {
	dir := t.TempDir()

	// Empty file
	emptyPath := filepath.Join(dir, "empty.bin")
	if err := os.WriteFile(emptyPath, nil, 0o644); err != nil {
		t.Fatal(err)
	}

	// Small payload
	smallData := []byte("gdl production checksum test payload 0123456789")
	smallPath := filepath.Join(dir, "small.bin")
	if err := os.WriteFile(smallPath, smallData, 0o644); err != nil {
		t.Fatal(err)
	}

	// Multi-MiB payload (> 1 MiB pool buffer)
	largeData := bytes.Repeat([]byte("ABCDEF0123456789"), (2<<20)/16+7)
	largePath := filepath.Join(dir, "large.bin")
	if err := os.WriteFile(largePath, largeData, 0o644); err != nil {
		t.Fatal(err)
	}

	expectedDigests := func(data []byte) map[string]string {
		m := md5.Sum(data)
		s1 := sha1.Sum(data)
		s224 := sha256.Sum224(data)
		s256 := sha256.Sum256(data)
		s384 := sha512.Sum384(data)
		s512 := sha512.Sum512(data)
		a32 := adler32.New()
		_, _ = a32.Write(data)
		return map[string]string{
			"md5":     hex.EncodeToString(m[:]),
			"sha-1":   hex.EncodeToString(s1[:]),
			"sha-224": hex.EncodeToString(s224[:]),
			"sha-256": hex.EncodeToString(s256[:]),
			"sha-384": hex.EncodeToString(s384[:]),
			"sha-512": hex.EncodeToString(s512[:]),
			"adler32": hex.EncodeToString(a32.Sum(nil)),
		}
	}

	for name, tc := range map[string]struct {
		path string
		data []byte
	}{
		"empty": {emptyPath, nil},
		"small": {smallPath, smallData},
		"large": {largePath, largeData},
	} {
		t.Run(name, func(t *testing.T) {
			for alg, want := range expectedDigests(tc.data) {
				got, err := ComputeFile(tc.path, alg)
				if err != nil {
					t.Fatalf("ComputeFile(%s, %s) error: %v", name, alg, err)
				}
				if got != want {
					t.Fatalf("ComputeFile(%s, %s) = %s, want %s", name, alg, got, want)
				}
				spec, err := Parse(alg + "=" + strings.ToUpper(want))
				if err != nil {
					t.Fatalf("Parse(%s): %v", alg, err)
				}
				if err := VerifyFile(tc.path, spec); err != nil {
					t.Fatalf("VerifyFile(%s, %s) failed: %v", name, alg, err)
				}
			}
		})
	}

	t.Run("verify empty spec is no-op", func(t *testing.T) {
		if err := VerifyFile(filepath.Join(dir, "does-not-exist"), Spec{}); err != nil {
			t.Fatalf("VerifyFile with empty spec should return nil, got: %v", err)
		}
	})

	t.Run("verify mismatch", func(t *testing.T) {
		err := VerifyFile(smallPath, Spec{Algorithm: "sha-256", Digest: strings.Repeat("0", 64)})
		if err == nil || !strings.Contains(err.Error(), "checksum mismatch") {
			t.Fatalf("expected checksum mismatch error, got: %v", err)
		}
	})

	t.Run("missing file and unsupported alg", func(t *testing.T) {
		if _, err := ComputeFile(filepath.Join(dir, "missing.bin"), "sha-256"); err == nil {
			t.Fatal("expected error for missing file")
		}
		if _, err := ComputeFile(smallPath, "unknown-alg"); err == nil {
			t.Fatal("expected error for unsupported alg")
		}
		if err := VerifyFile(filepath.Join(dir, "missing.bin"), Spec{Algorithm: "md5", Digest: "deadbeef"}); err == nil {
			t.Fatal("expected error for missing file in VerifyFile")
		}
	})
}
