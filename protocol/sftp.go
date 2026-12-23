package protocol

import (
	"context"
	"crypto/md5"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/divyam234/gdl/checksum"
	"github.com/divyam234/gdl/ratelimit"
	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
)

// SFTPConfig holds SFTP download parameters.
type SFTPConfig struct {
	URI           string
	OutPath       string
	User          string
	Password      string
	PrivateKey    string
	Timeout       time.Duration
	Continue      bool
	Checksum      checksum.Spec
	GlobalLimiter *ratelimit.Limiter
	JobLimiter    *ratelimit.Limiter
	HostKeyMD     string // aria2c --ssh-host-key-md format: "sha-256=<hex>", "sha-1=<hex>", or "md5=<hex>"
	OnProgress    func(completed, total int64, speed float64)
}

// DownloadSFTP downloads a file via SFTP with resume support.
func DownloadSFTP(ctx context.Context, cfg SFTPConfig) (int64, error) {
	u, err := url.Parse(cfg.URI)
	if err != nil {
		return 0, err
	}
	host := u.Host
	if !strings.Contains(host, ":") {
		host += ":22"
	}
	user := cfg.User
	pass := cfg.Password
	if u.User != nil {
		if u.User.Username() != "" {
			user = u.User.Username()
		}
		if p, ok := u.User.Password(); ok {
			pass = p
		}
	}

	var authMethods []ssh.AuthMethod
	if pass != "" {
		authMethods = append(authMethods, ssh.Password(pass))
	}
	if cfg.PrivateKey != "" {
		keyBytes, kerr := os.ReadFile(cfg.PrivateKey)
		if kerr == nil {
			if signer, serr := ssh.ParsePrivateKey(keyBytes); serr == nil {
				authMethods = append(authMethods, ssh.PublicKeys(signer))
			}
		}
	}

	timeout := cfg.Timeout
	if timeout <= 0 {
		timeout = 30 * time.Second
	}

	hostKeyCB := ssh.InsecureIgnoreHostKey()
	if strings.TrimSpace(cfg.HostKeyMD) != "" {
		hostKeyCB = verifyHostKeyMD(cfg.HostKeyMD)
	}

	sshCfg := &ssh.ClientConfig{
		User:            user,
		Auth:            authMethods,
		HostKeyCallback: hostKeyCB,
		Timeout:         timeout,
	}

	sshConn, err := ssh.Dial("tcp", host, sshCfg)
	if err != nil {
		return 0, fmt.Errorf("sftp dial %s: %w", host, err)
	}
	defer sshConn.Close()

	sc, err := sftp.NewClient(sshConn)
	if err != nil {
		return 0, fmt.Errorf("sftp client: %w", err)
	}
	defer sc.Close()

	rf, err := sc.Open(u.Path)
	if err != nil {
		return 0, fmt.Errorf("sftp open %s: %w", u.Path, err)
	}
	defer rf.Close()

	var totalSize int64
	if st, serr := rf.Stat(); serr == nil && st.Size() >= 0 {
		totalSize = st.Size()
	}

	var offset int64
	openFlags := os.O_CREATE | os.O_WRONLY | os.O_TRUNC
	if cfg.Continue {
		if fi, statErr := os.Stat(cfg.OutPath); statErr == nil && fi.Size() > 0 {
			if _, serr := rf.Seek(fi.Size(), io.SeekStart); serr == nil {
				offset = fi.Size()
				openFlags = os.O_CREATE | os.O_WRONLY
			}
		}
	}

	if err := os.MkdirAll(filepath.Dir(cfg.OutPath), 0o755); err != nil {
		return 0, err
	}
	lf, err := os.OpenFile(cfg.OutPath, openFlags, 0o644)
	if err != nil {
		return 0, err
	}
	defer lf.Close()

	buf := make([]byte, 256<<10)
	pos := offset
	var written int64
	startTime := time.Now()
	lastTick := startTime
	var lastBytes int64
	for {
		if ctx.Err() != nil {
			return pos, ctx.Err()
		}
		n, rerr := rf.Read(buf)
		if n > 0 {
			if cfg.GlobalLimiter != nil {
				if lerr := cfg.GlobalLimiter.Wait(ctx, n); lerr != nil {
					return pos, lerr
				}
			}
			if cfg.JobLimiter != nil {
				if lerr := cfg.JobLimiter.Wait(ctx, n); lerr != nil {
					return pos, lerr
				}
			}
			if _, werr := lf.WriteAt(buf[:n], pos); werr != nil {
				return pos, werr
			}
			pos += int64(n)
			written += int64(n)
			if cfg.OnProgress != nil {
				if now := time.Now(); now.Sub(lastTick) >= 250*time.Millisecond {
					dt := now.Sub(lastTick).Seconds()
					speed := float64(written-lastBytes) / max(dt, 1e-6)
					cfg.OnProgress(pos, totalSize, speed)
					lastTick = now
					lastBytes = written
				}
			}
		}
		if rerr != nil {
			if rerr == io.EOF {
				break
			}
			return pos, rerr
		}
	}
	if cfg.OnProgress != nil {
		dur := time.Since(startTime).Seconds()
		speed := float64(written) / max(dur, 1e-6)
		finalTotal := totalSize
		if finalTotal <= 0 {
			finalTotal = pos
		}
		cfg.OnProgress(pos, finalTotal, speed)
	}
	if err := lf.Close(); err != nil {
		return pos, err
	}
	if cfg.Checksum.Algorithm != "" {
		if err := checksum.VerifyFile(cfg.OutPath, cfg.Checksum); err != nil {
			return pos, err
		}
	}
	return pos, nil
}

func verifyHostKeyMD(spec string) ssh.HostKeyCallback {
	eq := strings.IndexByte(spec, '=')
	if eq <= 0 {
		return func(hostname string, remote net.Addr, key ssh.PublicKey) error {
			return fmt.Errorf("invalid ssh-host-key-md %q: expected algo=hex", spec)
		}
	}
	algo := strings.ToLower(strings.TrimSpace(spec[:eq]))
	want := strings.ToLower(strings.TrimSpace(spec[eq+1:]))
	return func(hostname string, remote net.Addr, key ssh.PublicKey) error {
		raw := key.Marshal()
		var got string
		switch algo {
		case "sha-256", "sha256":
			sum := sha256.Sum256(raw)
			got = hex.EncodeToString(sum[:])
		case "sha-1", "sha1":
			sum := sha1.Sum(raw)
			got = hex.EncodeToString(sum[:])
		case "md5":
			sum := md5.Sum(raw)
			got = hex.EncodeToString(sum[:])
		default:
			return fmt.Errorf("unsupported ssh-host-key-md algorithm %q", algo)
		}
		if got != want {
			return fmt.Errorf("ssh host key %s mismatch for %s: got %s, want %s", algo, hostname, got, want)
		}
		return nil
	}
}
