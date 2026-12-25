package main

import (
	"context"
	"fmt"
	"io"
	"net/http"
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
	"github.com/divyam234/gdl/bt"
	"github.com/divyam234/gdl/clipboard"
	"github.com/divyam234/gdl/linkgrabber"
	"github.com/divyam234/gdl/compat"
	"github.com/divyam234/gdl/protocol"
	"github.com/divyam234/gdl/rpc"
	"github.com/divyam234/gdl/store"
	"github.com/divyam234/gdl/ui"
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
  --watch-clipboard[=true|false]     Poll OS clipboard and feed URLs to LinkGrabber (RPC mode)
  --cnl-listen=ADDR                  Start Click'n'Load v2 listener (e.g. 127.0.0.1:9666)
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
	if parsed.RLimitNoFile > 0 {
		_ = setRLimitNoFile(int(parsed.RLimitNoFile))
	}
	if parsed.ShowFiles {
		return showFiles(parsed)
	}
	if len(parsed.Requests) == 0 && !parsed.RPC.Enabled {
		fmt.Fprintln(os.Stderr, "gdl: specify at least one URL or --enable-rpc")
		return compat.ExitOptionError
	}
	// BitTorrent & RPC workloads run parallel SHA-1 verification and up to 80 peer loops;
	// give them up to 4 Ps and a 32 MiB soft GC limit to avoid GC thrashing while keeping RSS tight.
	needsBTBudget := parsed.RPC.Enabled
	if !needsBTBudget {
		for _, r := range parsed.Requests {
			if len(r.TorrentData) > 0 || (len(r.URIs) > 0 && bt.IsTorrentSource(r.URIs[0])) {
				needsBTBudget = true
				break
			}
		}
	}
	if needsBTBudget {
		if os.Getenv("GOMAXPROCS") == "" && runtime.NumCPU() > 2 {
			runtime.GOMAXPROCS(min(4, runtime.NumCPU()))
		}
		debug.SetMemoryLimit(32 << 20)
	}
	if parsed.Daemon && os.Getenv("GDL_DAEMONIZED") != "1" {
		return daemonizeSelf()
	}

	var logWriter io.WriteCloser
	if parsed.LogFile != "" && parsed.LogFile != "-" {
		if f, lerr := os.OpenFile(parsed.LogFile, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644); lerr == nil {
			logWriter = f
			defer logWriter.Close()
		}
	}
	logLine := func(level, msg string) {
		if logWriter == nil {
			return
		}
		fmt.Fprintf(logWriter, "%s [%s] %s\n", time.Now().Format(time.RFC3339), level, msg)
	}

	ctx, stopSignals := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stopSignals()

	if parsed.StopAfter > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, parsed.StopAfter)
		defer cancel()
	}
	if parsed.StopWithPID > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithCancel(ctx)
		defer cancel()
		go func(pid int) {
			t := time.NewTicker(time.Second)
			defer t.Stop()
			for {
				select {
				case <-ctx.Done():
					return
				case <-t.C:
					if !processAlive(pid) {
						logLine("NOTICE", fmt.Sprintf("parent PID %d exited; stopping", pid))
						cancel()
						return
					}
				}
			}
		}(parsed.StopWithPID)
	}

	// Wire lifecycle shell hooks (--on-download-* and --on-bt-download-complete).
	// Read commands dynamically from client.ConfigSnapshot() so Web UI Settings updates apply live.
	parsed.Config.HookOnStart = parsed.Hooks.OnStart
	parsed.Config.HookOnPause = parsed.Hooks.OnPause
	parsed.Config.HookOnStop = parsed.Hooks.OnStop
	parsed.Config.HookOnComplete = parsed.Hooks.OnComplete
	parsed.Config.HookOnBTComplete = parsed.Hooks.OnBTComplete
	parsed.Config.HookOnError = parsed.Hooks.OnError

	var client *gdl.Client
	hookCmd := func(fallback string, pick func(gdl.Config) string) string {
		if client != nil {
			if cmd := pick(client.ConfigSnapshot()); cmd != "" {
				return cmd
			}
			return ""
		}
		return fallback
	}

	parsed.Config.Hooks = gdl.Hooks{
		OnStart: func(gid string, req *gdl.Request) {
			logLine("INFO", fmt.Sprintf("download started gid=%s out=%s", gid, req.Out))
			runHook(hookCmd(parsed.Hooks.OnStart, func(c gdl.Config) string { return c.HookOnStart }), gid, req.Out)
		},
		OnPause: func(gid string) {
			logLine("INFO", fmt.Sprintf("download paused gid=%s", gid))
			runHook(hookCmd(parsed.Hooks.OnPause, func(c gdl.Config) string { return c.HookOnPause }), gid, "")
		},
		OnStop: func(gid string) {
			logLine("INFO", fmt.Sprintf("download stopped gid=%s", gid))
			runHook(hookCmd(parsed.Hooks.OnStop, func(c gdl.Config) string { return c.HookOnStop }), gid, "")
		},
		OnComplete: func(gid string, res *gdl.Result) {
			logLine("NOTICE", fmt.Sprintf("download complete gid=%s path=%s", gid, res.OutPath))
			runHook(hookCmd(parsed.Hooks.OnComplete, func(c gdl.Config) string { return c.HookOnComplete }), gid, res.OutPath)
		},
		OnBTComplete: func(gid string, res *gdl.Result) {
			path := ""
			if res != nil {
				path = res.OutPath
			}
			logLine("NOTICE", fmt.Sprintf("bt download complete gid=%s path=%s", gid, path))
			runHook(hookCmd(parsed.Hooks.OnBTComplete, func(c gdl.Config) string { return c.HookOnBTComplete }), gid, path)
		},
		OnError: func(gid string, err error) {
			logLine("ERROR", fmt.Sprintf("download error gid=%s err=%v", gid, err))
			runHook(hookCmd(parsed.Hooks.OnError, func(c gdl.Config) string { return c.HookOnError }), gid, "")
		},
	}

	client, err = gdl.NewClient(parsed.Config)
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
				printProgressLine(consoleOut, p, parsed.HumanReadable, parsed.EnableColor, parsed.TruncateConsoleReadout)
			}
		}
		if parsed.Hooks.OnBTComplete != "" {
			req.OnBTComplete = func(res *gdl.Result) {
				path := ""
				if res != nil {
					path = res.OutPath
				}
				runHook(parsed.Hooks.OnBTComplete, req.GID, path)
			}
		}
		res, dlErr := client.Do(ctx, req)
		if showUI {
			fmt.Fprintln(consoleOut)
		}
		if dlErr != nil {
			logLine("ERROR", fmt.Sprintf("download error: %v", dlErr))
			if parsed.Hooks.OnError != "" {
				runHook(parsed.Hooks.OnError, req.GID, "")
			}
			if parsed.SaveSession != "" {
				_ = writeSingleSession(parsed.SaveSession, req)
			}
			fmt.Fprintf(os.Stderr, "gdl: %v\n", dlErr)
			return compat.ExitCode(dlErr)
		}
		logLine("NOTICE", fmt.Sprintf("download complete: %s", res.OutPath))
		if parsed.Hooks.OnComplete != "" {
			runHook(parsed.Hooks.OnComplete, req.GID, res.OutPath)
		}
		if !parsed.Quiet && parsed.ConsoleLogLevel != "error" && parsed.DownloadResult != "hide" {
			fmt.Fprintf(consoleOut, "Download complete: %s (%s in %s, %s/s)\n",
				res.OutPath,
				formatSize(res.TotalBytes, parsed.HumanReadable),
				res.Duration.Round(time.Millisecond),
				formatSize(int64(res.AverageSpeed), parsed.HumanReadable),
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
			UIHandler:       ui.Handler(),
			Version:         Version,
		})
		for _, req := range parsed.Requests {
			_, _ = mgr.Add(req)
		}
		if parsed.WatchClipboard {
			w := clipboard.NewWatcher(time.Second, nil, func(urls []string) {
				grabCtx, cancel := context.WithTimeout(rpcCtx, 15*time.Second)
				defer cancel()
				_, _ = srv.Grabber().Grab(grabCtx, urls, linkgrabber.GrabOptions{SourceURL: "clipboard"})
			})
			go w.Run(rpcCtx)
			if !parsed.Quiet {
				fmt.Println("gdl clipboard watcher active -> LinkGrabber")
			}
		}
		if parsed.CNLListen != "" {
			cnlSrv := &http.Server{Addr: parsed.CNLListen, Handler: srv.ClickNLoadHandler()}
			go func() {
				<-rpcCtx.Done()
				shutCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
				defer cancel()
				_ = cnlSrv.Shutdown(shutCtx)
			}()
			go func() {
				if err := cnlSrv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
					fmt.Fprintf(os.Stderr, "gdl click'n'load (%s): %v\n", parsed.CNLListen, err)
				}
			}()
			if !parsed.Quiet {
				fmt.Printf("gdl Click'n'Load v2 listener active on http://%s\n", parsed.CNLListen)
			}
		}
		certFile, keyFile := "", ""
		if parsed.RPC.Secure || (parsed.RPC.Certificate != "" && parsed.RPC.PrivateKey != "") {
			certFile = parsed.RPC.Certificate
			keyFile = parsed.RPC.PrivateKey
		}
		if !parsed.Quiet {
			mode := "in-memory"
			if st != nil {
				mode = "sqlite"
			}
			scheme := "http"
			if certFile != "" && keyFile != "" {
				scheme = "https"
			}
			fmt.Printf("gdl Web UI + JSON-RPC server listening on %s://%s (%s)\n", scheme, addr, mode)
		}
		if err := srv.ListenAndServe(rpcCtx, addr, certFile, keyFile); err != nil {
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
						gs.NumActive, gs.NumWaiting, gs.NumStopped, formatSize(int64(gs.DownloadSpeed), parsed.HumanReadable))
				}
			}
		}()
	} else if !parsed.Quiet && parsed.SummaryInterval > 0 {
		uiDone = make(chan struct{})
		uiWG.Add(1)
		go func() {
			defer uiWG.Done()
			t := time.NewTicker(parsed.SummaryInterval)
			defer t.Stop()
			for {
				select {
				case <-uiDone:
					return
				case <-ctx.Done():
					return
				case <-t.C:
					gs := mgr.GlobalStat()
					line := fmt.Sprintf("[gdl] active:%d waiting:%d done:%d speed:%s/s",
						gs.NumActive, gs.NumWaiting, gs.NumStopped, formatSize(int64(gs.DownloadSpeed), parsed.HumanReadable))
					logLine("NOTICE", line)
					if parsed.ConsoleLogLevel != "error" {
						fmt.Println(line)
					}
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
	if !parsed.Quiet && parsed.ConsoleLogLevel != "error" && parsed.DownloadResult != "hide" {
		if parsed.DownloadResult == "full" {
			fmt.Println("Download Results:")
			fmt.Println("gid   |stat|avg speed  |path/URI")
			fmt.Println("======+====+===========+=======================================================")
			for _, t := range tasks {
				snap := t.Snapshot()
				stat := "OK"
				if snap.Status == gdl.StatusError {
					stat = "ERR"
				} else if snap.Status == gdl.StatusRemoved {
					stat = "RM"
				}
				path := snap.Out
				if snap.Result != nil && snap.Result.OutPath != "" {
					path = snap.Result.OutPath
				} else if path == "" && len(snap.URIs) > 0 {
					path = snap.URIs[0]
				}
				avg := int64(0)
				if snap.Result != nil {
					avg = int64(snap.Result.AverageSpeed)
				}
				fmt.Printf("%6s|%4s|%9s/s|%s\n", snap.GID[:min(6, len(snap.GID))], stat, formatSize(avg, parsed.HumanReadable), path)
			}
		} else {
			fmt.Printf("Download complete: %d files\n", len(tasks))
		}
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

func printProgressLine(w *os.File, p gdl.Progress, human, color, truncate bool) {
	pct := 0.0
	if p.TotalBytes > 0 {
		pct = float64(p.CompletedBytes) * 100.0 / float64(p.TotalBytes)
	}
	name := filepath.Base(p.Filename)
	if truncate && len(name) > 32 {
		name = name[:29] + "..."
	}
	prefix, reset := "", ""
	if color {
		prefix, reset = "\x1b[36m", "\x1b[0m"
	}
	fmt.Fprintf(w, "\r%s[%s]%s %s/%s (%.1f%%) CN:%d DL:%s/s ETA:%s   ",
		prefix, name, reset,
		formatSize(p.CompletedBytes, human),
		formatSize(p.TotalBytes, human),
		pct,
		p.ActiveConns,
		formatSize(int64(p.Speed), human),
		p.ETA.Round(time.Second),
	)
}

func formatSize(b int64, human bool) string {
	if !human {
		return fmt.Sprintf("%dB", b)
	}
	return formatBytes(b)
}

func daemonizeSelf() int {
	exe, err := os.Executable()
	if err != nil {
		fmt.Fprintf(os.Stderr, "gdl: daemonize: %v\n", err)
		return compat.ExitUnknown
	}
	devNull, err := os.OpenFile(os.DevNull, os.O_RDWR, 0)
	if err != nil {
		fmt.Fprintf(os.Stderr, "gdl: daemonize: %v\n", err)
		return compat.ExitUnknown
	}
	defer devNull.Close()
	attr := &os.ProcAttr{
		Env:   append(os.Environ(), "GDL_DAEMONIZED=1"),
		Files: []*os.File{devNull, devNull, devNull},
	}
	proc, err := os.StartProcess(exe, os.Args, attr)
	if err != nil {
		fmt.Fprintf(os.Stderr, "gdl: daemonize: %v\n", err)
		return compat.ExitUnknown
	}
	_ = proc.Release()
	return compat.ExitOK
}

func showFiles(parsed *compat.ParsedCLI) int {
	var sources []string
	if parsed.TorrentFile != "" {
		sources = append(sources, parsed.TorrentFile)
	}
	if parsed.MetalinkFile != "" {
		sources = append(sources, parsed.MetalinkFile)
	}
	for _, req := range parsed.Requests {
		if len(req.TorrentData) > 0 {
			meta, err := bt.ParseMetainfo(req.TorrentData)
			if err != nil {
				fmt.Fprintf(os.Stderr, "gdl: %v\n", err)
				return compat.ExitUnknown
			}
			printTorrentFiles(meta, parsed.HumanReadable)
			continue
		}
		for _, u := range req.URIs {
			sources = append(sources, u)
		}
	}
	for _, src := range sources {
		lower := strings.ToLower(src)
		if strings.HasSuffix(lower, ".metalink") || strings.HasSuffix(lower, ".meta4") {
			entries, err := protocol.ParseMetalinkFile(src)
			if err != nil {
				fmt.Fprintf(os.Stderr, "gdl: %v\n", err)
				return compat.ExitUnknown
			}
			fmt.Printf("idx|path/length\n===+===========================================================================\n")
			for i, e := range entries {
				fmt.Printf("%3d|%s\n   |%s\n", i+1, e.Filename, formatSize(e.Size, parsed.HumanReadable))
			}
			continue
		}
		data, err := os.ReadFile(src)
		if err != nil {
			fmt.Fprintf(os.Stderr, "gdl: %v\n", err)
			return compat.ExitCode(err)
		}
		meta, err := bt.ParseMetainfo(data)
		if err != nil {
			fmt.Fprintf(os.Stderr, "gdl: %v\n", err)
			return compat.ExitUnknown
		}
		printTorrentFiles(meta, parsed.HumanReadable)
	}
	return compat.ExitOK
}

func printTorrentFiles(meta *bt.Metainfo, human bool) {
	fmt.Printf("Name: %s\nTotal Length: %s\n", meta.Name, formatSize(meta.TotalLength, human))
	fmt.Printf("idx|path/length\n===+===========================================================================\n")
	for i, f := range meta.Files {
		fmt.Printf("%3d|%s\n   |%s\n", i+1, filepath.Join(f.Path...), formatSize(f.Length, human))
	}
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
