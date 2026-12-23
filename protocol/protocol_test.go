package protocol

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/pem"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/divyam234/gdl/checksum"
	"github.com/divyam234/gdl/ratelimit"
	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
)

// --- Metalink tests ---

func TestParseMetalinkV4AndV3(t *testing.T) {
	v4 := `<?xml version="1.0" encoding="UTF-8"?>
<metalink xmlns="urn:ietf:params:xml:ns:metalink">
  <file name="ubuntu.iso">
    <size>4096</size>
    <hash type="md5">d41d8cd98f00b204e9800998ecf8427e</hash>
    <hash type="sha-256">e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855</hash>
    <url priority="20">https://mirror2.example/ubuntu.iso</url>
    <url priority="5">http://mirror1.example/ubuntu.iso</url>
    <url priority="1">magnet:?xt=urn:btih:12345</url>
    <url priority="30">ftp://mirror3.example/ubuntu.iso</url>
    <url priority="40">sftp://mirror4.example/ubuntu.iso</url>
  </file>
  <file name="torrent-only.iso">
    <size>100</size>
    <url priority="1">magnet:?xt=urn:btih:99999</url>
  </file>
</metalink>`

	entries, err := ParseMetalink([]byte(v4))
	if err != nil {
		t.Fatalf("ParseMetalink v4 error: %v", err)
	}
	if len(entries) != 1 {
		t.Fatalf("expected 1 entry (torrent-only skipped), got %d", len(entries))
	}
	e := entries[0]
	if e.Filename != "ubuntu.iso" || e.Size != 4096 {
		t.Fatalf("entry metadata = %+v", e)
	}
	wantURIs := []string{
		"http://mirror1.example/ubuntu.iso",
		"https://mirror2.example/ubuntu.iso",
		"ftp://mirror3.example/ubuntu.iso",
		"sftp://mirror4.example/ubuntu.iso",
	}
	if len(e.URIs) != len(wantURIs) {
		t.Fatalf("URIs = %v, want %v", e.URIs, wantURIs)
	}
	for i := range wantURIs {
		if e.URIs[i] != wantURIs[i] {
			t.Errorf("URIs[%d] = %q, want %q", i, e.URIs[i], wantURIs[i])
		}
	}
	if e.Checksum.Algorithm != "sha-256" {
		t.Fatalf("preferred hash = %+v, want sha-256", e.Checksum)
	}

	v3 := `<?xml version="1.0" encoding="UTF-8"?>
<metalink version="3.0" xmlns="http://www.metalinker.org/">
  <files>
    <file name="archive.tar.gz">
      <size>2048</size>
      <verification>
        <hash type="sha256">not-valid-hex-zzz</hash>
        <hash type="md5">d41d8cd98f00b204e9800998ecf8427e</hash>
      </verification>
      <resources>
        <url type="bittorrent" preference="100">http://tracker.example/archive.torrent</url>
        <url type="http" preference="40">http://low.example/archive.tar.gz</url>
        <url type="https" preference="90">https://high.example/archive.tar.gz</url>
      </resources>
    </file>
    <file name="bt-only.bin">
      <resources>
        <url type="bittorrent" preference="100">http://tracker.example/a.torrent</url>
      </resources>
    </file>
  </files>
</metalink>`

	entries3, err := ParseMetalink([]byte(v3))
	if err != nil {
		t.Fatalf("ParseMetalink v3 error: %v", err)
	}
	if len(entries3) != 1 {
		t.Fatalf("expected 1 v3 entry, got %d", len(entries3))
	}
	if entries3[0].URIs[0] != "https://high.example/archive.tar.gz" || entries3[0].URIs[1] != "http://low.example/archive.tar.gz" {
		t.Fatalf("v3 preference sort failed: %v", entries3[0].URIs)
	}
	if entries3[0].Checksum.Algorithm != "md5" {
		t.Fatalf("expected fallback to valid md5 hash, got %+v", entries3[0].Checksum)
	}

	// File helper + error paths
	dir := t.TempDir()
	path := filepath.Join(dir, "test.meta4")
	if err := os.WriteFile(path, []byte(v4), 0o644); err != nil {
		t.Fatal(err)
	}
	fromFile, err := ParseMetalinkFile(path)
	if err != nil || len(fromFile) != 1 {
		t.Fatalf("ParseMetalinkFile = %v, %v", fromFile, err)
	}
	if _, err := ParseMetalinkFile(filepath.Join(dir, "missing.meta4")); err == nil {
		t.Fatal("expected error for missing metalink file")
	}
	if _, err := ParseMetalink([]byte(`<metalink><broken`)); err == nil {
		t.Fatal("expected error for malformed XML")
	}
}

// --- Mock RFC 959 FTP server ---

type mockFTPServer struct {
	ln          net.Listener
	files       map[string][]byte
	wantUser    string
	wantPass    string
	directLogin bool
	disableEPSV bool
	badPASV     string
	slowDelay   time.Duration
	wg          sync.WaitGroup
}

func startMockFTP(t *testing.T, srv *mockFTPServer) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv.ln = ln
	srv.wg.Add(1)
	go func() {
		defer srv.wg.Done()
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			srv.wg.Add(1)
			go func(c net.Conn) {
				defer srv.wg.Done()
				srv.handleConn(c)
			}(conn)
		}
	}()
	t.Cleanup(func() {
		_ = ln.Close()
		srv.wg.Wait()
	})
	return ln.Addr().String()
}

func (s *mockFTPServer) handleConn(c net.Conn) {
	defer c.Close()
	w := bufio.NewWriter(c)
	r := bufio.NewReader(c)
	writeLine := func(line string) {
		_, _ = fmt.Fprintf(w, "%s\r\n", line)
		_ = w.Flush()
	}

	writeLine("220 mock-ftp ready")

	var dataLn net.Listener
	defer func() {
		if dataLn != nil {
			_ = dataLn.Close()
		}
	}()

	var restOffset int64
	var curUser string
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			return
		}
		line = strings.TrimSpace(line)
		parts := strings.SplitN(line, " ", 2)
		cmd := strings.ToUpper(parts[0])
		arg := ""
		if len(parts) == 2 {
			arg = parts[1]
		}

		switch cmd {
		case "USER":
			curUser = arg
			if s.directLogin {
				writeLine("230 Direct login ok")
			} else if s.wantUser != "" && curUser != s.wantUser {
				writeLine("530 Bad user")
			} else {
				writeLine("331 Password required")
			}
		case "PASS":
			if s.wantPass != "" && arg != s.wantPass {
				writeLine("530 Login incorrect")
			} else {
				writeLine("230 Login ok")
			}
		case "TYPE":
			writeLine("200 Type set to I")
		case "EPSV":
			if s.disableEPSV {
				writeLine("500 EPSV not supported")
				continue
			}
			if dataLn != nil {
				_ = dataLn.Close()
			}
			ln, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				writeLine("425 Can't open data listener")
				continue
			}
			dataLn = ln
			port := ln.Addr().(*net.TCPAddr).Port
			writeLine(fmt.Sprintf("229 Entering Extended Passive Mode (|||%d|)", port))
		case "PASV":
			if s.badPASV != "" {
				writeLine(s.badPASV)
				continue
			}
			if dataLn != nil {
				_ = dataLn.Close()
			}
			ln, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				writeLine("425 Can't open data listener")
				continue
			}
			dataLn = ln
			port := ln.Addr().(*net.TCPAddr).Port
			writeLine(fmt.Sprintf("227 Entering Passive Mode (127,0,0,1,%d,%d)", port/256, port%256))
		case "REST":
			off, _ := strconv.ParseInt(arg, 10, 64)
			restOffset = off
			writeLine("350 Restarting at " + arg)
		case "RETR":
			data, ok := s.files[arg]
			if !ok {
				writeLine("550 File not found")
				continue
			}
			if dataLn == nil {
				writeLine("425 Use PASV first")
				continue
			}
			dc, err := dataLn.Accept()
			if err != nil {
				writeLine("425 Data accept failed")
				continue
			}
			writeLine("150 Opening binary data connection")
			payload := data
			if restOffset > 0 && restOffset <= int64(len(payload)) {
				payload = payload[restOffset:]
			}
			if s.slowDelay > 0 {
				for len(payload) > 0 {
					n := 1024
					if n > len(payload) {
						n = len(payload)
					}
					if _, err := dc.Write(payload[:n]); err != nil {
						break
					}
					payload = payload[n:]
					time.Sleep(s.slowDelay)
				}
			} else {
				_, _ = dc.Write(payload)
			}
			_ = dc.Close()
			_ = dataLn.Close()
			dataLn = nil
			writeLine("226 Transfer complete")
		case "QUIT":
			writeLine("221 Goodbye")
			return
		default:
			writeLine("502 Command not implemented")
		}
	}
}

func TestDownloadFTPScenarios(t *testing.T) {
	payload := bytes.Repeat([]byte("FTP-DATA-BLOCK-0123456789abcdef\n"), 2048) // 64 KiB
	sum := sha256.Sum256(payload)
	wantSpec := checksum.Spec{Algorithm: "sha-256", Digest: hex.EncodeToString(sum[:])}

	t.Run("EPSV download with checksum and rate limit", func(t *testing.T) {
		addr := startMockFTP(t, &mockFTPServer{
			files:    map[string][]byte{"/pub/file.bin": payload},
			wantUser: "alice",
			wantPass: "secret",
		})
		out := filepath.Join(t.TempDir(), "sub", "file.bin")
		n, err := DownloadFTP(context.Background(), FTPConfig{
			URI:           fmt.Sprintf("ftp://alice:secret@%s/pub/file.bin", addr),
			OutPath:       out,
			Checksum:      wantSpec,
			GlobalLimiter: ratelimit.New(10 << 20),
			JobLimiter:    ratelimit.New(10 << 20),
		})
		if err != nil {
			t.Fatalf("DownloadFTP error: %v", err)
		}
		if n != int64(len(payload)) {
			t.Fatalf("downloaded %d, want %d", n, len(payload))
		}
		got, err := os.ReadFile(out)
		if err != nil || !bytes.Equal(got, payload) {
			t.Fatalf("downloaded content mismatch")
		}
	})

	t.Run("PASV fallback and REST resume", func(t *testing.T) {
		addr := startMockFTP(t, &mockFTPServer{
			files:       map[string][]byte{"/resume.bin": payload},
			directLogin: true,
			disableEPSV: true,
		})
		out := filepath.Join(t.TempDir(), "resume.bin")
		// Pre-write first 16 KiB
		if err := os.WriteFile(out, payload[:16384], 0o644); err != nil {
			t.Fatal(err)
		}
		n, err := DownloadFTP(context.Background(), FTPConfig{
			URI:      fmt.Sprintf("ftp://%s/resume.bin", addr),
			OutPath:  out,
			Continue: true,
			Checksum: wantSpec,
		})
		if err != nil {
			t.Fatalf("DownloadFTP resume error: %v", err)
		}
		if n != int64(len(payload)) {
			t.Fatalf("resumed total %d, want %d", n, len(payload))
		}
		got, _ := os.ReadFile(out)
		if !bytes.Equal(got, payload) {
			t.Fatal("resumed file content mismatch")
		}
	})

	t.Run("checksum mismatch", func(t *testing.T) {
		addr := startMockFTP(t, &mockFTPServer{files: map[string][]byte{"/f": payload}})
		out := filepath.Join(t.TempDir(), "f")
		_, err := DownloadFTP(context.Background(), FTPConfig{
			URI:      fmt.Sprintf("ftp://%s/f", addr),
			OutPath:  out,
			Checksum: checksum.Spec{Algorithm: "sha-256", Digest: strings.Repeat("0", 64)},
		})
		if err == nil || !strings.Contains(err.Error(), "checksum mismatch") {
			t.Fatalf("expected checksum mismatch, got %v", err)
		}
	})

	t.Run("login failure and missing file and bad PASV", func(t *testing.T) {
		addrAuth := startMockFTP(t, &mockFTPServer{wantUser: "u", wantPass: "good"})
		if _, err := DownloadFTP(context.Background(), FTPConfig{
			URI:      fmt.Sprintf("ftp://%s/f", addrAuth),
			User:     "u",
			Password: "wrong",
			OutPath:  filepath.Join(t.TempDir(), "x"),
		}); err == nil {
			t.Fatal("expected login error")
		}

		addr404 := startMockFTP(t, &mockFTPServer{files: map[string][]byte{}})
		if _, err := DownloadFTP(context.Background(), FTPConfig{
			URI:     fmt.Sprintf("ftp://%s/missing", addr404),
			OutPath: filepath.Join(t.TempDir(), "x"),
		}); err == nil {
			t.Fatal("expected RETR 550 error")
		}

		addrBadPasv := startMockFTP(t, &mockFTPServer{disableEPSV: true, badPASV: "227 no parens here"})
		if _, err := DownloadFTP(context.Background(), FTPConfig{
			URI:     fmt.Sprintf("ftp://%s/f", addrBadPasv),
			OutPath: filepath.Join(t.TempDir(), "x"),
		}); err == nil {
			t.Fatal("expected bad PASV error")
		}

		addrBadTuple := startMockFTP(t, &mockFTPServer{disableEPSV: true, badPASV: "227 (127,0,0,1)"})
		if _, err := DownloadFTP(context.Background(), FTPConfig{
			URI:     fmt.Sprintf("ftp://%s/f", addrBadTuple),
			OutPath: filepath.Join(t.TempDir(), "x"),
		}); err == nil {
			t.Fatal("expected bad PASV tuple error")
		}
	})

	t.Run("context cancel mid-transfer", func(t *testing.T) {
		addr := startMockFTP(t, &mockFTPServer{
			files:     map[string][]byte{"/slow": payload},
			slowDelay: 15 * time.Millisecond,
		})
		ctx, cancel := context.WithTimeout(context.Background(), 40*time.Millisecond)
		defer cancel()
		_, err := DownloadFTP(ctx, FTPConfig{
			URI:     fmt.Sprintf("ftp://%s/slow", addr),
			OutPath: filepath.Join(t.TempDir(), "slow"),
		})
		if err == nil {
			t.Fatal("expected context error")
		}
	})
}

// --- In-process real SSH/SFTP server ---

func startMockSFTP(t *testing.T, rootDir string, wantUser, wantPass string, allowPubKey ssh.PublicKey) string {
	t.Helper()
	_, hostPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	hostSigner, err := ssh.NewSignerFromKey(hostPriv)
	if err != nil {
		t.Fatal(err)
	}

	sshCfg := &ssh.ServerConfig{
		PasswordCallback: func(c ssh.ConnMetadata, pass []byte) (*ssh.Permissions, error) {
			if c.User() == wantUser && string(pass) == wantPass {
				return nil, nil
			}
			return nil, fmt.Errorf("password rejected")
		},
		PublicKeyCallback: func(c ssh.ConnMetadata, key ssh.PublicKey) (*ssh.Permissions, error) {
			if allowPubKey != nil && bytes.Equal(key.Marshal(), allowPubKey.Marshal()) {
				return nil, nil
			}
			return nil, fmt.Errorf("key rejected")
		},
	}
	sshCfg.AddHostKey(hostSigner)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			wg.Add(1)
			go func(c net.Conn) {
				defer wg.Done()
				defer c.Close()
				sc, chans, reqs, err := ssh.NewServerConn(c, sshCfg)
				if err != nil {
					return
				}
				defer sc.Close()
				go ssh.DiscardRequests(reqs)
				for newChan := range chans {
					if newChan.ChannelType() != "session" {
						_ = newChan.Reject(ssh.UnknownChannelType, "unknown")
						continue
					}
					ch, chReqs, err := newChan.Accept()
					if err != nil {
						return
					}
					go func(in <-chan *ssh.Request) {
						for req := range in {
							ok := req.Type == "subsystem" && len(req.Payload) >= 4 && string(req.Payload[4:]) == "sftp"
							_ = req.Reply(ok, nil)
						}
					}(chReqs)
					srv, err := sftp.NewServer(ch, sftp.WithServerWorkingDirectory(rootDir))
					if err != nil {
						_ = ch.Close()
						return
					}
					if err := srv.Serve(); err != nil && err != io.EOF {
						_ = srv.Close()
					}
					_ = ch.Close()
				}
			}(conn)
		}
	}()
	t.Cleanup(func() {
		_ = ln.Close()
		wg.Wait()
	})
	return ln.Addr().String()
}

func TestDownloadSFTPScenarios(t *testing.T) {
	remoteDir := t.TempDir()
	payload := bytes.Repeat([]byte("SFTP-BINARY-STREAM-9876543210\n"), 2000)
	remoteFile := filepath.Join(remoteDir, "payload.bin")
	if err := os.WriteFile(remoteFile, payload, 0o644); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(payload)
	wantSpec := checksum.Spec{Algorithm: "sha-256", Digest: hex.EncodeToString(sum[:])}

	// Generate client ed25519 key pair for private-key auth test
	clientPub, clientPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	sshClientPub, err := ssh.NewPublicKey(clientPub)
	if err != nil {
		t.Fatal(err)
	}
	pemBlock, err := ssh.MarshalPrivateKey(clientPriv, "")
	if err != nil {
		t.Fatal(err)
	}
	keyPath := filepath.Join(t.TempDir(), "id_ed25519")
	if err := os.WriteFile(keyPath, pem.EncodeToMemory(pemBlock), 0o600); err != nil {
		t.Fatal(err)
	}

	addr := startMockSFTP(t, remoteDir, "sftpuser", "sftppass", sshClientPub)

	t.Run("password auth full download with checksum and limiters", func(t *testing.T) {
		out := filepath.Join(t.TempDir(), "out.bin")
		n, err := DownloadSFTP(context.Background(), SFTPConfig{
			URI:           fmt.Sprintf("sftp://sftpuser:sftppass@%s%s", addr, remoteFile),
			OutPath:       out,
			Checksum:      wantSpec,
			GlobalLimiter: ratelimit.New(10 << 20),
			JobLimiter:    ratelimit.New(10 << 20),
		})
		if err != nil {
			t.Fatalf("DownloadSFTP error: %v", err)
		}
		if n != int64(len(payload)) {
			t.Fatalf("downloaded %d, want %d", n, len(payload))
		}
		got, _ := os.ReadFile(out)
		if !bytes.Equal(got, payload) {
			t.Fatal("SFTP payload mismatch")
		}
	})

	t.Run("private key auth and resume", func(t *testing.T) {
		out := filepath.Join(t.TempDir(), "resumed.bin")
		if err := os.WriteFile(out, payload[:10000], 0o644); err != nil {
			t.Fatal(err)
		}
		n, err := DownloadSFTP(context.Background(), SFTPConfig{
			URI:        fmt.Sprintf("sftp://%s%s", addr, remoteFile),
			User:       "sftpuser",
			PrivateKey: keyPath,
			OutPath:    out,
			Continue:   true,
			Checksum:   wantSpec,
		})
		if err != nil {
			t.Fatalf("DownloadSFTP key+resume error: %v", err)
		}
		if n != int64(len(payload)) {
			t.Fatalf("resumed total %d, want %d", n, len(payload))
		}
		got, _ := os.ReadFile(out)
		if !bytes.Equal(got, payload) {
			t.Fatal("SFTP resumed payload mismatch")
		}
	})

	t.Run("auth failure missing remote file and checksum mismatch", func(t *testing.T) {
		if _, err := DownloadSFTP(context.Background(), SFTPConfig{
			URI:      fmt.Sprintf("sftp://%s%s", addr, remoteFile),
			User:     "sftpuser",
			Password: "wrong",
			OutPath:  filepath.Join(t.TempDir(), "x"),
		}); err == nil {
			t.Fatal("expected auth error")
		}

		if _, err := DownloadSFTP(context.Background(), SFTPConfig{
			URI:      fmt.Sprintf("sftp://sftpuser:sftppass@%s/nonexistent-file-xyz", addr),
			OutPath:  filepath.Join(t.TempDir(), "x"),
		}); err == nil {
			t.Fatal("expected open error for missing remote file")
		}

		if _, err := DownloadSFTP(context.Background(), SFTPConfig{
			URI:      fmt.Sprintf("sftp://sftpuser:sftppass@%s%s", addr, remoteFile),
			OutPath:  filepath.Join(t.TempDir(), "badsum"),
			Checksum: checksum.Spec{Algorithm: "sha-256", Digest: strings.Repeat("f", 64)},
		}); err == nil || !strings.Contains(err.Error(), "checksum mismatch") {
			t.Fatalf("expected checksum mismatch, got %v", err)
		}
	})

	t.Run("SFTP OnProgress reports total and completed bytes", func(t *testing.T) {
		out := filepath.Join(t.TempDir(), "prog.bin")
		var lastComp, lastTotal int64
		var calls int
		n, err := DownloadSFTP(context.Background(), SFTPConfig{
			URI:     fmt.Sprintf("sftp://sftpuser:sftppass@%s%s", addr, remoteFile),
			OutPath: out,
			OnProgress: func(completed, total int64, speed float64) {
				calls++
				lastComp = completed
				lastTotal = total
			},
		})
		if err != nil {
			t.Fatalf("DownloadSFTP progress error: %v", err)
		}
		if calls == 0 || lastComp != n || lastTotal != int64(len(payload)) {
			t.Fatalf("unexpected SFTP progress: calls=%d comp=%d total=%d want=%d", calls, lastComp, lastTotal, len(payload))
		}
	})
}

func TestMetalinkFilenameTraversalSanitization(t *testing.T) {
	v4 := `<?xml version="1.0" encoding="UTF-8"?>
<metalink xmlns="urn:ietf:params:xml:ns:metalink">
  <file name="../../evil.txt"><url priority="1">http://m.example/a</url></file>
  <file name="/etc/passwd"><url priority="1">http://m.example/b</url></file>
  <file name="sub\..\ok.bin"><url priority="1">http://m.example/c</url></file>
  <file name="C:\evil.bin"><url priority="1">http://m.example/d</url></file>
  <file name="dir/nested/file.iso"><url priority="1">http://m.example/e</url></file>
</metalink>`
	entries, err := ParseMetalink([]byte(v4))
	if err != nil {
		t.Fatalf("ParseMetalink v4: %v", err)
	}
	want := []string{
		"evil.txt",
		filepath.Join("etc", "passwd"),
		filepath.Join("sub", "ok.bin"),
		"evil.bin",
		filepath.Join("dir", "nested", "file.iso"),
	}
	if len(entries) != len(want) {
		t.Fatalf("got %d entries, want %d", len(entries), len(want))
	}
	for i, w := range want {
		if entries[i].Filename != w {
			t.Errorf("v4 entry %d filename = %q, want %q", i, entries[i].Filename, w)
		}
	}

	v3 := `<?xml version="1.0" encoding="UTF-8"?>
<metalink version="3.0" xmlns="http://www.metalinker.org/">
  <files>
    <file name="..\..\win.exe"><resources><url type="http" preference="100">http://m.example/win</url></resources></file>
  </files>
</metalink>`
	entries3, err := ParseMetalink([]byte(v3))
	if err != nil || len(entries3) != 1 || entries3[0].Filename != "win.exe" {
		t.Fatalf("v3 sanitization failed: %+v err=%v", entries3, err)
	}
}

func TestFTPOnProgressCallback(t *testing.T) {
	payload := bytes.Repeat([]byte("P"), 32*1024)
	addr := startMockFTP(t, &mockFTPServer{
		files:       map[string][]byte{"/p.bin": payload},
		directLogin: true,
	})
	var calls int
	var lastComp, lastTotal int64
	out := filepath.Join(t.TempDir(), "p.bin")
	n, err := DownloadFTP(context.Background(), FTPConfig{
		URI:     fmt.Sprintf("ftp://%s/p.bin", addr),
		OutPath: out,
		OnProgress: func(completed, total int64, speed float64) {
			calls++
			lastComp = completed
			lastTotal = total
		},
	})
	if err != nil {
		t.Fatalf("DownloadFTP progress error: %v", err)
	}
	if calls == 0 || lastComp != n || lastTotal != int64(len(payload)) {
		t.Fatalf("unexpected FTP progress: calls=%d comp=%d total=%d want=%d", calls, lastComp, lastTotal, len(payload))
	}
}
