package gdl_test

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/divyam234/gdl"
)

func startSimpleFTP(t *testing.T, files map[string][]byte) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func(conn net.Conn) {
				defer conn.Close()
				r := bufio.NewReader(conn)
				w := bufio.NewWriter(conn)
				say := func(s string) {
					_, _ = fmt.Fprintf(w, "%s\r\n", s)
					_ = w.Flush()
				}
				say("220 ready")
				var dataLn net.Listener
				defer func() {
					if dataLn != nil {
						_ = dataLn.Close()
					}
				}()
				for {
					line, err := r.ReadString('\n')
					if err != nil {
						return
					}
					parts := strings.SplitN(strings.TrimSpace(line), " ", 2)
					cmd := strings.ToUpper(parts[0])
					arg := ""
					if len(parts) == 2 {
						arg = parts[1]
					}
					switch cmd {
					case "USER":
						say("230 ok")
					case "TYPE":
						say("200 ok")
					case "SIZE":
						if data, ok := files[arg]; ok {
							say(fmt.Sprintf("213 %d", len(data)))
						} else {
							say("550 not found")
						}
					case "EPSV":
						if dataLn != nil {
							_ = dataLn.Close()
						}
						dl, err := net.Listen("tcp", "127.0.0.1:0")
						if err != nil {
							say("425 fail")
							continue
						}
						dataLn = dl
						port := dl.Addr().(*net.TCPAddr).Port
						say(fmt.Sprintf("229 Entering Extended Passive Mode (|||%d|)", port))
					case "RETR":
						data, ok := files[arg]
						if !ok || dataLn == nil {
							say("550 not found")
							continue
						}
						dc, err := dataLn.Accept()
						if err != nil {
							say("425 accept fail")
							continue
						}
						say("150 opening")
						_, _ = dc.Write(data)
						_ = dc.Close()
						_ = dataLn.Close()
						dataLn = nil
						say("226 done")
					case "QUIT":
						say("221 bye")
						return
					default:
						say("502 unsupported")
					}
				}
			}(c)
		}
	}()
	return ln.Addr().String()
}

func TestFTPURLDerivationCollisionsAndProgress(t *testing.T) {
	payload := bytes.Repeat([]byte("F"), 16*1024)
	addr := startSimpleFTP(t, map[string][]byte{
		"/pub/my report.bin": payload,
	})
	dir := t.TempDir()
	cfg := gdl.DefaultConfig()
	cfg.Dir = dir
	client, err := gdl.NewClient(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()

	// 1. %20 decoding and query-string stripping + OnProgress wiring
	var progCalls int
	var lastComp, lastTotal int64
	urlWithQuery := fmt.Sprintf("ftp://%s/pub/my%%20report.bin?token=abc", addr)
	res, err := client.Do(context.Background(), gdl.Request{
		URIs: []string{urlWithQuery},
		OnProgress: func(p gdl.Progress) {
			progCalls++
			lastComp = p.CompletedBytes
			lastTotal = p.TotalBytes
		},
	})
	if err != nil {
		t.Fatalf("client.Do FTP: %v", err)
	}
	wantPath := filepath.Join(dir, "my report.bin")
	if res.OutPath != wantPath {
		t.Fatalf("OutPath = %q, want %q", res.OutPath, wantPath)
	}
	if progCalls == 0 || lastComp != int64(len(payload)) || lastTotal != int64(len(payload)) {
		t.Fatalf("unexpected progress: calls=%d comp=%d total=%d", progCalls, lastComp, lastTotal)
	}

	// 2. Continue=false, AllowOverwrite=false, AutoFileRename=true creates "my report.1.bin"
	f := false
	tr := true
	res2, err := client.Do(context.Background(), gdl.Request{
		URIs:           []string{urlWithQuery},
		Continue:       &f,
		AllowOverwrite: &f,
		AutoFileRename: &tr,
	})
	if err != nil {
		t.Fatalf("FTP auto-rename failed: %v", err)
	}
	wantRenamed := filepath.Join(dir, "my report.1.bin")
	if res2.OutPath != wantRenamed {
		t.Fatalf("renamed OutPath = %q, want %q", res2.OutPath, wantRenamed)
	}

	// 3. Continue=false, AllowOverwrite=false, AutoFileRename=false returns os.ErrExist
	_, err = client.Do(context.Background(), gdl.Request{
		URIs:           []string{urlWithQuery},
		Continue:       &f,
		AllowOverwrite: &f,
		AutoFileRename: &f,
	})
	if !errors.Is(err, os.ErrExist) {
		t.Fatalf("expected os.ErrExist for existing FTP target, got %v", err)
	}
	if _, err := os.Stat(wantPath); err != nil {
		t.Fatal(err)
	}
}
