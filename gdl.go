package gdl

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/divyam234/gdl/engine"
	"github.com/divyam234/gdl/bt"
	"github.com/divyam234/gdl/protocol"
	"github.com/divyam234/gdl/ratelimit"
)

// Status represents a download task's lifecycle state (matching aria2c RPC states).
type Status string

const (
	StatusWaiting  Status = "waiting"
	StatusActive   Status = "active"
	StatusPaused   Status = "paused"
	StatusComplete Status = "complete"
	StatusError    Status = "error"
	StatusRemoved  Status = "removed"
)

// Client is a reusable, high-performance download client with pooled HTTP/1.1 & HTTP/2 transports.
type Client struct {
	cfg           Config
	globalLimiter *ratelimit.Limiter
	http1Client   *http.Client
	http2Client   *http.Client
	cookieJar     http.CookieJar
	netrc         *engine.Netrc
	mu            sync.RWMutex
	closed        bool
}

// NewClient constructs a configured Client ready for concurrent downloads.
func NewClient(cfg Config) (*Client, error) {
	if cfg.MaxConcurrent <= 0 {
		cfg.MaxConcurrent = 5
	}
	if cfg.Split <= 0 {
		cfg.Split = 8
	}
	if cfg.MaxConnPerServer <= 0 {
		cfg.MaxConnPerServer = cfg.Split
	}
	if cfg.MinSplitSize <= 0 {
		cfg.MinSplitSize = 1 << 20
	}
	if cfg.Timeout <= 0 {
		cfg.Timeout = 60 * time.Second
	}
	if cfg.ConnectTimeout <= 0 {
		cfg.ConnectTimeout = 30 * time.Second
	}
	if cfg.UserAgent == "" {
		cfg.UserAgent = "gdl/1.0 (aria2-compat)"
	}

	jar, err := engine.LoadCookiesFile(cfg.LoadCookiesPath)
	if err != nil {
		return nil, fmt.Errorf("load cookies: %w", err)
	}

	var netrc *engine.Netrc
	if !cfg.NoNetrc {
		netrc, _ = engine.LoadNetrc(cfg.NetrcPath)
	}

	http1Client, http2Client, err := buildHTTPClients(cfg, jar)
	if err != nil {
		return nil, err
	}

	return &Client{
		cfg:           cfg,
		globalLimiter: ratelimit.New(cfg.GlobalRateLimit),
		http1Client:   http1Client,
		http2Client:   http2Client,
		cookieJar:     jar,
		netrc:         netrc,
	}, nil
}

func makeTransportConfig(cfg Config) engine.TransportConfig {
	return engine.TransportConfig{
		ConnectTimeout:       cfg.ConnectTimeout,
		Timeout:              cfg.Timeout,
		DisableIPv6:          cfg.DisableIPv6,
		Interface:            cfg.Interface,
		CheckCertificate:     cfg.CheckCertificate,
		CACertPath:           cfg.CACertPath,
		ClientCertPath:       cfg.ClientCertPath,
		ClientKeyPath:        cfg.ClientKeyPath,
		AllProxy:             cfg.AllProxy,
		AllProxyUser:         cfg.AllProxyUser,
		AllProxyPasswd:       cfg.AllProxyPasswd,
		HTTPProxy:            cfg.HTTPProxy,
		HTTPProxyUser:        cfg.HTTPProxyUser,
		HTTPProxyPasswd:      cfg.HTTPProxyPasswd,
		HTTPSProxy:           cfg.HTTPSProxy,
		HTTPSProxyUser:       cfg.HTTPSProxyUser,
		HTTPSProxyPasswd:     cfg.HTTPSProxyPasswd,
		NoProxy:              cfg.NoProxy,
		MinTLSVersion:        cfg.MinTLSVersion,
		DisableKeepAlive:     cfg.DisableKeepAlive,
		MaxConnsPerHost:      max(cfg.MaxConnPerServer*cfg.MaxConcurrent, 64),
		RecvBufSize:          cfg.SocketRecvBufSize,
		DSCP:                 cfg.DSCP,
		MultipleInterface:    cfg.MultipleInterface,
		AsyncDNS:             cfg.AsyncDNS,
		AsyncDNSServer:       cfg.AsyncDNSServer,
		EnableAsyncDNS6:      cfg.EnableAsyncDNS6,
		ProxyMethod:          cfg.ProxyMethod,
		EnableHTTPPipelining: cfg.EnableHTTPPipelining,
	}
}

func buildHTTPClients(cfg Config, jar http.CookieJar) (http1Client, http2Client *http.Client, err error) {
	trCfg := makeTransportConfig(cfg)
	tr1Cfg := trCfg
	tr1Cfg.ForceHTTP1 = true
	tr1, err := engine.BuildTransport(tr1Cfg)
	if err != nil {
		return nil, nil, err
	}
	http1Client = &http.Client{Transport: tr1, Jar: jar}

	if cfg.UseHTTP2Batch {
		tr2Cfg := trCfg
		tr2Cfg.ForceHTTP1 = false
		tr2, err := engine.BuildTransport(tr2Cfg)
		if err != nil {
			tr1.CloseIdleConnections()
			return nil, nil, err
		}
		http2Client = &http.Client{Transport: tr2, Jar: jar}
	}
	return http1Client, http2Client, nil
}

// Download is a convenience one-liner that downloads rawURL to destPath (or directory if destPath is empty).
func Download(ctx context.Context, rawURL, destPath string, opts ...Option) (*Result, error) {
	c, err := NewClient(DefaultConfig())
	if err != nil {
		return nil, err
	}
	defer c.Close()

	req := Request{URIs: []string{rawURL}}
	if destPath != "" {
		req.Dir = filepath.Dir(destPath)
		req.Out = filepath.Base(destPath)
	}
	for _, opt := range opts {
		opt(&req)
	}
	return c.Do(ctx, req)
}

// DownloadMirrors downloads a single file from multiple mirror URIs to destPath.
func DownloadMirrors(ctx context.Context, uris []string, destPath string, opts ...Option) (*Result, error) {
	c, err := NewClient(DefaultConfig())
	if err != nil {
		return nil, err
	}
	defer c.Close()

	req := Request{URIs: append([]string(nil), uris...)}
	if destPath != "" {
		req.Dir = filepath.Dir(destPath)
		req.Out = filepath.Base(destPath)
	}
	for _, opt := range opts {
		opt(&req)
	}
	return c.Do(ctx, req)
}

// SetGlobalRateLimit dynamically updates the client-wide download speed cap (bytes/sec, 0 = unlimited).
func (c *Client) SetGlobalRateLimit(bytesPerSec int64) {
	c.mu.Lock()
	c.cfg.GlobalRateLimit = bytesPerSec
	c.mu.Unlock()
	c.globalLimiter.SetLimit(bytesPerSec)
}

// ConfigSnapshot returns a copy of the client's current Config.
func (c *Client) ConfigSnapshot() Config {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.cfg
}

// UpdateConfig atomically updates the client's Config under the write lock,
// rebuilding pooled HTTP transports if proxy, timeout, or concurrency settings changed.
func (c *Client) UpdateConfig(fn func(*Config)) {
	c.mu.Lock()
	before := c.cfg
	fn(&c.cfg)
	after := c.cfg
	limit := after.GlobalRateLimit
	jar := c.cookieJar
	needRebuild := before.AllProxy != after.AllProxy ||
		before.HTTPProxy != after.HTTPProxy ||
		before.HTTPSProxy != after.HTTPSProxy ||
		before.NoProxy != after.NoProxy ||
		before.ConnectTimeout != after.ConnectTimeout ||
		before.Timeout != after.Timeout ||
		before.MaxConnPerServer != after.MaxConnPerServer ||
		before.MaxConcurrent != after.MaxConcurrent
	var old1, old2 *http.Client
	if needRebuild {
		if h1, h2, err := buildHTTPClients(after, jar); err == nil {
			old1, old2 = c.http1Client, c.http2Client
			c.http1Client, c.http2Client = h1, h2
		}
	}
	c.mu.Unlock()
	c.globalLimiter.SetLimit(limit)
	if old1 != nil {
		if tr, ok := old1.Transport.(*http.Transport); ok {
			tr.CloseIdleConnections()
		}
	}
	if old2 != nil {
		if tr, ok := old2.Transport.(*http.Transport); ok {
			tr.CloseIdleConnections()
		}
	}
}

// Do executes a single Request synchronously using the appropriate protocol handler.
func (c *Client) Do(ctx context.Context, req Request) (*Result, error) {
	if len(req.TorrentData) > 0 {
		return c.doBitTorrent(ctx, req)
	}
	if len(req.URIs) == 0 {
		return nil, errors.New("gdl: no URIs specified")
	}

	first := strings.ToLower(strings.TrimSpace(req.URIs[0]))
	c.mu.RLock()
	followTorrent := c.cfg.FollowTorrent
	followMetalink := c.cfg.FollowMetalink
	c.mu.RUnlock()

	if bt.IsTorrentSource(req.URIs[0]) {
		isRemoteTorrent := strings.HasPrefix(first, "http://") || strings.HasPrefix(first, "https://")
		if !isRemoteTorrent || followTorrent {
			return c.doBitTorrent(ctx, req)
		}
	}
	if (strings.HasPrefix(first, "http://") || strings.HasPrefix(first, "https://")) &&
		(strings.HasSuffix(first, ".metalink") || strings.HasSuffix(first, ".meta4")) &&
		strings.ToLower(followMetalink) != "false" {
		return c.doRemoteMetalink(ctx, req)
	}
	switch {
	case strings.HasPrefix(first, "ftp://"):
		return c.doFTP(ctx, req)
	case strings.HasPrefix(first, "sftp://"):
		return c.doSFTP(ctx, req)
	default:
		return c.doHTTP(ctx, req)
	}
}

func (c *Client) doRemoteMetalink(ctx context.Context, req Request) (*Result, error) {
	c.mu.RLock()
	cfg := c.cfg
	c.mu.RUnlock()
	rawURI := strings.TrimSpace(req.URIs[0])
	hreq, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURI, nil)
	if err != nil {
		return nil, err
	}
	if ua := coalesceStr(req.UserAgent, cfg.UserAgent); ua != "" {
		hreq.Header.Set("User-Agent", ua)
	}
	resp, err := c.http1Client.Do(hreq)
	if err != nil {
		return nil, fmt.Errorf("gdl: fetch metalink %s: %w", rawURI, err)
	}
	xmlBytes, derr := io.ReadAll(io.LimitReader(resp.Body, 16*1024*1024))
	resp.Body.Close()
	if derr != nil {
		return nil, derr
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("gdl: fetch metalink %s: HTTP %d", rawURI, resp.StatusCode)
	}
	if strings.ToLower(cfg.FollowMetalink) != "mem" {
		dir := engine.ExpandPath(coalesceStr(req.Dir, cfg.Dir))
		base := engine.FilenameFromURL(rawURI)
		if base == "" || base == "index.html" {
			base = "download.metalink"
		}
		_ = os.MkdirAll(dir, 0o755)
		_ = os.WriteFile(filepath.Join(dir, base), xmlBytes, 0o644)
	}
	entries, err := protocol.ParseMetalinkWithOptions(xmlBytes, protocol.MetalinkFilter{
		PreferredProtocol:    cfg.MetalinkPreferredProtocol,
		Location:             cfg.MetalinkLocation,
		Language:             cfg.MetalinkLanguage,
		OS:                   cfg.MetalinkOS,
		Version:              cfg.MetalinkVersion,
		UniqueProtocol:       cfg.MetalinkEnableUniqueProtocol,
		BaseURI:              coalesceStr(cfg.MetalinkBaseURI, rawURI),
	})
	if err != nil {
		return nil, err
	}
	if len(entries) == 0 {
		return nil, errors.New("gdl: metalink contains no matching entries")
	}
	sub := req
	sub.URIs = entries[0].URIs
	if sub.Out == "" {
		sub.Out = entries[0].Filename
	}
	if sub.Checksum.Algorithm == "" && entries[0].Checksum.Algorithm != "" {
		sub.Checksum = entries[0].Checksum
	}
	return c.doHTTP(ctx, sub)
}

func (c *Client) doBitTorrent(ctx context.Context, req Request) (*Result, error) {
	c.mu.RLock()
	cfg := c.cfg
	http1 := c.http1Client
	c.mu.RUnlock()

	seedRatio := cfg.SeedRatio
	if req.SeedRatio != nil {
		seedRatio = *req.SeedRatio
	}
	seedTime := cfg.SeedTime
	if req.SeedTime != nil {
		seedTime = *req.SeedTime
	}
	maxUpload := req.UploadLimit
	if maxUpload <= 0 {
		maxUpload = cfg.GlobalUploadLimit
	}
	maxDownload := coalesceInt64(req.RateLimit, cfg.DefaultRateLimit)
	if maxDownload <= 0 {
		maxDownload = cfg.GlobalRateLimit
	}

	start := time.Now()
	hashCheckSeed := cfg.BTHashCheckSeed
	extraTrackers := append([]string(nil), cfg.BTTracker...)
	extraTrackers = append(extraTrackers, req.BTTracker...)
	excludeTrackers := append([]string(nil), cfg.BTExcludeTracker...)
	excludeTrackers = append(excludeTrackers, req.BTExcludeTracker...)

	btCfg := bt.Config{
		Dir:                      engine.ExpandPath(coalesceStr(req.Dir, cfg.Dir)),
		Out:                      engine.ExpandPath(req.Out),
		AllocMode:                coalesceStr(req.FileAllocation, cfg.FileAllocation),
		SelectFile:               req.SelectFile,
		IndexOut:                 req.IndexOut,
		SeedRatio:                seedRatio,
		SeedTime:                 seedTime,
		MaxPeers:                 coalesceInt(req.BTMaxPeers, cfg.BTMaxPeers),
		ListenPort:               coalesceStr(req.ListenPort, cfg.ListenPort),
		EnableDHT:                coalesceBool(req.EnableDHT, cfg.EnableDHT),
		EnableDHT6:               cfg.EnableDHT6,
		EnablePEX:                coalesceBool(req.EnablePEX, cfg.EnablePEX),
		EnableLPD:                coalesceBool(req.EnableLPD, cfg.EnableLPD),
		Sequential:               coalesceBool(req.BTSequential, cfg.BTSequential),
		MaxDownloadSpeed:         maxDownload,
		MaxUploadSpeed:           maxUpload,
		InitialUploaded:          req.InitialUploaded,
		HTTPClient:               http1,
		ExtraTrackers:            extraTrackers,
		ExcludeTrackers:          excludeTrackers,
		TrackerConnectTimeout:    cfg.BTTrackerConnectTimeout,
		TrackerTimeout:           cfg.BTTrackerTimeout,
		TrackerInterval:          cfg.BTTrackerInterval,
		MetadataOnly:             coalesceBool(req.BTMetadataOnly, cfg.BTMetadataOnly),
		SaveMetadata:             coalesceBool(req.BTSaveMetadata, cfg.BTSaveMetadata),
		LoadSavedMetadata:        coalesceBool(req.BTLoadSavedMetadata, cfg.BTLoadSavedMetadata),
		HashCheckSeed:            &hashCheckSeed,
		SeedUnverified:           cfg.BTSeedUnverified,
		RemoveUnselectedFile:     coalesceBool(req.BTRemoveUnselectedFile, cfg.BTRemoveUnselectedFile),
		PrioritizePiece:          coalesceStr(req.BTPrioritizePiece, cfg.BTPrioritizePiece),
		StopTimeout:              coalesceDur(req.BTStopTimeout, cfg.BTStopTimeout),
		MaxOpenFiles:             cfg.BTMaxOpenFiles,
		RequestPeerSpeedLimit:    cfg.BTRequestPeerSpeedLimit,
		ExternalIP:               cfg.BTExternalIP,
		LPDInterface:             cfg.BTLPDInterface,
		EnableHookAfterHashCheck: cfg.BTEnableHookAfterHashCheck,
		ForceEncryption:          cfg.BTForceEncryption,
		RequireCrypto:            cfg.BTRequireCrypto,
		MinCryptoLevel:           cfg.BTMinCryptoLevel,
		DHTEntryPoint:            cfg.DHTEntryPoint,
		DHTEntryPoint6:           cfg.DHTEntryPoint6,
		DHTFilePath:              cfg.DHTFilePath,
		DHTFilePath6:             cfg.DHTFilePath6,
		DHTListenPort:            cfg.DHTListenPort,
		DHTListenAddr6:           cfg.DHTListenAddr6,
		DHTMessageTimeout:        cfg.DHTMessageTimeout,
		PeerIDPrefix:             cfg.PeerIDPrefix,
		PeerAgent:                cfg.PeerAgent,
		HashCheckOnly:            coalesceBool(req.HashCheckOnly, cfg.HashCheckOnly),
		PauseMetadata:            coalesceBool(req.PauseMetadata, cfg.PauseMetadata),
		OnMetadata:               req.OnBTMetadata,
	}
	if req.OnBTComplete != nil {
		btCfg.OnDownloadComplete = func(r *bt.Result) {
			var avg float64
			if r.Duration > 0 {
				avg = float64(r.Downloaded) / r.Duration.Seconds()
			}
			req.OnBTComplete(&Result{
				OutPath:      r.Path,
				TotalBytes:   r.Total,
				Downloaded:   r.Downloaded,
				Duration:     r.Duration,
				AverageSpeed: avg,
				UploadBytes:  r.Uploaded,
				InfoHash:     r.InfoHash,
			})
		}
	}
	if req.OnProgress != nil {
		btCfg.OnProgress = func(snap bt.Snapshot) {
			var eta time.Duration
			if snap.DownloadSpeed > 0 && snap.Total > snap.Completed {
				eta = time.Duration(float64(snap.Total-snap.Completed)/float64(snap.DownloadSpeed)) * time.Second
			}
			fname := snap.Name
			if snap.MetadataReady && snap.PrimaryPath != "" {
				fname = snap.PrimaryPath
			}
			req.OnProgress(Progress{
				CompletedBytes: snap.Completed,
				TotalBytes:     snap.Total,
				Speed:          float64(snap.DownloadSpeed),
				ActiveConns:    snap.NumPeers,
				Elapsed:        time.Since(start),
				ETA:            eta,
				Filename:       fname,
				UploadBytes:    snap.Uploaded,
				UploadSpeed:    float64(snap.UploadSpeed),
				InfoHash:       snap.InfoHash,
				NumSeeders:     snap.NumSeeders,
				Seeder:         snap.Seeder,
				Bitfield:       snap.Bitfield,
				NumPieces:      snap.NumPieces,
				PieceLength:    snap.PieceLength,
			})
		}
	}

	var (
		sess *bt.Session
		err  error
	)
	switch {
	case len(req.TorrentData) > 0:
		meta, perr := bt.ParseMetainfo(req.TorrentData)
		if perr != nil {
			return nil, perr
		}
		if len(req.URIs) > 0 && bt.IsMagnet(req.URIs[0]) {
			if mag, merr := bt.ParseMagnet(req.URIs[0]); merr == nil && mag.InfoHash == meta.InfoHash {
				if len(mag.Peers) > 0 {
					btCfg.InitialPeers = append(append([]string(nil), btCfg.InitialPeers...), mag.Peers...)
				}
				if len(mag.Trackers) > 0 {
					merged := append([]string(nil), btCfg.ExtraTrackers...)
					btCfg.ExtraTrackers = append(merged, mag.Trackers...)
				}
				for _, ws := range mag.WebSeeds {
					exists := false
					for _, cur := range meta.URLList {
						if cur == ws {
							exists = true
							break
						}
					}
					if !exists {
						meta.URLList = append(meta.URLList, ws)
					}
				}
			}
		}
		sess, err = bt.NewSessionFromMetainfo(meta, btCfg)
	case len(req.URIs) > 0 && bt.IsMagnet(req.URIs[0]):
		mag, perr := bt.ParseMagnet(req.URIs[0])
		if perr != nil {
			return nil, perr
		}
		sess, err = bt.NewSessionFromMagnet(mag, btCfg)
	case len(req.URIs) > 0:
		rawURI := strings.TrimSpace(req.URIs[0])
		var torrentBytes []byte
		if strings.HasPrefix(strings.ToLower(rawURI), "http://") || strings.HasPrefix(strings.ToLower(rawURI), "https://") {
			hreq, rerr := http.NewRequestWithContext(ctx, http.MethodGet, rawURI, nil)
			if rerr != nil {
				return nil, rerr
			}
			if ua := coalesceStr(req.UserAgent, cfg.UserAgent); ua != "" {
				hreq.Header.Set("User-Agent", ua)
			}
			resp, derr := c.http1Client.Do(hreq)
			if derr != nil {
				return nil, fmt.Errorf("gdl: fetch torrent %s: %w", rawURI, derr)
			}
			torrentBytes, derr = io.ReadAll(io.LimitReader(resp.Body, 32*1024*1024))
			resp.Body.Close()
			if derr != nil {
				return nil, derr
			}
			if resp.StatusCode < 200 || resp.StatusCode >= 300 {
				return nil, fmt.Errorf("gdl: fetch torrent %s: HTTP %d", rawURI, resp.StatusCode)
			}
		} else {
			torrentBytes, err = os.ReadFile(rawURI)
			if err != nil {
				return nil, fmt.Errorf("gdl: read torrent file %s: %w", rawURI, err)
			}
		}
		meta, perr := bt.ParseMetainfo(torrentBytes)
		if perr != nil {
			return nil, perr
		}
		sess, err = bt.NewSessionFromMetainfo(meta, btCfg)
	default:
		return nil, errors.New("gdl: no torrent source specified")
	}
	if err != nil {
		return nil, err
	}
	if req.OnBTSession != nil {
		req.OnBTSession(sess)
	}
	res, err := sess.Run(ctx)
	if err != nil {
		return nil, err
	}
	var avg float64
	if res.Duration > 0 {
		avg = float64(res.Downloaded) / res.Duration.Seconds()
	}
	return &Result{
		OutPath:      res.Path,
		TotalBytes:   res.Total,
		Downloaded:   res.Downloaded,
		Duration:     res.Duration,
		AverageSpeed: avg,
		UploadBytes:  res.Uploaded,
		InfoHash:     res.InfoHash,
	}, nil
}

func (c *Client) doHTTP(ctx context.Context, req Request) (*Result, error) {
	c.mu.RLock()
	cfg := c.cfg
	http1 := c.http1Client
	http2 := c.http2Client
	c.mu.RUnlock()

	if req.AllProxy != "" && req.AllProxy != cfg.AllProxy {
		trCfg := makeTransportConfig(cfg)
		trCfg.AllProxy = req.AllProxy
		tr1Cfg := trCfg
		tr1Cfg.ForceHTTP1 = true
		if tr1, err := engine.BuildTransport(tr1Cfg); err == nil {
			defer tr1.CloseIdleConnections()
			http1 = &http.Client{Transport: tr1, Jar: c.cookieJar}
		}
		if http2 != nil {
			tr2Cfg := trCfg
			tr2Cfg.ForceHTTP1 = false
			if tr2, err := engine.BuildTransport(tr2Cfg); err == nil {
				defer tr2.CloseIdleConnections()
				http2 = &http.Client{Transport: tr2, Jar: c.cookieJar}
			}
		}
	}

	jcfg := engine.JobConfig{
		URIs:            req.URIs,
		Dir:             coalesceStr(req.Dir, cfg.Dir),
		Out:             req.Out,
		Split:           coalesceInt(req.Split, cfg.Split),
		MaxConnPerServ:  coalesceInt(req.MaxConnPerServer, cfg.MaxConnPerServer),
		MinSplitSize:    coalesceInt64(req.MinSplitSize, cfg.MinSplitSize),
		FileAllocation:  coalesceStr(req.FileAllocation, cfg.FileAllocation),
		Continue:        coalesceBool(req.Continue, cfg.Continue),
		AllowOverwrite:  coalesceBool(req.AllowOverwrite, cfg.AllowOverwrite),
		AutoFileRename:  coalesceBool(req.AutoFileRename, cfg.AutoFileRename),
		RemoveControl:   coalesceBool(req.RemoveControl, cfg.RemoveControl),
		Checksum:        req.Checksum,
		DryRun:          req.DryRun,
		RemoteTime:      coalesceBool(req.RemoteTime, cfg.RemoteTime),
		ConditionalGet:  coalesceBool(req.ConditionalGet, cfg.ConditionalGet),
		AcceptGzip:      coalesceBool(req.AcceptGzip, cfg.AcceptGzip),
		NoCache:         coalesceBool(req.NoCache, cfg.NoCache),
		URISelector:     coalesceStr(req.URISelector, cfg.URISelector),
		UserAgent:       coalesceStr(req.UserAgent, cfg.UserAgent),
		Referer:         coalesceStr(req.Referer, cfg.Referer),
		Headers:         mergeHeaders(cfg.Headers, req.Headers),
		HTTPUser:        coalesceStr(req.HTTPUser, cfg.HTTPUser),
		HTTPPasswd:      coalesceStr(req.HTTPPasswd, cfg.HTTPPasswd),
		MaxTries:        coalesceInt(req.MaxTries, cfg.MaxTries),
		RetryWait:       coalesceDur(req.RetryWait, cfg.RetryWait),
		Timeout:         coalesceDur(req.Timeout, cfg.Timeout),
		LowestSpeed:     coalesceInt64(req.LowestSpeedLimit, cfg.LowestSpeedLimit),
		MaxFileNotFound:       coalesceInt(req.MaxFileNotFound, cfg.MaxFileNotFound),
		NoFileAllocationLimit: cfg.NoFileAllocationLimit,
		RetryOn400:            cfg.RetryOn400,
		RetryOn403:            cfg.RetryOn403,
		RetryOn406:            cfg.RetryOn406,
		RetryOnUnknown:        cfg.RetryOnUnknown,
		UseHead:                cfg.UseHead,
		AlwaysResume:           &cfg.AlwaysResume,
		MaxResumeFailureTries:  cfg.MaxResumeFailureTries,
		AutoSaveInterval:       cfg.AutoSaveInterval,
		DiskCache:              cfg.DiskCache,
		PieceLength:            cfg.PieceLength,
		AllowPieceLengthChange: cfg.AllowPieceLengthChange,
		StreamPieceSelector:    cfg.StreamPieceSelector,
		HTTPAuthChallenge:      cfg.HTTPAuthChallenge,
		HTTPWantDigest:         cfg.HTTPWantDigest,
		ReuseURI:               &cfg.ReuseURI,
		RealtimeChunkChecksum:  &cfg.RealtimeChunkChecksum,
		ContentDispUTF8:        cfg.ContentDispUTF8,
		ServerStatIf:           cfg.ServerStatIf,
		ServerStatOf:           cfg.ServerStatOf,
		ServerStatTimeout:      cfg.ServerStatTimeout,
		EnableMmap:             cfg.EnableMmap,
		MaxMmapLimit:           cfg.MaxMmapLimit,
		GlobalLimiter:          c.globalLimiter,
		CookieJar:              c.cookieJar,
		Netrc:                  c.netrc,
		HTTP1Client:            http1,
		HTTP2Client:            http2,
		UseHTTP2:               req.UseHTTP2 || cfg.UseHTTP2Batch,
		OnProgress:             req.OnProgress,
		ProgressTick:           req.ProgressTick,
	}
	if effLimit := coalesceInt64(req.RateLimit, cfg.DefaultRateLimit); effLimit > 0 {
		jcfg.JobLimiter = ratelimit.New(effLimit)
	}
	res, err := engine.Execute(ctx, jcfg)
	if err == nil && cfg.SaveCookiesPath != "" {
		_ = engine.SaveCookiesFile(cfg.SaveCookiesPath, c.cookieJar, req.URIs)
	}
	return res, err
}

func (c *Client) doFTP(ctx context.Context, req Request) (*Result, error) {
	c.mu.RLock()
	cfg := c.cfg
	c.mu.RUnlock()

	start := time.Now()
	dir := engine.ExpandPath(coalesceStr(req.Dir, cfg.Dir))
	out := engine.ExpandPath(req.Out)
	if out == "" {
		out = engine.FilenameFromURL(req.URIs[0])
	}
	outPath := engine.ResolveOutputPath(dir, out)
	cont := coalesceBool(req.Continue, cfg.Continue)
	if !cont {
		var collErr error
		outPath, collErr = engine.ResolveCollisions(outPath, coalesceBool(req.AllowOverwrite, cfg.AllowOverwrite), coalesceBool(req.AutoFileRename, cfg.AutoFileRename))
		if collErr != nil {
			return nil, collErr
		}
	}
	var jobLim *ratelimit.Limiter
	if req.RateLimit > 0 {
		jobLim = ratelimit.New(req.RateLimit)
	}
	var onProg func(completed, total int64, speed float64)
	if req.OnProgress != nil {
		base := filepath.Base(outPath)
		onProg = func(completed, total int64, speed float64) {
			var eta time.Duration
			if speed > 0 && total > completed {
				eta = time.Duration(float64(total-completed)/speed) * time.Second
			}
			req.OnProgress(Progress{
				CompletedBytes: completed,
				TotalBytes:     total,
				Speed:          speed,
				ActiveConns:    1,
				Elapsed:        time.Since(start),
				ETA:            eta,
				Filename:       base,
			})
		}
	}
	n, err := protocol.DownloadFTP(ctx, protocol.FTPConfig{
		URI:           req.URIs[0],
		OutPath:       outPath,
		User:          coalesceStr(req.FTPUser, cfg.FTPUser),
		Password:      coalesceStr(req.FTPPasswd, cfg.FTPPasswd),
		Timeout:       coalesceDur(req.Timeout, cfg.Timeout),
		Continue:      cont,
		Checksum:      req.Checksum,
		Passive:       &cfg.FTPPasv,
		Type:          cfg.FTPType,
		ReuseConn:     cfg.FTPReuseConnection,
		Proxy:         cfg.FTPProxy,
		ProxyUser:     cfg.FTPProxyUser,
		ProxyPasswd:   cfg.FTPProxyPasswd,
		GlobalLimiter: c.globalLimiter,
		JobLimiter:    jobLim,
		OnProgress:    onProg,
	})
	if err != nil {
		return nil, err
	}
	dur := time.Since(start)
	return &Result{
		OutPath:      outPath,
		TotalBytes:   n,
		Downloaded:   n,
		Duration:     dur,
		AverageSpeed: float64(n) / max(dur.Seconds(), 1e-6),
	}, nil
}

func (c *Client) doSFTP(ctx context.Context, req Request) (*Result, error) {
	c.mu.RLock()
	cfg := c.cfg
	c.mu.RUnlock()

	start := time.Now()
	dir := engine.ExpandPath(coalesceStr(req.Dir, cfg.Dir))
	out := engine.ExpandPath(req.Out)
	if out == "" {
		out = engine.FilenameFromURL(req.URIs[0])
	}
	outPath := engine.ResolveOutputPath(dir, out)
	cont := coalesceBool(req.Continue, cfg.Continue)
	if !cont {
		var collErr error
		outPath, collErr = engine.ResolveCollisions(outPath, coalesceBool(req.AllowOverwrite, cfg.AllowOverwrite), coalesceBool(req.AutoFileRename, cfg.AutoFileRename))
		if collErr != nil {
			return nil, collErr
		}
	}
	var jobLim *ratelimit.Limiter
	if req.RateLimit > 0 {
		jobLim = ratelimit.New(req.RateLimit)
	}
	var onProg func(completed, total int64, speed float64)
	if req.OnProgress != nil {
		base := filepath.Base(outPath)
		onProg = func(completed, total int64, speed float64) {
			var eta time.Duration
			if speed > 0 && total > completed {
				eta = time.Duration(float64(total-completed)/speed) * time.Second
			}
			req.OnProgress(Progress{
				CompletedBytes: completed,
				TotalBytes:     total,
				Speed:          speed,
				ActiveConns:    1,
				Elapsed:        time.Since(start),
				ETA:            eta,
				Filename:       base,
			})
		}
	}
	n, err := protocol.DownloadSFTP(ctx, protocol.SFTPConfig{
		URI:           req.URIs[0],
		OutPath:       outPath,
		User:          coalesceStr(req.HTTPUser, cfg.HTTPUser),
		Password:      coalesceStr(req.HTTPPasswd, cfg.HTTPPasswd),
		PrivateKey:    engine.ExpandPath(cfg.ClientKeyPath),
		HostKeyMD:     cfg.SSHHostKeyMD,
		Timeout:       coalesceDur(req.Timeout, cfg.Timeout),
		Continue:      cont,
		Checksum:      req.Checksum,
		GlobalLimiter: c.globalLimiter,
		JobLimiter:    jobLim,
		OnProgress:    onProg,
	})
	if err != nil {
		return nil, err
	}
	dur := time.Since(start)
	return &Result{
		OutPath:      outPath,
		TotalBytes:   n,
		Downloaded:   n,
		Duration:     dur,
		AverageSpeed: float64(n) / max(dur.Seconds(), 1e-6),
	}, nil
}

// Stream provides direct streaming access to a remote HTTP/HTTPS resource.
type Stream struct {
	io.ReadCloser
	ContentLength int64
	ContentType   string
	StatusCode    int
	Header        http.Header
}

// OpenStream opens a direct streaming reader for rawURL with client headers, auth, cookies, and proxy.
func (c *Client) OpenStream(ctx context.Context, rawURL string, opts ...Option) (*Stream, error) {
	reqOpt := Request{URIs: []string{rawURL}}
	for _, opt := range opts {
		opt(&reqOpt)
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, err
	}
	httpReq.Header.Set("User-Agent", coalesceStr(reqOpt.UserAgent, c.cfg.UserAgent))
	for k, vals := range mergeHeaders(c.cfg.Headers, reqOpt.Headers) {
		for _, v := range vals {
			httpReq.Header.Add(k, v)
		}
	}
	if u := coalesceStr(reqOpt.HTTPUser, c.cfg.HTTPUser); u != "" {
		httpReq.SetBasicAuth(u, coalesceStr(reqOpt.HTTPPasswd, c.cfg.HTTPPasswd))
	}
	hc := c.http2Client
	if hc == nil {
		hc = c.http1Client
	}
	resp, err := hc.Do(httpReq)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		resp.Body.Close()
		return nil, &engine.HTTPStatusError{StatusCode: resp.StatusCode, URI: rawURL}
	}
	return &Stream{
		ReadCloser:    resp.Body,
		ContentLength: resp.ContentLength,
		ContentType:   resp.Header.Get("Content-Type"),
		StatusCode:    resp.StatusCode,
		Header:        resp.Header,
	}, nil
}

// Close releases idle network connections.
func (c *Client) Close() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return
	}
	c.closed = true
	if tr, ok := c.http1Client.Transport.(*http.Transport); ok {
		tr.CloseIdleConnections()
	}
	if c.http2Client != nil {
		if tr, ok := c.http2Client.Transport.(*http.Transport); ok {
			tr.CloseIdleConnections()
		}
	}
}

func newGID() string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

func coalesceStr(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

func coalesceInt(a, b int) int {
	if a > 0 {
		return a
	}
	return b
}

func coalesceInt64(a, b int64) int64 {
	if a > 0 {
		return a
	}
	return b
}

func coalesceDur(a, b time.Duration) time.Duration {
	if a > 0 {
		return a
	}
	return b
}

func coalesceBool(a *bool, def bool) bool {
	if a != nil {
		return *a
	}
	return def
}

func mergeHeaders(base, over http.Header) http.Header {
	if len(base) == 0 && len(over) == 0 {
		return nil
	}
	out := make(http.Header, len(base)+len(over))
	for k, vals := range base {
		out[k] = append([]string(nil), vals...)
	}
	for k, vals := range over {
		out[k] = append([]string(nil), vals...)
	}
	return out
}

// unused import guard for atomic if needed in sibling file
var _ = atomic.Int64{}
