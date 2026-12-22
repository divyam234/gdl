package protocol

import (
	"context"
	"fmt"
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

	sshCfg := &ssh.ClientConfig{
		User:            user,
		Auth:            authMethods,
		HostKeyCallback: ssh.InsecureIgnoreHostKey(),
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
		}
		if rerr != nil {
			if rerr == io.EOF {
				break
			}
			return pos, rerr
		}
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
