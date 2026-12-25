package compat

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/divyam234/gdl"
	"github.com/divyam234/gdl/checksum"
	"github.com/divyam234/gdl/engine"
	"github.com/divyam234/gdl/protocol"
)

// RPCConfig holds aria2c-compatible JSON-RPC daemon settings.
type RPCConfig struct {
	Enabled         bool
	ListenPort      int
	ListenAll       bool
	Secret          string
	AllowOriginAll  bool
	MaxRequestSize  int64
	Secure          bool
	Certificate     string
	PrivateKey      string
	User            string
	Password        string
}

// HookCommands holds shell commands for aria2c --on-download-* lifecycle hooks.
type HookCommands struct {
	OnStart      string
	OnPause      string
	OnStop       string
	OnComplete   string
	OnBTComplete string
	OnError      string
}

// ParsedCLI is the complete result of parsing aria2c-compatible CLI args, config file, and input files.
type ParsedCLI struct {
	Config              gdl.Config
	Requests            []gdl.Request
	RPC                 RPCConfig
	Hooks               HookCommands
	InputFile           string
	MetalinkFile        string
	TorrentFile         string
	ConfPath            string
	NoConf              bool
	Quiet               bool
	ShowConsoleReadout  bool
	HumanReadable       bool
	SummaryInterval     time.Duration
	ConsoleLogLevel     string
	LogFile             string
	LogLevel            string
	SaveSession         string
	SaveSessionInterval time.Duration
	ForceSequential     bool
	ParameterizedURI    bool
	IgnoreTorrentOpts   bool
	ShowHelp               bool
	ShowVersion            bool
	ShowFiles              bool
	Daemon                 bool
	EnableColor            bool
	TruncateConsoleReadout bool
	DownloadResult         string
	DeferredInput          bool
	RLimitNoFile           uint64
	StopAfter              time.Duration
	StopWithPID            int
	Stderr                 bool
	DBPath                 string
	NoPersist              bool
	DirExplicit            bool
	WatchClipboard         bool
	CNLListen              string
}

// ParseArgs parses aria2c-compatible CLI flags, optional config file, -i input file, and metalink files.
func ParseArgs(args []string) (*ParsedCLI, error) {
	p := &ParsedCLI{
		Config:                 gdl.DefaultConfig(),
		ShowConsoleReadout:     true,
		HumanReadable:          true,
		EnableColor:            true,
		TruncateConsoleReadout: true,
		DownloadResult:         "default",
		SummaryInterval:        60 * time.Second,
		ConsoleLogLevel:        "notice",
		LogLevel:               "debug",
		RPC: RPCConfig{
			ListenPort:     6800,
			MaxRequestSize: 2 << 20,
		},
	}

	// Pre-scan for --no-conf / --conf-path / --ignore-torrent-options / --enable-rpc / -d.
	rpcMode := false
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--no-conf" || a == "--no-conf=true" {
			p.NoConf = true
		} else if a == "--no-conf=false" {
			p.NoConf = false
		} else if strings.HasPrefix(a, "--conf-path=") {
			p.ConfPath = strings.TrimPrefix(a, "--conf-path=")
		} else if a == "--conf-path" && i+1 < len(args) {
			i++
			p.ConfPath = args[i]
		} else if a == "--ignore-torrent-options" || a == "--ignore-torrent-options=true" {
			p.IgnoreTorrentOpts = true
		} else if a == "--enable-rpc" || a == "--enable-rpc=true" {
			rpcMode = true
		} else if a == "-d" || a == "--dir" || strings.HasPrefix(a, "--dir=") {
			p.DirExplicit = true
		}
	}

	// Load config file first so CLI args override it.
	// In RPC server mode, skip auto-loading aria2.conf (persistence is handled by SQLite);
	// explicit --conf-path still works if provided.
	if !p.NoConf && (!rpcMode || p.ConfPath != "") {
		confPath := p.ConfPath
		if confPath == "" {
			confPath = findDefaultConf()
		}
		if confPath != "" {
			if err := p.loadConfFile(confPath); err != nil && p.ConfPath != "" {
				return nil, err
			}
		}
	}

	// Parse CLI arguments.
	var positional []string
	var cliOut string
	var cliChecksum checksum.Spec
	var cliDryRun bool
	var cliRateLimit int64
	var cliGID string
	var cliPaused bool
	var cliSelectFile string
	var cliUploadLimit int64
	cliIndexOut := make(map[int]string)

	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			positional = append(positional, args[i+1:]...)
			break
		}
		if !strings.HasPrefix(arg, "-") || arg == "-" {
			positional = append(positional, arg)
			continue
		}

		var name, val string
		hasVal := false

		if strings.HasPrefix(arg, "--") {
			body := arg[2:]
			if eq := strings.IndexByte(body, '='); eq >= 0 {
				name = body[:eq]
				val = body[eq+1:]
				hasVal = true
			} else {
				name = body
			}
		} else {
			// Short option, e.g. -x16 or -x 16 or -c
			short := arg[1:2]
			name = shortToLong(short)
			if name == "" {
				return nil, fmt.Errorf("unknown option: -%s", short)
			}
			if len(arg) > 2 {
				val = arg[2:]
				if strings.HasPrefix(val, "=") {
					val = val[1:]
				}
				hasVal = true
			}
		}

		// All BitTorrent options are natively supported; --ignore-torrent-options is kept as a no-op compatibility flag.

		if name == "help" {
			p.ShowHelp = true
			return p, nil
		}
		if name == "version" {
			p.ShowVersion = true
			return p, nil
		}

		if isBoolOption(name) {
			if !hasVal {
				val = "true"
			}
		} else if !hasVal {
			if i+1 >= len(args) {
				return nil, fmt.Errorf("option --%s requires a value", name)
			}
			i++
			val = args[i]
		}

		if err := p.applyOption(name, val, &cliOut, &cliChecksum, &cliDryRun, &cliRateLimit, &cliGID, &cliPaused, &cliSelectFile, &cliUploadLimit, cliIndexOut); err != nil {
			return nil, err
		}
	}

	var indexOutCopy map[int]string
	if len(cliIndexOut) > 0 {
		indexOutCopy = make(map[int]string, len(cliIndexOut))
		for k, v := range cliIndexOut {
			indexOutCopy[k] = v
		}
	}

	// Build requests from positional URIs (multiple URIs on CLI = mirrors of one file unless -Z / --force-sequential).
	if len(positional) > 0 {
		expanded := positional
		if p.ParameterizedURI {
			expanded = expandParameterizedList(positional)
		}
		if p.ForceSequential {
			for _, u := range expanded {
				p.Requests = append(p.Requests, gdl.Request{
					URIs:        []string{u},
					Checksum:    cliChecksum,
					DryRun:      cliDryRun,
					RateLimit:   cliRateLimit,
					UploadLimit: cliUploadLimit,
					SelectFile:  cliSelectFile,
					IndexOut:    indexOutCopy,
					GID:         cliGID,
					Paused:      cliPaused,
				})
			}
		} else {
			p.Requests = append(p.Requests, gdl.Request{
				URIs:        expanded,
				Out:         cliOut,
				Checksum:    cliChecksum,
				DryRun:      cliDryRun,
				RateLimit:   cliRateLimit,
				UploadLimit: cliUploadLimit,
				SelectFile:  cliSelectFile,
				IndexOut:    indexOutCopy,
				GID:         cliGID,
				Paused:      cliPaused,
			})
		}
	}

	// Load -T / --torrent-file entry.
	if p.TorrentFile != "" {
		p.Requests = append(p.Requests, gdl.Request{
			URIs:        []string{p.TorrentFile},
			Out:         cliOut,
			RateLimit:   cliRateLimit,
			UploadLimit: cliUploadLimit,
			SelectFile:  cliSelectFile,
			IndexOut:    indexOutCopy,
			GID:         cliGID,
			Paused:      cliPaused,
		})
	}

	// Load -i / --input-file entries.
	if p.InputFile != "" {
		reqs, err := ParseInputFile(p.InputFile, p.ParameterizedURI)
		if err != nil {
			return nil, err
		}
		p.Requests = append(p.Requests, reqs...)
	}

	// Load -M / --metalink-file entries (non-torrent mirrors only).
	if p.MetalinkFile != "" {
		entries, err := protocol.ParseMetalinkFileWithOptions(p.MetalinkFile, protocol.MetalinkFilter{
			BaseURI:           p.Config.MetalinkBaseURI,
			Language:          p.Config.MetalinkLanguage,
			Location:          p.Config.MetalinkLocation,
			OS:                p.Config.MetalinkOS,
			Version:           p.Config.MetalinkVersion,
			PreferredProtocol: p.Config.MetalinkPreferredProtocol,
			UniqueProtocol:    p.Config.MetalinkEnableUniqueProtocol,
		})
		if err != nil {
			return nil, err
		}
		for _, e := range entries {
			p.Requests = append(p.Requests, gdl.Request{
				URIs:     e.URIs,
				Out:      e.Filename,
				Checksum: e.Checksum,
			})
		}
	}

	// Auto-enable HTTP/2 batch transport when downloading many separate files (e.g. -i with > 10 files).
	if len(p.Requests) >= 10 {
		p.Config.UseHTTP2Batch = true
	}

	return p, nil
}

func (p *ParsedCLI) loadConfFile(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	var dummyOut string
	var dummyCS checksum.Spec
	var dummyDry bool
	var dummyRL int64

	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		eq := strings.IndexByte(line, '=')
		var k, v string
		if eq < 0 {
			k = strings.TrimSpace(line)
			v = "true"
		} else {
			k = strings.TrimSpace(line[:eq])
			v = strings.TrimSpace(line[eq+1:])
		}
		var dummyGID string
		var dummyPaused bool
		var dummySelectFile string
		var dummyUL int64
		dummyIndexOut := make(map[int]string)
		_ = p.applyOption(k, v, &dummyOut, &dummyCS, &dummyDry, &dummyRL, &dummyGID, &dummyPaused, &dummySelectFile, &dummyUL, dummyIndexOut)
	}
	return sc.Err()
}

func (p *ParsedCLI) applyOption(name, val string, cliOut *string, cliChecksum *checksum.Spec, cliDryRun *bool, cliRateLimit *int64, cliGID *string, cliPaused *bool, cliSelectFile *string, cliUploadLimit *int64, cliIndexOut map[int]string) error {
	switch name {
	case "dir":
		p.Config.Dir = engine.ExpandPath(val)
	case "out":
		*cliOut = engine.ExpandPath(val)
	case "input-file":
		p.InputFile = engine.ExpandPath(val)
	case "metalink-file":
		p.MetalinkFile = val
	case "torrent-file":
		p.TorrentFile = val
	case "select-file":
		*cliSelectFile = val
	case "max-overall-upload-limit":
		n, err := ParseSize(val)
		if err != nil {
			return fmt.Errorf("invalid max-overall-upload-limit: %q", val)
		}
		p.Config.GlobalUploadLimit = n
	case "max-upload-limit":
		n, err := ParseSize(val)
		if err != nil {
			return fmt.Errorf("invalid max-upload-limit: %q", val)
		}
		*cliUploadLimit = n
	case "seed-ratio":
		f, err := strconv.ParseFloat(val, 64)
		if err != nil || f < 0 {
			return fmt.Errorf("invalid seed-ratio: %q", val)
		}
		p.Config.SeedRatio = f
	case "seed-time":
		f, err := strconv.ParseFloat(val, 64)
		if err != nil || f < 0 {
			return fmt.Errorf("invalid seed-time: %q", val)
		}
		p.Config.SeedTime = time.Duration(f * float64(time.Minute))
	case "bt-max-peers":
		n, err := strconv.Atoi(val)
		if err != nil || n < 0 {
			return fmt.Errorf("invalid bt-max-peers: %q", val)
		}
		p.Config.BTMaxPeers = n
	case "listen-port":
		// Accept single port or aria2c range like "6881-6999" (use first port).
		portStr := strings.SplitN(strings.SplitN(val, ",", 2)[0], "-", 2)[0]
		n, err := strconv.Atoi(strings.TrimSpace(portStr))
		if err != nil || n < 0 || n > 65535 {
			return fmt.Errorf("invalid listen-port: %q", val)
		}
		p.Config.ListenPort = strings.TrimSpace(val)
	case "enable-dht":
		p.Config.EnableDHT = parseBool(val)
	case "enable-peer-exchange":
		p.Config.EnablePEX = parseBool(val)
	case "bt-enable-lpd":
		p.Config.EnableLPD = parseBool(val)
	case "bt-sequential":
		p.Config.BTSequential = parseBool(val)
	case "follow-torrent":
		p.Config.FollowTorrent = strings.ToLower(val) != "false" && strings.ToLower(val) != "0"
	case "enable-dht6":
		p.Config.EnableDHT6 = parseBool(val)
	case "bt-detach-seed-only":
		p.Config.BTDetachSeedOnly = parseBool(val)
	case "bt-enable-hook-after-hash-check":
		p.Config.BTEnableHookAfterHashCheck = parseBool(val)
	case "bt-force-encryption":
		p.Config.BTForceEncryption = parseBool(val)
	case "bt-hash-check-seed":
		p.Config.BTHashCheckSeed = parseBool(val)
	case "bt-load-saved-metadata":
		p.Config.BTLoadSavedMetadata = parseBool(val)
	case "bt-max-open-files":
		n, err := strconv.Atoi(val)
		if err != nil || n < 1 {
			return fmt.Errorf("invalid bt-max-open-files: %q", val)
		}
		p.Config.BTMaxOpenFiles = n
	case "bt-metadata-only":
		p.Config.BTMetadataOnly = parseBool(val)
	case "bt-min-crypto-level":
		p.Config.BTMinCryptoLevel = strings.ToLower(strings.TrimSpace(val))
	case "bt-prioritize-piece":
		p.Config.BTPrioritizePiece = strings.TrimSpace(val)
	case "bt-remove-unselected-file":
		p.Config.BTRemoveUnselectedFile = parseBool(val)
	case "bt-request-peer-speed-limit":
		n, err := ParseSize(val)
		if err != nil {
			return fmt.Errorf("invalid bt-request-peer-speed-limit: %q", val)
		}
		p.Config.BTRequestPeerSpeedLimit = n
	case "bt-require-crypto":
		p.Config.BTRequireCrypto = parseBool(val)
	case "bt-save-metadata":
		p.Config.BTSaveMetadata = parseBool(val)
	case "bt-seed-unverified":
		p.Config.BTSeedUnverified = parseBool(val)
	case "bt-stop-timeout":
		n, err := strconv.Atoi(val)
		if err != nil || n < 0 {
			return fmt.Errorf("invalid bt-stop-timeout: %q", val)
		}
		p.Config.BTStopTimeout = time.Duration(n) * time.Second
	case "bt-tracker":
		for _, t := range strings.Split(val, ",") {
			if t = strings.TrimSpace(t); t != "" {
				p.Config.BTTracker = append(p.Config.BTTracker, t)
			}
		}
	case "bt-exclude-tracker":
		for _, t := range strings.Split(val, ",") {
			if t = strings.TrimSpace(t); t != "" {
				p.Config.BTExcludeTracker = append(p.Config.BTExcludeTracker, t)
			}
		}
	case "bt-tracker-connect-timeout":
		n, err := strconv.Atoi(val)
		if err != nil || n < 0 {
			return fmt.Errorf("invalid bt-tracker-connect-timeout: %q", val)
		}
		p.Config.BTTrackerConnectTimeout = time.Duration(n) * time.Second
	case "bt-tracker-interval":
		n, err := strconv.Atoi(val)
		if err != nil || n < 0 {
			return fmt.Errorf("invalid bt-tracker-interval: %q", val)
		}
		p.Config.BTTrackerInterval = time.Duration(n) * time.Second
	case "bt-tracker-timeout":
		n, err := strconv.Atoi(val)
		if err != nil || n < 0 {
			return fmt.Errorf("invalid bt-tracker-timeout: %q", val)
		}
		p.Config.BTTrackerTimeout = time.Duration(n) * time.Second
	case "bt-external-ip":
		p.Config.BTExternalIP = strings.TrimSpace(val)
	case "bt-lpd-interface":
		p.Config.BTLPDInterface = strings.TrimSpace(val)
	case "dht-entry-point":
		p.Config.DHTEntryPoint = strings.TrimSpace(val)
	case "dht-entry-point6":
		p.Config.DHTEntryPoint6 = strings.TrimSpace(val)
	case "dht-file-path":
		p.Config.DHTFilePath = strings.TrimSpace(val)
	case "dht-file-path6":
		p.Config.DHTFilePath6 = strings.TrimSpace(val)
	case "dht-listen-port":
		p.Config.DHTListenPort = strings.TrimSpace(val)
	case "dht-listen-addr6":
		p.Config.DHTListenAddr6 = strings.TrimSpace(val)
	case "dht-message-timeout":
		n, err := strconv.Atoi(val)
		if err != nil || n < 0 {
			return fmt.Errorf("invalid dht-message-timeout: %q", val)
		}
		p.Config.DHTMessageTimeout = time.Duration(n) * time.Second
	case "peer-id-prefix":
		p.Config.PeerIDPrefix = val
	case "peer-agent":
		p.Config.PeerAgent = val
	case "index-out":
		if eq := strings.IndexByte(val, '='); eq > 0 {
			if idx, err := strconv.Atoi(strings.TrimSpace(val[:eq])); err == nil && idx > 0 {
				cliIndexOut[idx] = engine.ExpandPath(strings.TrimSpace(val[eq+1:]))
			}
		}
	case "on-bt-download-complete":
		p.Hooks.OnBTComplete = val
	case "hash-check-only":
		p.Config.HashCheckOnly = parseBool(val)
	case "conf-path":
		p.ConfPath = val
	case "no-conf":
		p.NoConf = parseBool(val)
	case "ignore-torrent-options":
		p.IgnoreTorrentOpts = parseBool(val)
	case "max-concurrent-downloads":
		n, err := strconv.Atoi(val)
		if err != nil || n < 1 {
			return fmt.Errorf("invalid max-concurrent-downloads: %q", val)
		}
		p.Config.MaxConcurrent = n
	case "split":
		n, err := strconv.Atoi(val)
		if err != nil || n < 1 {
			return fmt.Errorf("invalid split: %q", val)
		}
		p.Config.Split = n
	case "max-connection-per-server":
		n, err := strconv.Atoi(val)
		if err != nil || n < 1 {
			return fmt.Errorf("invalid max-connection-per-server: %q", val)
		}
		p.Config.MaxConnPerServer = n
	case "min-split-size":
		n, err := ParseSize(val)
		if err != nil || n < 1 {
			return fmt.Errorf("invalid min-split-size: %q", val)
		}
		p.Config.MinSplitSize = n
	case "file-allocation":
		p.Config.FileAllocation = strings.ToLower(val)
	case "continue":
		p.Config.Continue = parseBool(val)
	case "allow-overwrite":
		p.Config.AllowOverwrite = parseBool(val)
	case "auto-file-renaming":
		p.Config.AutoFileRename = parseBool(val)
	case "remove-control-file":
		p.Config.RemoveControl = parseBool(val)
	case "check-integrity":
		p.Config.CheckIntegrity = parseBool(val)
	case "always-resume":
		p.Config.AlwaysResume = parseBool(val)
	case "force-save":
		p.Config.ForceSave = parseBool(val)
	case "enable-http-pipelining":
		p.Config.EnableHTTPPipelining = parseBool(val)
	case "reuse-uri":
		p.Config.ReuseURI = parseBool(val)
	case "async-dns":
		p.Config.AsyncDNS = parseBool(val)
	case "enable-async-dns6":
		p.Config.EnableAsyncDNS6 = parseBool(val)
	case "enable-mmap":
		p.Config.EnableMmap = parseBool(val)
	case "ftp-pasv":
		p.Config.FTPPasv = parseBool(val)
	case "ftp-reuse-connection":
		p.Config.FTPReuseConnection = parseBool(val)
	case "content-disposition-default-utf8":
		p.Config.ContentDispUTF8 = parseBool(val)
	case "allow-piece-length-change":
		p.Config.AllowPieceLengthChange = parseBool(val)
	case "deferred-input":
		p.DeferredInput = parseBool(val)
	case "enable-color":
		p.EnableColor = parseBool(val)
	case "http-auth-challenge":
		p.Config.HTTPAuthChallenge = parseBool(val)
	case "http-want-digest":
		p.Config.HTTPWantDigest = parseBool(val)
	case "no-want-digest-header":
		p.Config.HTTPWantDigest = !parseBool(val)
	case "keep-unfinished-download-result":
		p.Config.KeepUnfinishedDownloadResult = parseBool(val)
	case "metalink-enable-unique-protocol":
		p.Config.MetalinkEnableUniqueProtocol = parseBool(val)
	case "optimize-concurrent-downloads":
		p.Config.OptimizeConcurrentDownloads = parseBool(val)
	case "pause-metadata":
		p.Config.PauseMetadata = parseBool(val)
	case "realtime-chunk-checksum":
		p.Config.RealtimeChunkChecksum = parseBool(val)
	case "rpc-save-upload-metadata":
		p.Config.RPCSaveUploadMetadata = parseBool(val)
	case "save-not-found":
		p.Config.SaveNotFound = parseBool(val)
	case "show-files":
		p.ShowFiles = parseBool(val)
	case "truncate-console-readout":
		p.TruncateConsoleReadout = parseBool(val)
	case "max-resume-failure-tries":
		n, err := strconv.Atoi(val)
		if err != nil || n < 0 {
			return fmt.Errorf("invalid max-resume-failure-tries: %q", val)
		}
		p.Config.MaxResumeFailureTries = n
	case "stream-piece-selector":
		p.Config.StreamPieceSelector = strings.ToLower(strings.TrimSpace(val))
	case "ftp-type":
		p.Config.FTPType = strings.ToLower(strings.TrimSpace(val))
	case "ssh-host-key-md":
		p.Config.SSHHostKeyMD = strings.TrimSpace(val)
	case "auto-save-interval":
		n, err := strconv.Atoi(val)
		if err != nil || n < 0 {
			return fmt.Errorf("invalid auto-save-interval: %q", val)
		}
		p.Config.AutoSaveInterval = time.Duration(n) * time.Second
	case "disk-cache":
		n, err := ParseSize(val)
		if err != nil {
			return fmt.Errorf("invalid disk-cache: %q", val)
		}
		p.Config.DiskCache = n
	case "piece-length":
		n, err := ParseSize(val)
		if err != nil || n < 1 {
			return fmt.Errorf("invalid piece-length: %q", val)
		}
		p.Config.PieceLength = n
	case "max-download-result":
		n, err := strconv.Atoi(val)
		if err != nil || n < 0 {
			return fmt.Errorf("invalid max-download-result: %q", val)
		}
		p.Config.MaxDownloadResult = n
	case "async-dns-server":
		p.Config.AsyncDNSServer = strings.TrimSpace(val)
	case "download-result":
		p.DownloadResult = strings.ToLower(strings.TrimSpace(val))
	case "dscp":
		n, err := strconv.Atoi(val)
		if err != nil || n < 0 || n > 63 {
			return fmt.Errorf("invalid dscp: %q", val)
		}
		p.Config.DSCP = n
	case "event-poll":
		p.Config.EventPoll = strings.ToLower(strings.TrimSpace(val))
	case "follow-metalink":
		p.Config.FollowMetalink = strings.ToLower(strings.TrimSpace(val))
	case "ftp-proxy":
		p.Config.FTPProxy = val
	case "ftp-proxy-user":
		p.Config.FTPProxyUser = val
	case "ftp-proxy-passwd":
		p.Config.FTPProxyPasswd = val
	case "max-mmap-limit":
		n, err := ParseSize(val)
		if err != nil {
			return fmt.Errorf("invalid max-mmap-limit: %q", val)
		}
		p.Config.MaxMmapLimit = n
	case "metalink-base-uri":
		p.Config.MetalinkBaseURI = val
	case "metalink-language":
		p.Config.MetalinkLanguage = val
	case "metalink-location":
		p.Config.MetalinkLocation = val
	case "metalink-os":
		p.Config.MetalinkOS = val
	case "metalink-preferred-protocol":
		p.Config.MetalinkPreferredProtocol = strings.ToLower(strings.TrimSpace(val))
	case "metalink-version":
		p.Config.MetalinkVersion = val
	case "multiple-interface":
		p.Config.MultipleInterface = strings.TrimSpace(val)
	case "proxy-method":
		p.Config.ProxyMethod = strings.ToLower(strings.TrimSpace(val))
	case "rlimit-nofile":
		n, err := strconv.ParseUint(val, 10, 64)
		if err != nil {
			return fmt.Errorf("invalid rlimit-nofile: %q", val)
		}
		p.RLimitNoFile = n
	case "server-stat-if":
		p.Config.ServerStatIf = val
	case "server-stat-of":
		p.Config.ServerStatOf = val
	case "server-stat-timeout":
		n, err := strconv.Atoi(val)
		if err != nil || n < 0 {
			return fmt.Errorf("invalid server-stat-timeout: %q", val)
		}
		p.Config.ServerStatTimeout = time.Duration(n) * time.Second
	case "no-file-allocation-limit":
		n, err := ParseSize(val)
		if err != nil {
			return fmt.Errorf("invalid no-file-allocation-limit: %q", val)
		}
		p.Config.NoFileAllocationLimit = n
	case "socket-recv-buffer-size":
		n, err := ParseSize(val)
		if err != nil {
			return fmt.Errorf("invalid socket-recv-buffer-size: %q", val)
		}
		p.Config.SocketRecvBufSize = int(n)
	case "min-tls-version":
		p.Config.MinTLSVersion = val
	case "retry-on-400":
		p.Config.RetryOn400 = parseBool(val)
	case "retry-on-403":
		p.Config.RetryOn403 = parseBool(val)
	case "retry-on-406":
		p.Config.RetryOn406 = parseBool(val)
	case "retry-on-unknown":
		p.Config.RetryOnUnknown = parseBool(val)
	case "use-head":
		p.Config.UseHead = parseBool(val)
	case "gid":
		*cliGID = val
	case "pause":
		*cliPaused = parseBool(val)
	case "stderr":
		p.Stderr = parseBool(val)
	case "checksum":
		spec, err := checksum.Parse(val)
		if err != nil {
			return err
		}
		*cliChecksum = spec
	case "dry-run":
		*cliDryRun = parseBool(val)
	case "remote-time":
		p.Config.RemoteTime = parseBool(val)
	case "conditional-get":
		p.Config.ConditionalGet = parseBool(val)
	case "http-accept-gzip":
		p.Config.AcceptGzip = parseBool(val)
	case "http-no-cache":
		p.Config.NoCache = parseBool(val)
	case "enable-http-keep-alive":
		p.Config.DisableKeepAlive = !parseBool(val)
	case "uri-selector":
		p.Config.URISelector = strings.ToLower(val)
	case "user-agent":
		p.Config.UserAgent = val
	case "referer":
		p.Config.Referer = val
	case "header":
		if p.Config.Headers == nil {
			p.Config.Headers = make(http.Header)
		}
		if idx := strings.IndexByte(val, ':'); idx > 0 {
			p.Config.Headers.Add(strings.TrimSpace(val[:idx]), strings.TrimSpace(val[idx+1:]))
		}
	case "http-user":
		p.Config.HTTPUser = val
	case "http-passwd":
		p.Config.HTTPPasswd = val
	case "ftp-user":
		p.Config.FTPUser = val
	case "ftp-passwd":
		p.Config.FTPPasswd = val
	case "load-cookies":
		p.Config.LoadCookiesPath = engine.ExpandPath(val)
	case "save-cookies":
		p.Config.SaveCookiesPath = engine.ExpandPath(val)
	case "no-netrc":
		p.Config.NoNetrc = parseBool(val)
	case "netrc-path":
		p.Config.NetrcPath = engine.ExpandPath(val)
	case "all-proxy":
		p.Config.AllProxy = val
	case "all-proxy-user":
		p.Config.AllProxyUser = val
	case "all-proxy-passwd":
		p.Config.AllProxyPasswd = val
	case "http-proxy":
		p.Config.HTTPProxy = val
	case "http-proxy-user":
		p.Config.HTTPProxyUser = val
	case "http-proxy-passwd":
		p.Config.HTTPProxyPasswd = val
	case "https-proxy":
		p.Config.HTTPSProxy = val
	case "https-proxy-user":
		p.Config.HTTPSProxyUser = val
	case "https-proxy-passwd":
		p.Config.HTTPSProxyPasswd = val
	case "no-proxy":
		p.Config.NoProxy = val
	case "check-certificate":
		p.Config.CheckCertificate = parseBool(val)
	case "ca-certificate":
		p.Config.CACertPath = val
	case "certificate":
		p.Config.ClientCertPath = val
	case "private-key":
		p.Config.ClientKeyPath = val
	case "disable-ipv6":
		p.Config.DisableIPv6 = parseBool(val)
	case "interface":
		p.Config.Interface = val
	case "max-overall-download-limit":
		n, err := ParseSize(val)
		if err != nil {
			return fmt.Errorf("invalid max-overall-download-limit: %q", val)
		}
		p.Config.GlobalRateLimit = n
	case "max-download-limit":
		n, err := ParseSize(val)
		if err != nil {
			return fmt.Errorf("invalid max-download-limit: %q", val)
		}
		*cliRateLimit = n
	case "lowest-speed-limit":
		n, err := ParseSize(val)
		if err != nil {
			return fmt.Errorf("invalid lowest-speed-limit: %q", val)
		}
		p.Config.LowestSpeedLimit = n
	case "max-tries":
		n, err := strconv.Atoi(val)
		if err != nil {
			return fmt.Errorf("invalid max-tries: %q", val)
		}
		p.Config.MaxTries = n
	case "retry-wait":
		n, err := strconv.Atoi(val)
		if err != nil {
			return fmt.Errorf("invalid retry-wait: %q", val)
		}
		p.Config.RetryWait = time.Duration(n) * time.Second
	case "timeout":
		n, err := strconv.Atoi(val)
		if err != nil {
			return fmt.Errorf("invalid timeout: %q", val)
		}
		p.Config.Timeout = time.Duration(n) * time.Second
	case "connect-timeout":
		n, err := strconv.Atoi(val)
		if err != nil {
			return fmt.Errorf("invalid connect-timeout: %q", val)
		}
		p.Config.ConnectTimeout = time.Duration(n) * time.Second
	case "max-file-not-found":
		n, err := strconv.Atoi(val)
		if err != nil {
			return fmt.Errorf("invalid max-file-not-found: %q", val)
		}
		p.Config.MaxFileNotFound = n
	case "quiet":
		p.Quiet = parseBool(val)
	case "show-console-readout":
		p.ShowConsoleReadout = parseBool(val)
	case "human-readable":
		p.HumanReadable = parseBool(val)
	case "summary-interval":
		n, _ := strconv.Atoi(val)
		p.SummaryInterval = time.Duration(n) * time.Second
	case "console-log-level":
		p.ConsoleLogLevel = strings.ToLower(val)
	case "log":
		p.LogFile = val
	case "log-level":
		p.LogLevel = strings.ToLower(val)
	case "save-session":
		p.SaveSession = engine.ExpandPath(val)
	case "save-session-interval":
		n, _ := strconv.Atoi(val)
		p.SaveSessionInterval = time.Duration(n) * time.Second
	case "db-path":
		p.DBPath = val
	case "no-persist", "in-memory":
		p.NoPersist = parseBool(val)
	case "force-sequential":
		p.ForceSequential = parseBool(val)
	case "parameterized-uri":
		p.ParameterizedURI = parseBool(val)
	case "stop":
		n, _ := strconv.Atoi(val)
		p.StopAfter = time.Duration(n) * time.Second
	case "stop-with-process":
		p.StopWithPID, _ = strconv.Atoi(val)
	case "on-download-start":
		p.Hooks.OnStart = val
	case "on-download-pause":
		p.Hooks.OnPause = val
	case "on-download-stop":
		p.Hooks.OnStop = val
	case "on-download-complete":
		p.Hooks.OnComplete = val
	case "on-download-error":
		p.Hooks.OnError = val
	case "enable-rpc":
		p.RPC.Enabled = parseBool(val)
	case "rpc-listen-port":
		n, err := strconv.Atoi(val)
		if err != nil || n < 1 || n > 65535 {
			return fmt.Errorf("invalid rpc-listen-port: %q", val)
		}
		p.RPC.ListenPort = n
	case "rpc-listen-all":
		p.RPC.ListenAll = parseBool(val)
	case "rpc-secret":
		p.RPC.Secret = val
	case "rpc-allow-origin-all":
		p.RPC.AllowOriginAll = parseBool(val)
	case "rpc-max-request-size":
		n, _ := ParseSize(val)
		if n > 0 {
			p.RPC.MaxRequestSize = n
		}
	case "rpc-secure":
		p.RPC.Secure = parseBool(val)
	case "rpc-certificate":
		p.RPC.Certificate = val
	case "rpc-private-key":
		p.RPC.PrivateKey = val
	case "rpc-user":
		p.RPC.User = val
	case "rpc-passwd":
		p.RPC.Password = val
	case "daemon":
		p.Daemon = parseBool(val)
	case "watch-clipboard":
		p.WatchClipboard = parseBool(val)
	case "cnl-listen":
		p.CNLListen = strings.TrimSpace(val)
	default:
		return fmt.Errorf("unknown option: --%s", name)
	}
	return nil
}

// ParseInputFile parses an aria2c -i input file (or stdin if path == "-").
func ParseInputFile(path string, parameterized bool) ([]gdl.Request, error) {
	var r io.Reader
	if path == "-" {
		r = os.Stdin
	} else {
		f, err := os.Open(path)
		if err != nil {
			return nil, err
		}
		defer f.Close()
		r = f
	}

	var reqs []gdl.Request
	var cur *gdl.Request

	flush := func() {
		if cur != nil && len(cur.URIs) > 0 {
			reqs = append(reqs, *cur)
		}
		cur = nil
	}

	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64<<10), 4<<20)
	for sc.Scan() {
		raw := sc.Text()
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		// Indented line = per-download option for current entry.
		if (strings.HasPrefix(raw, " ") || strings.HasPrefix(raw, "\t")) && cur != nil {
			eq := strings.IndexByte(trimmed, '=')
			if eq > 0 {
				k := strings.TrimSpace(trimmed[:eq])
				v := strings.TrimSpace(trimmed[eq+1:])
				applyRequestOption(cur, k, v)
			}
			continue
		}
		flush()
		// Tab-separated URIs on one line = mirrors for one download.
		parts := strings.Split(trimmed, "\t")
		var uris []string
		for _, part := range parts {
			u := strings.TrimSpace(part)
			if u == "" {
				continue
			}
			if parameterized {
				uris = append(uris, ExpandParameterizedURI(u)...)
			} else {
				uris = append(uris, u)
			}
		}
		if len(uris) > 0 {
			cur = &gdl.Request{URIs: uris}
		}
	}
	flush()
	return reqs, sc.Err()
}

func applyRequestOption(req *gdl.Request, k, v string) {
	switch k {
	case "dir":
		req.Dir = engine.ExpandPath(v)
	case "out":
		req.Out = engine.ExpandPath(v)
	case "split":
		req.Split, _ = strconv.Atoi(v)
	case "max-connection-per-server":
		req.MaxConnPerServer, _ = strconv.Atoi(v)
	case "min-split-size":
		req.MinSplitSize, _ = ParseSize(v)
	case "file-allocation":
		req.FileAllocation = v
	case "continue":
		b := parseBool(v)
		req.Continue = &b
	case "allow-overwrite":
		b := parseBool(v)
		req.AllowOverwrite = &b
	case "auto-file-renaming":
		b := parseBool(v)
		req.AutoFileRename = &b
	case "checksum":
		if spec, err := checksum.Parse(v); err == nil {
			req.Checksum = spec
		}
	case "header":
		if req.Headers == nil {
			req.Headers = make(http.Header)
		}
		if idx := strings.IndexByte(v, ':'); idx > 0 {
			req.Headers.Add(strings.TrimSpace(v[:idx]), strings.TrimSpace(v[idx+1:]))
		}
	case "user-agent":
		req.UserAgent = v
	case "referer":
		req.Referer = v
	case "http-user":
		req.HTTPUser = v
	case "http-passwd":
		req.HTTPPasswd = v
	case "max-download-limit":
		req.RateLimit, _ = ParseSize(v)
	case "lowest-speed-limit":
		req.LowestSpeedLimit, _ = ParseSize(v)
	case "uri-selector":
		req.URISelector = v
	case "gid":
		req.GID = v
	case "pause":
		req.Paused = parseBool(v)
	case "select-file":
		req.SelectFile = v
	case "max-upload-limit":
		req.UploadLimit, _ = ParseSize(v)
	case "seed-ratio":
		if f, err := strconv.ParseFloat(v, 64); err == nil && f >= 0 {
			req.SeedRatio = &f
		}
	case "seed-time":
		if f, err := strconv.ParseFloat(v, 64); err == nil && f >= 0 {
			d := time.Duration(f * float64(time.Minute))
			req.SeedTime = &d
		}
	case "bt-max-peers":
		req.BTMaxPeers, _ = strconv.Atoi(v)
	case "bt-sequential":
		b := parseBool(v)
		req.BTSequential = &b
	case "index-out":
		if eq := strings.IndexByte(v, '='); eq > 0 {
			if idx, err := strconv.Atoi(strings.TrimSpace(v[:eq])); err == nil && idx > 0 {
				if req.IndexOut == nil {
					req.IndexOut = make(map[int]string)
				}
				req.IndexOut[idx] = engine.ExpandPath(strings.TrimSpace(v[eq+1:]))
			}
		}
	case "bt-tracker":
		for _, t := range strings.Split(v, ",") {
			if t = strings.TrimSpace(t); t != "" {
				req.BTTracker = append(req.BTTracker, t)
			}
		}
	case "bt-exclude-tracker":
		for _, t := range strings.Split(v, ",") {
			if t = strings.TrimSpace(t); t != "" {
				req.BTExcludeTracker = append(req.BTExcludeTracker, t)
			}
		}
	case "bt-prioritize-piece":
		req.BTPrioritizePiece = strings.TrimSpace(v)
	case "bt-metadata-only":
		b := parseBool(v)
		req.BTMetadataOnly = &b
	case "bt-save-metadata":
		b := parseBool(v)
		req.BTSaveMetadata = &b
	case "bt-load-saved-metadata":
		b := parseBool(v)
		req.BTLoadSavedMetadata = &b
	case "bt-remove-unselected-file":
		b := parseBool(v)
		req.BTRemoveUnselectedFile = &b
	case "bt-stop-timeout":
		if n, err := strconv.Atoi(v); err == nil && n >= 0 {
			req.BTStopTimeout = time.Duration(n) * time.Second
		}
	case "hash-check-only":
		b := parseBool(v)
		req.HashCheckOnly = &b
	case "pause-metadata":
		b := parseBool(v)
		req.PauseMetadata = &b
	case "check-integrity":
		b := parseBool(v)
		req.CheckIntegrity = &b
	}
}

// ParseSize parses aria2c byte-size strings like "1024", "512K", "10M", "2G".
func ParseSize(s string) (int64, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0, errors.New("empty size")
	}
	mult := int64(1)
	last := s[len(s)-1]
	switch last {
	case 'K', 'k':
		mult = 1 << 10
		s = s[:len(s)-1]
	case 'M', 'm':
		mult = 1 << 20
		s = s[:len(s)-1]
	case 'G', 'g':
		mult = 1 << 30
		s = s[:len(s)-1]
	}
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil || n < 0 {
		return 0, fmt.Errorf("invalid size %q", s)
	}
	return n * mult, nil
}

// ExpandParameterizedURI expands aria2c -P patterns: {a,b,c} and [start-end:step].
func ExpandParameterizedURI(uri string) []string {
	// Brace expansion {a,b,c}
	if i := strings.IndexByte(uri, '{'); i >= 0 {
		if j := strings.IndexByte(uri[i:], '}'); j > 0 {
			j += i
			prefix := uri[:i]
			suffix := uri[j+1:]
			alts := strings.Split(uri[i+1:j], ",")
			var out []string
			for _, alt := range alts {
				out = append(out, ExpandParameterizedURI(prefix+alt+suffix)...)
			}
			return out
		}
	}
	// Bracket numeric range [01-10:2]
	re := regexp.MustCompile(`\[(\d+)-(\d+)(?::(\d+))?\]`)
	if loc := re.FindStringSubmatchIndex(uri); loc != nil {
		prefix := uri[:loc[0]]
		suffix := uri[loc[1]:]
		startStr := uri[loc[2]:loc[3]]
		endStr := uri[loc[4]:loc[5]]
		step := 1
		if loc[6] >= 0 {
			step, _ = strconv.Atoi(uri[loc[6]:loc[7]])
			if step <= 0 {
				step = 1
			}
		}
		start, _ := strconv.Atoi(startStr)
		end, _ := strconv.Atoi(endStr)
		width := 0
		if len(startStr) > 1 && startStr[0] == '0' {
			width = len(startStr)
		}
		var out []string
		for v := start; v <= end; v += step {
			var num string
			if width > 0 {
				num = fmt.Sprintf("%0*d", width, v)
			} else {
				num = strconv.Itoa(v)
			}
			out = append(out, ExpandParameterizedURI(prefix+num+suffix)...)
		}
		return out
	}
	return []string{uri}
}

func expandParameterizedList(in []string) []string {
	var out []string
	for _, u := range in {
		out = append(out, ExpandParameterizedURI(u)...)
	}
	return out
}

func findDefaultConf() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	candidates := []string{
		filepath.Join(home, ".config", "gdl", "gdl.conf"),
		filepath.Join(home, ".config", "aria2", "aria2.conf"),
		filepath.Join(home, ".aria2", "aria2.conf"),
	}
	for _, c := range candidates {
		if fi, err := os.Stat(c); err == nil && !fi.IsDir() {
			return c
		}
	}
	return ""
}

func parseBool(s string) bool {
	s = strings.ToLower(strings.TrimSpace(s))
	return s == "" || s == "true" || s == "1" || s == "yes"
}

func shortToLong(s string) string {
	switch s {
	case "d":
		return "dir"
	case "o":
		return "out"
	case "i":
		return "input-file"
	case "j":
		return "max-concurrent-downloads"
	case "c":
		return "continue"
	case "l":
		return "log"
	case "q":
		return "quiet"
	case "x":
		return "max-connection-per-server"
	case "s":
		return "split"
	case "k":
		return "min-split-size"
	case "U":
		return "user-agent"
	case "m":
		return "max-tries"
	case "t":
		return "timeout"
	case "R":
		return "remote-time"
	case "P":
		return "parameterized-uri"
	case "Z":
		return "force-sequential"
	case "M":
		return "metalink-file"
	case "S":
		return "show-files"
	case "T":
		return "torrent-file"
	case "V":
		return "check-integrity"
	case "D":
		return "daemon"
	case "h":
		return "help"
	case "v":
		return "version"
	default:
		return ""
	}
}

func isBoolOption(name string) bool {
	switch name {
	case "continue", "quiet", "no-conf", "allow-overwrite", "auto-file-renaming",
		"remove-control-file", "check-integrity", "dry-run", "remote-time",
		"conditional-get", "http-accept-gzip", "http-no-cache", "enable-http-keep-alive",
		"enable-http-pipelining", "reuse-uri", "no-netrc", "check-certificate",
		"disable-ipv6", "async-dns", "enable-async-dns6", "enable-mmap", "show-console-readout",
		"human-readable", "force-sequential", "parameterized-uri", "always-resume",
		"force-save", "ftp-pasv", "ftp-reuse-connection", "content-disposition-default-utf8",
		"enable-rpc", "rpc-listen-all", "rpc-allow-origin-all", "rpc-secure",
		"rpc-save-upload-metadata", "daemon", "ignore-torrent-options",
		"allow-piece-length-change", "deferred-input", "enable-color",
		"http-auth-challenge", "http-want-digest", "no-want-digest-header",
		"keep-unfinished-download-result", "metalink-enable-unique-protocol",
		"optimize-concurrent-downloads", "follow-metalink", "pause", "pause-metadata",
		"realtime-chunk-checksum", "retry-on-400", "retry-on-403", "retry-on-406",
		"retry-on-unknown", "save-not-found", "show-files", "stderr", "truncate-console-readout", "use-head",
		"no-persist", "in-memory",
		"watch-clipboard",
		"enable-dht", "enable-dht6", "enable-peer-exchange", "bt-enable-lpd", "bt-sequential",
		"bt-detach-seed-only", "bt-enable-hook-after-hash-check", "bt-force-encryption",
		"bt-hash-check-seed", "bt-load-saved-metadata", "bt-metadata-only",
		"bt-remove-unselected-file", "bt-require-crypto", "bt-save-metadata", "bt-seed-unverified", "hash-check-only":
		return true
	default:
		return false
	}
}

func isTorrentOption(name string) bool {
	if strings.HasPrefix(name, "bt-") ||
		strings.HasPrefix(name, "dht-") ||
		strings.HasPrefix(name, "seed-") {
		return true
	}
	switch name {
	case "torrent-file", "follow-torrent", "enable-dht", "enable-dht6",
		"enable-peer-exchange", "listen-port", "peer-id-prefix", "peer-agent",
		"max-overall-upload-limit", "max-upload-limit", "select-file", "index-out",
		"on-bt-download-complete":
		return true
	}
	return false
}
