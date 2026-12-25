package gdl

import (
	"context"
	"net/http"
	"time"

	"github.com/divyam234/gdl/checksum"
	"github.com/divyam234/gdl/bt"
	"github.com/divyam234/gdl/engine"
)

// Progress is a live snapshot of a download's progress.
type Progress = engine.ProgressSnapshot

// Result contains the outcome of a completed download.
type Result = engine.Result

// MirrorStats reports per-mirror throughput and failure metrics.
type MirrorStats = engine.MirrorStats

// Hooks defines lifecycle callbacks for downloads.
type Hooks struct {
	OnStart    func(gid string, req *Request)
	OnPause    func(gid string)
	OnStop     func(gid string)
	OnComplete   func(gid string, res *Result)
	OnBTComplete func(gid string, res *Result)
	OnError      func(gid string, err error)
	OnProgress   func(gid string, p Progress)
}

// Config holds client-wide defaults and transport settings.
type Config struct {
	MaxConcurrent    int
	GlobalRateLimit  int64 // bytes/sec, 0 = unlimited
	DefaultRateLimit int64 // default per-download bytes/sec, 0 = unlimited
	Dir              string
	Split            int
	MaxConnPerServer int
	MinSplitSize     int64
	FileAllocation   string
	Continue         bool
	AllowOverwrite   bool
	AutoFileRename   bool
	RemoveControl    bool
	RemoteTime       bool
	ConditionalGet   bool
	AcceptGzip       bool
	NoCache          bool
	URISelector      string
	UserAgent        string
	Referer          string
	Headers          http.Header
	HTTPUser         string
	HTTPPasswd       string
	FTPUser          string
	FTPPasswd        string
	MaxTries         int
	RetryWait        time.Duration
	Timeout          time.Duration
	ConnectTimeout   time.Duration
	LowestSpeedLimit int64
	MaxFileNotFound  int
	CheckCertificate bool
	CACertPath       string
	ClientCertPath   string
	ClientKeyPath    string
	AllProxy              string
	AllProxyUser          string
	AllProxyPasswd        string
	HTTPProxy             string
	HTTPProxyUser         string
	HTTPProxyPasswd       string
	HTTPSProxy            string
	HTTPSProxyUser        string
	HTTPSProxyPasswd      string
	NoProxy               string
	MinTLSVersion         string
	SocketRecvBufSize     int
	NoFileAllocationLimit int64
	RetryOn400            bool
	RetryOn403            bool
	RetryOn406            bool
	RetryOnUnknown        bool
	UseHead               bool
	DisableIPv6           bool
	Interface             string
	DisableKeepAlive      bool
	LoadCookiesPath  string
	SaveCookiesPath  string
	NoNetrc          bool
	NetrcPath        string
	UseHTTP2Batch    bool
	// Advanced HTTP / FTP / SFTP / Metalink / Engine / Manager options
	CheckIntegrity               bool
	AlwaysResume                 bool
	MaxResumeFailureTries        int
	ForceSave                    bool
	SaveNotFound                 bool
	AutoSaveInterval             time.Duration
	DiskCache                    int64
	PieceLength                  int64
	AllowPieceLengthChange       bool
	StreamPieceSelector          string // "default", "inorder", "random", "geom"
	EnableHTTPPipelining         bool
	ReuseURI                     bool
	HTTPAuthChallenge            bool
	HTTPWantDigest               bool
	ContentDispUTF8              bool
	RealtimeChunkChecksum        bool
	FTPPasv                      bool
	FTPType                      string // "binary", "ascii"
	FTPReuseConnection           bool
	FTPProxy                     string
	FTPProxyUser                 string
	FTPProxyPasswd               string
	SSHHostKeyMD                 string
	FollowMetalink               string // "true", "mem", "false"
	MetalinkBaseURI              string
	MetalinkLanguage             string
	MetalinkLocation             string
	MetalinkOS                   string
	MetalinkVersion              string
	MetalinkPreferredProtocol    string
	MetalinkEnableUniqueProtocol bool
	MaxDownloadResult            int
	KeepUnfinishedDownloadResult bool
	OptimizeConcurrentDownloads  bool
	AsyncDNS                     bool
	EnableAsyncDNS6              bool
	AsyncDNSServer               string
	EnableMmap                   bool
	MaxMmapLimit                 int64
	MultipleInterface            string
	ProxyMethod                  string // "get", "tunnel"
	DSCP                         int
	EventPoll                    string
	ServerStatIf                 string
	ServerStatOf                 string
	ServerStatTimeout            time.Duration
	RPCSaveUploadMetadata        bool
	// BitTorrent defaults
	GlobalUploadLimit          int64         // bytes/sec, 0 = unlimited
	ListenPort                 string        // e.g. "6881-6999" or "0"
	BTMaxPeers                 int           // default 80
	SeedRatio                  float64       // 0 = stop after download; >0 = seed until ratio
	SeedTime                   time.Duration // 0 = no time limit
	EnableDHT                  bool
	EnableDHT6                 bool
	EnablePEX                  bool
	EnableLPD                  bool
	BTSequential               bool
	FollowTorrent              bool
	BTTracker                  []string
	BTExcludeTracker           []string
	BTTrackerConnectTimeout    time.Duration
	BTTrackerTimeout           time.Duration
	BTTrackerInterval          time.Duration
	BTMetadataOnly             bool
	BTSaveMetadata             bool
	BTLoadSavedMetadata        bool
	BTHashCheckSeed            bool
	BTSeedUnverified           bool
	BTRemoveUnselectedFile     bool
	BTPrioritizePiece          string
	BTStopTimeout              time.Duration
	BTDetachSeedOnly           bool
	BTMaxOpenFiles             int
	BTRequestPeerSpeedLimit    int64
	BTExternalIP               string
	BTLPDInterface             string
	BTEnableHookAfterHashCheck bool
	BTForceEncryption          bool
	BTRequireCrypto            bool
	BTMinCryptoLevel           string
	DHTEntryPoint              string
	DHTEntryPoint6             string
	DHTFilePath                string
	DHTFilePath6               string
	DHTListenPort              string
	DHTListenAddr6             string
	DHTMessageTimeout          time.Duration
	PeerIDPrefix               string
	PeerAgent                  string
	HashCheckOnly              bool
	PauseMetadata              bool
	HookOnStart                string
	HookOnPause                string
	HookOnStop                 string
	HookOnComplete             string
	HookOnBTComplete           string
	HookOnError                string
	Hooks                      Hooks
}

// DefaultConfig returns sensible, high-performance defaults compatible with aria2c.
func DefaultConfig() Config {
	return Config{
		MaxConcurrent:    5,
		Dir:              ".",
		Split:            8,
		MaxConnPerServer: 8,
		MinSplitSize:     1 << 20, // 1 MiB
		FileAllocation:   "falloc",
		Continue:         true,
		AllowOverwrite:   false,
		AutoFileRename:   true,
		RemoveControl:    true,
		URISelector:      "adaptive",
		UserAgent:        "gdl/1.0 (aria2-compat)",
		MaxTries:         5,
		RetryWait:        0,
		Timeout:          60 * time.Second,
		ConnectTimeout:   30 * time.Second,
		CheckCertificate: true,
		UseHTTP2Batch:    false,
		AlwaysResume:                 true,
		SaveNotFound:                 true,
		AutoSaveInterval:             60 * time.Second,
		PieceLength:                  1 << 20,
		StreamPieceSelector:          "default",
		ReuseURI:                     true,
		HTTPWantDigest:               true,
		RealtimeChunkChecksum:        true,
		FTPPasv:                      true,
		FTPType:                      "binary",
		FTPReuseConnection:           true,
		FollowMetalink:               "true",
		MetalinkEnableUniqueProtocol: true,
		MaxDownloadResult:            1000,
		KeepUnfinishedDownloadResult: true,
		AsyncDNS:                     true,
		MaxMmapLimit:                 9223372036854775807,
		ProxyMethod:                  "get",
		RPCSaveUploadMetadata:        true,
		ListenPort:                   "6881-6999",
		BTMaxPeers:                   80,
		SeedRatio:                    0,
		EnableDHT:                    true,
		EnablePEX:                    true,
		EnableLPD:                    true,
		FollowTorrent:                true,
		BTHashCheckSeed:              true,
		BTMaxOpenFiles:               100,
		BTEnableHookAfterHashCheck:   true,
		BTMinCryptoLevel:             "plain",
		DHTListenPort:                "6881-6999",
		DHTMessageTimeout:            10 * time.Second,
		PeerIDPrefix:                 "-GD1200-",
		PeerAgent:                    "gdl 1.2",
	}
}

// Request describes a single download task (one file, optionally with multiple mirror URIs).
type Request struct {
	URIs             []string
	Dir              string
	Out              string
	Category         string
	PackageID        string
	PackageName      string
	Split            int
	MaxConnPerServer int
	MinSplitSize     int64
	FileAllocation   string
	Continue         *bool
	AllowOverwrite   *bool
	AutoFileRename   *bool
	RemoveControl    *bool
	Checksum         checksum.Spec
	DryRun           bool
	RemoteTime       *bool
	ConditionalGet   *bool
	AcceptGzip       *bool
	NoCache          *bool
	URISelector      string
	UserAgent        string
	Referer          string
	Headers          http.Header
	HTTPUser         string
	HTTPPasswd       string
	FTPUser          string
	FTPPasswd        string
	RateLimit        int64
	AllProxy         string
	MaxTries         int
	RetryWait        time.Duration
	Timeout          time.Duration
	LowestSpeedLimit int64
	MaxFileNotFound  int
	GID              string
	Paused           bool
	UseHTTP2         bool
	OnProgress       func(Progress)
	ProgressTick     time.Duration
	// BitTorrent per-request fields
	TorrentData            []byte
	SelectFile             string
	IndexOut               map[int]string
	SeedRatio              *float64
	SeedTime               *time.Duration
	BTMaxPeers             int
	ListenPort             string
	EnableDHT              *bool
	EnablePEX              *bool
	EnableLPD              *bool
	BTSequential           *bool
	UploadLimit            int64
	BTTracker              []string
	BTExcludeTracker       []string
	BTPrioritizePiece      string
	BTMetadataOnly         *bool
	BTSaveMetadata         *bool
	BTLoadSavedMetadata    *bool
	BTRemoveUnselectedFile *bool
	BTStopTimeout          time.Duration
	HashCheckOnly          *bool
	PauseMetadata          *bool
	CheckIntegrity         *bool
	OnBTSession            func(*bt.Session)
	OnBTMetadata           func([]byte)
	InitialUploaded        int64
	// OnBTComplete is invoked when a BitTorrent download finishes downloading
	// its payload (before seeding completes, if seeding is active).
	OnBTComplete func(*Result)
	// CustomRunner optionally overrides the default client.Do execution for a task
	// (used for transparent multi-track media downloads that download and remux as one entry).
	CustomRunner func(ctx context.Context, onProgress func(Progress)) (*Result, error) `json:"-"`
}

// Option mutates a Request.
type Option func(*Request)

// WithDir sets the output directory.
func WithDir(dir string) Option { return func(r *Request) { r.Dir = dir } }

// WithOutput sets the output filename.
func WithOutput(out string) Option { return func(r *Request) { r.Out = out } }

// WithCategory assigns a download category.
func WithCategory(category string) Option { return func(r *Request) { r.Category = category } }

// WithMirrors appends additional mirror URIs for the same file.
func WithMirrors(uris ...string) Option {
	return func(r *Request) { r.URIs = append(r.URIs, uris...) }
}

// WithSplit sets the number of parallel segments.
func WithSplit(n int) Option { return func(r *Request) { r.Split = n } }

// WithConnections sets the max connections per server (and raises Split if needed).
func WithConnections(n int) Option {
	return func(r *Request) {
		r.MaxConnPerServer = n
		if r.Split < n {
			r.Split = n
		}
	}
}

// WithMinSplitSize sets the minimum segment size in bytes.
func WithMinSplitSize(bytes int64) Option { return func(r *Request) { r.MinSplitSize = bytes } }

// WithFileAllocation sets file allocation mode ("none", "trunc", "falloc", "prealloc").
func WithFileAllocation(mode string) Option { return func(r *Request) { r.FileAllocation = mode } }

// WithContinue enables or disables resuming partial downloads.
func WithContinue(v bool) Option { return func(r *Request) { r.Continue = &v } }

// WithAllowOverwrite enables or disables overwriting existing files.
func WithAllowOverwrite(v bool) Option { return func(r *Request) { r.AllowOverwrite = &v } }

// WithAutoFileRename enables or disables auto-renaming on collision.
func WithAutoFileRename(v bool) Option { return func(r *Request) { r.AutoFileRename = &v } }

// WithChecksum sets an aria2c-style checksum string (e.g. "sha-256=<hex>").
func WithChecksum(spec string) Option {
	return func(r *Request) {
		if parsed, err := checksum.Parse(spec); err == nil {
			r.Checksum = parsed
		}
	}
}

// WithHeader adds an HTTP request header.
func WithHeader(key, value string) Option {
	return func(r *Request) {
		if r.Headers == nil {
			r.Headers = make(http.Header)
		}
		r.Headers.Add(key, value)
	}
}

// WithHeaders merges a map of HTTP headers.
func WithHeaders(h http.Header) Option {
	return func(r *Request) {
		if r.Headers == nil {
			r.Headers = make(http.Header)
		}
		for k, vals := range h {
			for _, v := range vals {
				r.Headers.Add(k, v)
			}
		}
	}
}

// WithUserAgent sets the User-Agent header.
func WithUserAgent(ua string) Option { return func(r *Request) { r.UserAgent = ua } }

// WithReferer sets the Referer header.
func WithReferer(ref string) Option { return func(r *Request) { r.Referer = ref } }

// WithBasicAuth sets HTTP basic authentication credentials.
func WithBasicAuth(user, pass string) Option {
	return func(r *Request) {
		r.HTTPUser = user
		r.HTTPPasswd = pass
	}
}

// WithRateLimit caps this download at bytesPerSec.
func WithRateLimit(bytesPerSec int64) Option { return func(r *Request) { r.RateLimit = bytesPerSec } }

// WithRetryPolicy configures max attempts and wait duration between retries.
func WithRetryPolicy(maxTries int, retryWait time.Duration) Option {
	return func(r *Request) {
		r.MaxTries = maxTries
		r.RetryWait = retryWait
	}
}

// WithTimeout sets the per-request response timeout.
func WithTimeout(d time.Duration) Option { return func(r *Request) { r.Timeout = d } }

// WithLowestSpeedLimit recycles connections slower than bytesPerSec.
func WithLowestSpeedLimit(bytesPerSec int64) Option {
	return func(r *Request) { r.LowestSpeedLimit = bytesPerSec }
}

// WithURISelector sets mirror selection strategy ("inorder", "feedback", "adaptive").
func WithURISelector(mode string) Option { return func(r *Request) { r.URISelector = mode } }

// WithRemoteTime preserves the server's Last-Modified timestamp on the downloaded file.
func WithRemoteTime(v bool) Option { return func(r *Request) { r.RemoteTime = &v } }

// WithConditionalGet sends If-Modified-Since when target file exists.
func WithConditionalGet(v bool) Option { return func(r *Request) { r.ConditionalGet = &v } }

// WithDryRun checks remote headers without writing the file.
func WithDryRun(v bool) Option { return func(r *Request) { r.DryRun = v } }

// WithProgressFunc registers a live progress callback.
func WithProgressFunc(fn func(Progress)) Option {
	return func(r *Request) { r.OnProgress = fn }
}

// WithHTTP2 prefers HTTP/2 multiplexing for this request.
func WithHTTP2(v bool) Option { return func(r *Request) { r.UseHTTP2 = v } }
