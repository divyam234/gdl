package protocol

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net"
	"net/textproto"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/divyam234/gdl/checksum"
	"github.com/divyam234/gdl/ratelimit"
)

// FTPConfig holds FTP download parameters.
type FTPConfig struct {
	URI           string
	OutPath       string
	User          string
	Password      string
	Timeout       time.Duration
	Continue      bool
	Checksum      checksum.Spec
	GlobalLimiter *ratelimit.Limiter
	JobLimiter    *ratelimit.Limiter
}

// DownloadFTP downloads a file via RFC 959 FTP (passive mode) with resume (REST) support.
func DownloadFTP(ctx context.Context, cfg FTPConfig) (int64, error) {
	u, err := url.Parse(cfg.URI)
	if err != nil {
		return 0, err
	}
	host := u.Host
	if !strings.Contains(host, ":") {
		host += ":21"
	}
	timeout := cfg.Timeout
	if timeout <= 0 {
		timeout = 30 * time.Second
	}

	dialer := &net.Dialer{Timeout: timeout}
	ctrlConn, err := dialer.DialContext(ctx, "tcp", host)
	if err != nil {
		return 0, fmt.Errorf("ftp dial %s: %w", host, err)
	}
	defer ctrlConn.Close()

	tp := textproto.NewConn(ctrlConn)
	defer tp.Close()

	if _, _, err := tp.ReadResponse(220); err != nil {
		return 0, fmt.Errorf("ftp banner: %w", err)
	}

	user := cfg.User
	pass := cfg.Password
	if u.User != nil {
		user = u.User.Username()
		if p, ok := u.User.Password(); ok {
			pass = p
		}
	}
	if user == "" {
		user = "anonymous"
		pass = "gdl@localhost"
	}

	code, _, err := ftpCmd(tp, "USER "+user)
	if err != nil {
		return 0, err
	}
	if code == 331 {
		if _, _, err := ftpCmdExpect(tp, "PASS "+pass, 230); err != nil {
			return 0, fmt.Errorf("ftp login failed: %w", err)
		}
	} else if code != 230 {
		return 0, fmt.Errorf("ftp USER rejected with code %d", code)
	}

	// Binary mode.
	if _, _, err := ftpCmdExpect(tp, "TYPE I", 200); err != nil {
		return 0, fmt.Errorf("ftp TYPE I: %w", err)
	}

	// Enter passive mode (EPSV first, fallback to PASV).
	dataAddr, err := enterPassive(tp, u.Hostname())
	if err != nil {
		return 0, err
	}

	dataConn, err := dialer.DialContext(ctx, "tcp", dataAddr)
	if err != nil {
		return 0, fmt.Errorf("ftp data dial %s: %w", dataAddr, err)
	}
	defer dataConn.Close()

	var offset int64
	openFlags := os.O_CREATE | os.O_WRONLY | os.O_TRUNC
	if cfg.Continue {
		if fi, statErr := os.Stat(cfg.OutPath); statErr == nil && fi.Size() > 0 {
			if code, _, rerr := ftpCmd(tp, fmt.Sprintf("REST %d", fi.Size())); rerr == nil && code == 350 {
				offset = fi.Size()
				openFlags = os.O_CREATE | os.O_WRONLY
			}
		}
	}

	remotePath := u.Path
	if remotePath == "" {
		remotePath = "/"
	}
	code, msg, err := ftpCmd(tp, "RETR "+remotePath)
	if err != nil || (code != 150 && code != 125) {
		return 0, fmt.Errorf("ftp RETR %s failed (%d %s): %w", remotePath, code, msg, err)
	}

	if err := os.MkdirAll(filepath.Dir(cfg.OutPath), 0o755); err != nil {
		return 0, err
	}
	f, err := os.OpenFile(cfg.OutPath, openFlags, 0o644)
	if err != nil {
		return 0, err
	}
	defer f.Close()

	buf := make([]byte, 256<<10)
	pos := offset
	var written int64
	reader := bufio.NewReaderSize(dataConn, 256<<10)
	for {
		if ctx.Err() != nil {
			return written, ctx.Err()
		}
		n, rerr := reader.Read(buf)
		if n > 0 {
			if cfg.GlobalLimiter != nil {
				if lerr := cfg.GlobalLimiter.Wait(ctx, n); lerr != nil {
					return written, lerr
				}
			}
			if cfg.JobLimiter != nil {
				if lerr := cfg.JobLimiter.Wait(ctx, n); lerr != nil {
					return written, lerr
				}
			}
			if _, werr := f.WriteAt(buf[:n], pos); werr != nil {
				return written, werr
			}
			pos += int64(n)
			written += int64(n)
		}
		if rerr != nil {
			if rerr == io.EOF {
				break
			}
			return written, rerr
		}
	}

	_ = dataConn.Close()
	_, _, _ = tp.ReadResponse(226)
	_, _, _ = ftpCmd(tp, "QUIT")

	if err := f.Close(); err != nil {
		return written, err
	}
	if cfg.Checksum.Algorithm != "" {
		if err := checksum.VerifyFile(cfg.OutPath, cfg.Checksum); err != nil {
			return written, err
		}
	}
	return pos, nil
}

func ftpCmd(tp *textproto.Conn, cmd string) (int, string, error) {
	if err := tp.PrintfLine("%s", cmd); err != nil {
		return 0, "", err
	}
	return tp.ReadResponse(-1)
}

func ftpCmdExpect(tp *textproto.Conn, cmd string, expect int) (int, string, error) {
	if err := tp.PrintfLine("%s", cmd); err != nil {
		return 0, "", err
	}
	return tp.ReadResponse(expect)
}

func enterPassive(tp *textproto.Conn, host string) (string, error) {
	if code, msg, err := ftpCmd(tp, "EPSV"); err == nil && code == 229 {
		// Format: Entering Extended Passive Mode (|||port|)
		start := strings.Index(msg, "(|||")
		end := strings.Index(msg, "|)")
		if start >= 0 && end > start+4 {
			port := msg[start+4 : end]
			return net.JoinHostPort(host, port), nil
		}
	}
	code, msg, err := ftpCmd(tp, "PASV")
	if err != nil || code != 227 {
		return "", fmt.Errorf("ftp PASV failed (%d %s): %w", code, msg, err)
	}
	start := strings.IndexByte(msg, '(')
	end := strings.IndexByte(msg, ')')
	if start < 0 || end <= start {
		return "", fmt.Errorf("ftp invalid PASV response: %s", msg)
	}
	parts := strings.Split(msg[start+1:end], ",")
	if len(parts) != 6 {
		return "", fmt.Errorf("ftp invalid PASV tuple: %s", msg)
	}
	p1, _ := strconv.Atoi(parts[4])
	p2, _ := strconv.Atoi(parts[5])
	ip := strings.Join(parts[:4], ".")
	return fmt.Sprintf("%s:%d", ip, p1*256+p2), nil
}
