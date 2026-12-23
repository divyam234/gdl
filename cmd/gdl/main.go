package main

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/divyam234/gdl"
	"github.com/divyam234/gdl/compat"
	"github.com/divyam234/gdl/rpc"
	"github.com/divyam234/gdl/store"
	"github.com/divyam234/gdl/webui"
)

var Version = "dev"

func versionText() string {
	return fmt.Sprintf(`gdl %s (aria2c-compatible high-performance HTTP/FTP/SFTP/BitTorrent downloader)
Enabled Features: Work-Stealing Segmented HTTP/1.1, HTTP/2 Batching, BitTorrent (BEP 3/5/6/9/10/11/14/15/19/23), Async DNS, GZip, HTTPS, Message Digest, Metalink, FTP, SFTP, JSON-RPC 2.0 (HTTP+WebSocket)
Hash Algorithms: md5, sha-1, sha-224, sha-256, sha-384, sha-512, adler32`, Version)
}

const helpText = `Usage: gdl [OPTIONS] [URI | MAGNET | TORRENT | METALINK]...

High-performance CLI downloader & Go library with full aria2c & BitTorrent compatibility.

Common Options:
  -d, --dir=DIR                      Output directory
  -o, --out=FILE                     Output filename
  -i, --input-file=FILE              Download URIs from file (or - for stdin)
  -j, --max-concurrent-downloads=N   Max parallel downloads (default: 5)
  -x, --max-connection-per-server=N  Max connections per server (default: 8)
  -s, --split=N                      Number of segments per file (default: 8)
  -k, --min-split-size=SIZE          Minimum segment size (default: 1M)
  -c, --continue[=true|false]        Resume partial downloads
  --file-allocation=MODE             none, trunc, falloc, prealloc (default: falloc)
  --checksum=TYPE=DIGEST             Verify digest (md5, sha-1, sha-256, sha-512, adler32)
  --max-overall-download-limit=SPEED Global speed limit (e.g. 10M)
  --max-download-limit=SPEED         Per-download speed limit
  -T, --torrent-file=FILE            Download from local .torrent file
  --select-file=INDEXES              Select files in multi-file torrent (e.g. 1,3-5)
  --seed-ratio=RATIO                 Share ratio before stopping seed (default: 0.0)
  --seed-time=MINUTES                Minimum seeding time in minutes (default: 0)
  --bt-max-peers=N                   Max peers per torrent (default: 80)
  --listen-port=PORT                 BitTorrent incoming TCP port (default: 6881)
  --bt-sequential[=true|false]       Download torrent pieces sequentially
  --max-overall-upload-limit=SPEED   Global upload speed limit (e.g. 2M)
  --uri-selector=MODE                inorder, feedback, adaptive (default: adaptive)
  --enable-rpc[=true|false]          Start aria2c-compatible JSON-RPC 2.0 server
  --rpc-listen-port=PORT             RPC port (default: 6800)
  --rpc-secret=TOKEN                 RPC bearer token
  --db-path=FILE                     SQLite database path for server persistence
  --no-persist, --in-memory          Bypass SQLite persistence and keep state in memory only
  -q, --quiet                        Suppress console output
  -v, --version                      Print version and exit
  -h, --help                         Print this help and exit`

func main() {
	// I/O-bound downloads don't benefit from >2 scheduler Ps; capping Ps cuts futex/sys CPU and RSS significantly.
	if os.Getenv("GOMAXPROCS") == "" && runtime.NumCPU() > 2 {
		runtime.GOMAXPROCS(2)
	}
	debug.SetGCPercent(40)
	debug.SetMemoryLimit(16 << 20)
	os.Exit(run(os.Args[1:]))
}

func run(args []string) int {
	parsed, err := compat.ParseArgs(args)
	if err != nil {
		fmt.Fprintf(os.Stderr, "gdl: %v\n", err)
		return compat.ExitCode(err)
	}
	if parsed.ShowVersion {
		fmt.Println(versionText())
		return compat.ExitOK
	}
	if parsed.ShowHelp {
		fmt.Println(helpText)
		return compat.ExitOK
	}
	if len(parsed.Requests) == 0 && !parsed.RPC.Enabled {
		fmt.Fprintln(os.Stderr, "gdl: specify at least one URL or --enable-rpc")
		return compat.ExitOptionError
	}

	ctx, stopSignals := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stopSignals()

	if parsed.StopAfter > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, parsed.StopAfter)
		defer cancel()
	}

	// Wire lifecycle shell hooks (--on-download-*).
	parsed.Config.Hooks = gdl.Hooks{
		OnStart: func(gid string, req *gdl.Request) {
			runHook(parsed.Hooks.OnStart, gid, req.Out)
		},
		OnPause: func(gid string) {
			runHook(parsed.Hooks.OnPause, gid, "")
		},
		OnStop: func(gid string) {
			runHook(parsed.Hooks.OnStop, gid, "")
		},
		OnComplete: func(gid string, res *gdl.Result) {
			runHook(parsed.Hooks.OnComplete, gid, res.OutPath)
		},
		OnError: func(gid string, err error) {
			runHook(parsed.Hooks.OnError, gid, "")
		},
	}

	client, err := gdl.NewClient(parsed.Config)
	if err != nil {
		fmt.Fprintf(os.Stderr, "gdl: %v\n", err)
		return compat.ExitCode(err)
	}
	defer client.Close()

	// Fast-path for single direct CLI download without RPC: avoid manager overhead for minimal cold-start latency!
	if !parsed.RPC.Enabled && len(parsed.Requests) == 1 {
		req := parsed.Requests[0]
		consoleOut := os.Stdout
		if parsed.Stderr {
			consoleOut = os.Stderr
		}
		showUI := !parsed.Quiet && parsed.ShowConsoleReadout && isTerminal(consoleOut)
		if showUI {
			req.OnProgress = func(p gdl.Progress) {
				printProgressLine(consoleOut, p)
			}
		}
		res, dlErr := client.Do(ctx, req)
		if showUI {
			fmt.Fprintln(consoleOut)
		}
		if dlErr != nil {
			if parsed.Hooks.OnError != "" {
				runHook(parsed.Hooks.OnError, req.GID, "")
			}
			if parsed.SaveSession != "" {
				_ = writeSingleSession(parsed.SaveSession, req)
			}
			fmt.Fprintf(os.Stderr, "gdl: %v\n", dlErr)
			return compat.ExitCode(dlErr)
		}
		if parsed.Hooks.OnComplete != "" {
			runHook(parsed.Hooks.OnComplete, req.GID, res.OutPath)
		}
		if !parsed.Quiet && parsed.ConsoleLogLevel != "error" {
			fmt.Fprintf(consoleOut, "Download complete: %s (%s in %s, %s/s)\n",
				res.OutPath,
				formatBytes(res.TotalBytes),
				res.Duration.Round(time.Millisecond),
				formatBytes(int64(res.AverageSpeed)),
			)
		}
		return compat.ExitOK
	}

	// Multi-file queue or RPC daemon mode.
	var st gdl.Store
	if parsed.RPC.Enabled && !parsed.NoPersist {
		var err error
		st, err = store.Open(parsed.DBPath)
		if err != nil {
			fmt.Fprintf(os.Stderr, "gdl: open sqlite store: %v\n", err)
			return compat.ExitUnknown
		}
		if st != nil {
			defer st.Close()
		}
	}

	mgr := gdl.NewManager(client)
	// Registered AFTER defer st.Close() so LIFO order guarantees mgr.Shutdown()
	// flushes and persists all active tasks before SQLite is closed.
	defer mgr.Shutdown()

	if parsed.SaveSession != "" && parsed.SaveSessionInterval > 0 && (!parsed.RPC.Enabled || st == nil) {
		go func() {
			t := time.NewTicker(parsed.SaveSessionInterval)
			defer t.Stop()
			for {
				select {
				case <-ctx.Done():
					return
				case <-t.C:
					_ = mgr.SaveSession(parsed.SaveSession)
				}
			}
		}()
	}

	if parsed.RPC.Enabled {
		if st != nil {
			if persistedOpts, err := st.GetOptions(); err == nil && len(persistedOpts) > 0 {
				cliDir := parsed.Config.Dir
				client.UpdateConfig(func(cfg *gdl.Config) {
					rpc.ApplyGlobalOptions(cfg, persistedOpts)
					if parsed.DirExplicit {
						cfg.Dir = cliDir
					}
				})
			}
			mgr.SetStore(st)
			if err := mgr.RestoreFromStore(); err != nil {
				fmt.Fprintf(os.Stderr, "gdl: restore persisted tasks: %v\n", err)
			}
		}

		rpcCtx, rpcCancel := context.WithCancel(ctx)
		defer rpcCancel()
		host := "127.0.0.1"
		if parsed.RPC.ListenAll {
			host = "0.0.0.0"
		}
		addr := fmt.Sprintf("%s:%d", host, parsed.RPC.ListenPort)
		saveSessionPath := parsed.SaveSession
		if st != nil {
			saveSessionPath = ""
		}
		srv := rpc.NewServer(mgr, rpc.Options{
			Secret:          parsed.RPC.Secret,
			User:            parsed.RPC.User,
			Password:        parsed.RPC.Password,
			AllowOriginAll:  parsed.RPC.AllowOriginAll,
			MaxRequestSize:  parsed.RPC.MaxRequestSize,
			SaveSessionPath: saveSessionPath,
			OnShutdown:      rpcCancel,
			UIHandler:       webui.Handler(),
			Version:         Version,
		})
		for _, req := range parsed.Requests {
			_, _ = mgr.Add(req)
		}
		if !parsed.Quiet {
			mode := "in-memory"
			if st != nil {
				mode = "sqlite"
			}
			fmt.Printf("gdl Web UI + JSON-RPC server listening on http://%s (%s)\n", addr, mode)
		}
		if err := srv.ListenAndServe(rpcCtx, addr, parsed.RPC.Certificate, parsed.RPC.PrivateKey); err != nil {
			fmt.Fprintf(os.Stderr, "gdl rpc: %v\n", err)
			return compat.ExitUnknown
		}
		// Restore default OS signal handling so a second Ctrl+C force-exits during teardown.
		stopSignals()
		// Drain and checkpoint active downloads before saving session or closing SQLite.
		mgr.Shutdown()
		if st == nil && parsed.SaveSession != "" {
			_ = mgr.SaveSession(parsed.SaveSession)
		}
		return compat.ExitOK
	}

	// Batch multi-file mode (-i or -Z).
	var tasks []*gdl.Task
	for _, req := range parsed.Requests {
		t, err := mgr.Add(req)
		if err != nil {
			fmt.Fprintf(os.Stderr, "gdl: %v\n", err)
			return compat.ExitCode(err)
		}
		tasks = append(tasks, t)
	}

	var uiDone chan struct{}
	var uiWG sync.WaitGroup
	if !parsed.Quiet && parsed.ShowConsoleReadout && isTerminal(os.Stdout) {
		uiDone = make(chan struct{})
		uiWG.Add(1)
		go func() {
			defer uiWG.Done()
			t := time.NewTicker(300 * time.Millisecond)
			defer t.Stop()
			for {
				select {
				case <-uiDone:
					return
				case <-ctx.Done():
					return
				case <-t.C:
					gs := mgr.GlobalStat()
					fmt.Printf("\r[gdl] active:%d waiting:%d done:%d speed:%s/s   ",
						gs.NumActive, gs.NumWaiting, gs.NumStopped, formatBytes(int64(gs.DownloadSpeed)))
				}
			}
		}()
	}

	var firstErr error
	for _, t := range tasks {
		if _, err := t.Wait(ctx); err != nil && firstErr == nil {
			firstErr = err
		}
	}

	if uiDone != nil {
		close(uiDone)
		uiWG.Wait()
		fmt.Println()
	}

	if parsed.SaveSession != "" {
		_ = mgr.SaveSession(parsed.SaveSession)
	}

	if firstErr != nil {
		fmt.Fprintf(os.Stderr, "gdl: %v\n", firstErr)
		return compat.ExitCode(firstErr)
	}
	if !parsed.Quiet && parsed.ConsoleLogLevel != "error" {
		fmt.Printf("Download complete: %d files\n", len(tasks))
	}
	return compat.ExitOK
}

func runHook(cmdPath, gid, filePath string) {
	if cmdPath == "" {
		return
	}
	numFiles := "0"
	if filePath != "" {
		numFiles = "1"
	}
	cmd := exec.Command(cmdPath, gid, numFiles, filePath)
	_ = cmd.Run()
}

func writeSingleSession(path string, req gdl.Request) error {
	var sb strings.Builder
	sb.WriteString(strings.Join(req.URIs, "\t") + "\n")
	if req.Dir != "" {
		fmt.Fprintf(&sb, "  dir=%s\n", req.Dir)
	}
	if req.Out != "" {
		fmt.Fprintf(&sb, "  out=%s\n", req.Out)
	}
	return os.WriteFile(path, []byte(sb.String()), 0o644)
}

func isTerminal(f *os.File) bool {
	fi, err := f.Stat()
	if err != nil {
		return false
	}
	return (fi.Mode() & os.ModeCharDevice) != 0
}

func printProgressLine(w *os.File, p gdl.Progress) {
	pct := 0.0
	if p.TotalBytes > 0 {
		pct = float64(p.CompletedBytes) * 100.0 / float64(p.TotalBytes)
	}
	fmt.Fprintf(w, "\r[%s] %s/%s (%.1f%%) CN:%d DL:%s/s ETA:%s   ",
		filepath.Base(p.Filename),
		formatBytes(p.CompletedBytes),
		formatBytes(p.TotalBytes),
		pct,
		p.ActiveConns,
		formatBytes(int64(p.Speed)),
		p.ETA.Round(time.Second),
	)
}

func formatBytes(b int64) string {
	const (
		KiB = 1 << 10
		MiB = 1 << 20
		GiB = 1 << 30
	)
	switch {
	case b >= GiB:
		return fmt.Sprintf("%.2fGiB", float64(b)/GiB)
	case b >= MiB:
		return fmt.Sprintf("%.2fMiB", float64(b)/MiB)
	case b >= KiB:
		return fmt.Sprintf("%.1fKiB", float64(b)/KiB)
	default:
		return fmt.Sprintf("%dB", b)
	}
}
