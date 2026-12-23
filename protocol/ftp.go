package protocol

import (
	"bufio"
	"context"
	"encoding/base64"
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
	Passive       *bool  // nil or true = passive (EPSV/PASV), false = active (PORT)
	Type          string // "binary" (default) or "ascii"
	ReuseConn     bool
	Proxy         string
	ProxyUser     string
	ProxyPasswd   string
	OnProgress    func(completed, total int64, speed float64)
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
	var ctrlConn net.Conn
	if cfg.Proxy != "" {
		ctrlConn, err = dialViaHTTPProxy(ctx, dialer, cfg.Proxy, cfg.ProxyUser, cfg.ProxyPasswd, host)
	} else {
		ctrlConn, err = dialer.DialContext(ctx, "tcp", host)
	}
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

	// Transfer type: binary (TYPE I) or ascii (TYPE A).
	typeCmd := "TYPE I"
	if strings.EqualFold(strings.TrimSpace(cfg.Type), "ascii") {
		typeCmd = "TYPE A"
	}
	if _, _, err := ftpCmdExpect(tp, typeCmd, 200); err != nil {
		return 0, fmt.Errorf("ftp %s: %w", typeCmd, err)
	}

	passive := cfg.Passive == nil || *cfg.Passive
	var dataConn net.Conn
	var activeLn net.Listener

	if passive {
		// Enter passive mode (EPSV first, fallback to PASV).
		dataAddr, err := enterPassive(tp, u.Hostname())
		if err != nil {
			return 0, err
		}
		if cfg.Proxy != "" {
			dataConn, err = dialViaHTTPProxy(ctx, dialer, cfg.Proxy, cfg.ProxyUser, cfg.ProxyPasswd, dataAddr)
		} else {
			dataConn, err = dialer.DialContext(ctx, "tcp", dataAddr)
		}
		if err != nil {
			return 0, fmt.Errorf("ftp data dial %s: %w", dataAddr, err)
		}
		defer dataConn.Close()
	} else {
		// Active mode: listen locally and announce via PORT.
		localIP := "127.0.0.1"
		if ta, ok := ctrlConn.LocalAddr().(*net.TCPAddr); ok && ta.IP.To4() != nil {
			localIP = ta.IP.To4().String()
		}
		activeLn, err = net.Listen("tcp4", localIP+":0")
		if err != nil {
			return 0, fmt.Errorf("ftp active listen: %w", err)
		}
		defer activeLn.Close()
		la := activeLn.Addr().(*net.TCPAddr)
		ipParts := strings.Split(la.IP.To4().String(), ".")
		portCmd := fmt.Sprintf("PORT %s,%s,%s,%s,%d,%d", ipParts[0], ipParts[1], ipParts[2], ipParts[3], la.Port/256, la.Port%256)
		if _, _, err := ftpCmdExpect(tp, portCmd, 200); err != nil {
			return 0, fmt.Errorf("ftp PORT failed: %w", err)
		}
	}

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
	var totalSize int64
	if code, msg, serr := ftpCmd(tp, "SIZE "+remotePath); serr == nil && code == 213 {
		if n, perr := strconv.ParseInt(strings.TrimSpace(msg), 10, 64); perr == nil && n >= 0 {
			totalSize = n
		}
	}

	code, msg, err := ftpCmd(tp, "RETR "+remotePath)
	if err != nil || (code != 150 && code != 125) {
		return 0, fmt.Errorf("ftp RETR %s failed (%d %s): %w", remotePath, code, msg, err)
	}
	if !passive {
		if tl, ok := activeLn.(*net.TCPListener); ok {
			_ = tl.SetDeadline(time.Now().Add(timeout))
		}
		dataConn, err = activeLn.Accept()
		if err != nil {
			return 0, fmt.Errorf("ftp active accept: %w", err)
		}
		defer dataConn.Close()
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
	startTime := time.Now()
	lastTick := startTime
	var lastBytes int64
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
			return written, rerr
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

func dialViaHTTPProxy(ctx context.Context, dialer *net.Dialer, rawProxy, user, pass, target string) (net.Conn, error) {
	if !strings.Contains(rawProxy, "://") {
		rawProxy = "http://" + rawProxy
	}
	pu, err := url.Parse(rawProxy)
	if err != nil {
		return nil, err
	}
	proxyAddr := pu.Host
	if !strings.Contains(proxyAddr, ":") {
		proxyAddr += ":8080"
	}
	conn, err := dialer.DialContext(ctx, "tcp", proxyAddr)
	if err != nil {
		return nil, err
	}
	if pu.User != nil && user == "" {
		user = pu.User.Username()
		pass, _ = pu.User.Password()
	}
	req := fmt.Sprintf("CONNECT %s HTTP/1.1\r\nHost: %s\r\n", target, target)
	if user != "" {
		auth := base64.StdEncoding.EncodeToString([]byte(user + ":" + pass))
		req += "Proxy-Authorization: Basic " + auth + "\r\n"
	}
	req += "\r\n"
	if _, err := conn.Write([]byte(req)); err != nil {
		_ = conn.Close()
		return nil, err
	}
	br := bufio.NewReader(conn)
	statusLine, err := br.ReadString('\n')
	if err != nil {
		_ = conn.Close()
		return nil, err
	}
	if !strings.Contains(statusLine, " 200") {
		_ = conn.Close()
		return nil, fmt.Errorf("ftp proxy CONNECT rejected: %s", strings.TrimSpace(statusLine))
	}
	for {
		line, err := br.ReadString('\n')
		if err != nil || line == "\r\n" || line == "\n" {
			break
		}
	}
	return conn, nil
}
