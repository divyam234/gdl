package engine

import (
	"compress/gzip"
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/divyam234/gdl/checksum"
	"github.com/divyam234/gdl/ratelimit"
	"github.com/divyam234/gdl/state"
)

// ErrNotModified is returned when conditional-get receives HTTP 304.
var ErrNotModified = errors.New("not modified")

// ErrTorrentUnsupported is returned when a torrent/magnet input is rejected.
var ErrTorrentUnsupported = errors.New("BitTorrent/magnet downloads are not supported by gdl")

var errRangeIgnored = errors.New("server ignored nonzero byte range")

// Pool of 256 KiB I/O buffers for coalesced pwrite64 calls, minimal syscall/CPU overhead, and low RSS.
var ioBufPool = sync.Pool{
	New: func() any {
		b := make([]byte, 256<<10)
		return &b
	},
}

// ProgressSnapshot is a point-in-time view of a download's progress.
type ProgressSnapshot struct {
	CompletedBytes int64
	TotalBytes     int64
	Speed          float64 // instantaneous / EWMA bytes per sec
	ActiveConns    int
	Elapsed        time.Duration
	ETA            time.Duration
	Filename       string
	UploadBytes    int64
	UploadSpeed    float64
	InfoHash       string
	NumSeeders     int
	Seeder         bool
	Bitfield       string
	NumPieces      int
	PieceLength    int64
}

// JobConfig holds all parameters for executing a single download job.
type JobConfig struct {
	URIs                   []string
	Dir                    string
	Out                    string
	Split                  int
	MaxConnPerServ         int
	MinSplitSize           int64
	FileAllocation         string // none, trunc, falloc, prealloc
	Continue               bool
	AllowOverwrite         bool
	AutoFileRename         bool
	RemoveControl          bool
	CheckIntegrity         bool
	Checksum               checksum.Spec
	DryRun                 bool
	RemoteTime             bool
	ConditionalGet         bool
	AcceptGzip             bool
	NoCache                bool
	ContentDispUTF8        bool
	URISelector            string // inorder, feedback, adaptive
	UserAgent              string
	Referer                string
	Headers                http.Header
	HTTPUser               string
	HTTPPasswd             string
	MaxTries               int
	RetryWait              time.Duration
	Timeout                time.Duration
	LowestSpeed            int64 // bytes/sec minimum before recycling connection
	MaxFileNotFound        int
	NoFileAllocationLimit  int64
	RetryOn400             bool
	RetryOn403             bool
	RetryOn406             bool
	RetryOnUnknown         bool
	UseHead                bool
	AlwaysResume           *bool
	MaxResumeFailureTries  int
	AutoSaveInterval       time.Duration
	DiskCache              int64
	PieceLength            int64
	AllowPieceLengthChange bool
	StreamPieceSelector    string
	HTTPAuthChallenge      bool
	HTTPWantDigest         bool
	ReuseURI               *bool
	RealtimeChunkChecksum  *bool
	EnableMmap             bool
	MaxMmapLimit           int64
	ServerStatIf           string
	ServerStatOf           string
	ServerStatTimeout      time.Duration
	GlobalLimiter          *ratelimit.Limiter
	JobLimiter             *ratelimit.Limiter
	CookieJar              http.CookieJar
	Netrc                  *Netrc
	HTTP1Client            *http.Client
	HTTP2Client            *http.Client
	UseHTTP2               bool // prefer HTTP/2 (e.g. small-file batch mode)
	OnProgress             func(ProgressSnapshot)
	ProgressTick           time.Duration
}

// Result contains the outcome of a completed download job.
type Result struct {
	OutPath        string
	TotalBytes     int64
	Downloaded     int64
	Duration       time.Duration
	AverageSpeed   float64
	Resumed        bool
	NotModified    bool
	StatusCode     int
	ETag           string
	LastModified   string
	MirrorSnapshot []MirrorStats
	UploadBytes    int64
	InfoHash       string
}

// Execute runs a single HTTP/HTTPS download job using the work-stealing segmented engine.
func Execute(ctx context.Context, cfg JobConfig) (*Result, error) {
	if len(cfg.URIs) == 0 {
		return nil, errors.New("no URIs provided")
	}
	for _, u := range cfg.URIs {
		lu := strings.ToLower(strings.TrimSpace(u))
		if strings.HasPrefix(lu, "magnet:") {
			return nil, ErrTorrentUnsupported
		}
	}

	if cfg.Split <= 0 {
		cfg.Split = 5
	}
	if cfg.MaxConnPerServ <= 0 {
		cfg.MaxConnPerServ = cfg.Split
	}
	if cfg.MinSplitSize <= 0 {
		cfg.MinSplitSize = 1 << 20 // 1 MiB
	}
	if cfg.MaxTries < 0 {
		cfg.MaxTries = 5
	}
	if cfg.MaxTries == 0 {
		cfg.MaxTries = 5
	}
	if cfg.Timeout <= 0 {
		cfg.Timeout = 60 * time.Second
	}
	if cfg.Dir == "" {
		cfg.Dir = "."
	}
	cfg.Dir = ExpandPath(cfg.Dir)
	cfg.Out = ExpandPath(cfg.Out)
	cfg.ServerStatIf = ExpandPath(cfg.ServerStatIf)
	cfg.ServerStatOf = ExpandPath(cfg.ServerStatOf)
	if cfg.UserAgent == "" {
		cfg.UserAgent = "gdl/1.0 (aria2-compat)"
	}

	startTime := time.Now()
	selector := NewMirrorSelector(cfg.URIs, cfg.URISelector)
	if cfg.ServerStatIf != "" {
		loadServerStats(cfg.ServerStatIf, cfg.ServerStatTimeout, selector)
	}
	if cfg.ServerStatOf != "" {
		defer func() { saveServerStats(cfg.ServerStatOf, selector) }()
	}

	// Pick HTTP client: HTTP/2 for single/batch small files, HTTP/1.1 for parallel multi-segment.
	client := cfg.HTTP1Client
	if cfg.UseHTTP2 && cfg.HTTP2Client != nil {
		client = cfg.HTTP2Client
	}
	if client == nil {
		tr, err := BuildTransport(TransportConfig{
			CheckCertificate: true,
			Timeout:          cfg.Timeout,
			ForceHTTP1:       !cfg.UseHTTP2,
		})
		if err != nil {
			return nil, err
		}
		client = &http.Client{Transport: tr, Jar: cfg.CookieJar}
	}

	// Determine tentative output path to check for existing resume state / conditional-get.
	tentativeName := cfg.Out
	if tentativeName == "" {
		tentativeName = FilenameFromURL(cfg.URIs[0])
	}
	tentativePath := ResolveOutputPath(cfg.Dir, tentativeName)

	// Check existing control file or partial file for --continue.
	var priorCF *state.ControlFile
	var priorCompleted []state.Range
	var existingModTime time.Time
	resumed := false

	if cfg.ConditionalGet {
		if fi, err := os.Stat(tentativePath); err == nil && !fi.IsDir() {
			existingModTime = fi.ModTime()
		}
	}

	activeCtrlPath := state.ControlPath(tentativePath)
	if cfg.Continue {
		if cf, matchedPath, err := state.LoadFor(tentativePath); err == nil && cf.TotalSize > 0 {
			if fi, statErr := os.Stat(tentativePath); statErr == nil && !fi.IsDir() {
				priorCF = cf
				priorCompleted = cf.Completed
				resumed = len(priorCompleted) > 0
				activeCtrlPath = matchedPath
			}
		} else if fi, statErr := os.Stat(tentativePath); statErr == nil && !fi.IsDir() && fi.Size() > 0 {
			// Plain partial file without control file (e.g. resuming a file started by curl/wget/aria2c).
			priorCompleted = []state.Range{{Start: 0, End: fi.Size()}}
			resumed = true
		}
	}

	// If DryRun, do a HEAD request and return metadata.
	if cfg.DryRun {
		resp, err := doProbeRequest(ctx, client, cfg, cfg.URIs[0], http.MethodHead, 0, -1, existingModTime)
		if err != nil {
			return nil, err
		}
		defer resp.Body.Close()
		if resp.StatusCode == http.StatusNotModified {
			return &Result{OutPath: tentativePath, NotModified: true, StatusCode: resp.StatusCode, Duration: time.Since(startTime)}, nil
		}
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			return nil, &HTTPStatusError{StatusCode: resp.StatusCode, URI: cfg.URIs[0]}
		}
		return &Result{
			OutPath:      tentativePath,
			TotalBytes:   resp.ContentLength,
			StatusCode:   resp.StatusCode,
			ETag:         resp.Header.Get("ETag"),
			LastModified: resp.Header.Get("Last-Modified"),
			Duration:     time.Since(startTime),
		}, nil
	}

	// If we are resuming with a known control file and already complete, verify & finish fast.
	if priorCF != nil {
		missing := state.MissingRanges(priorCF.TotalSize, priorCompleted)
		if len(missing) == 0 {
			if cfg.Checksum.Algorithm != "" {
				if err := checksum.VerifyFile(tentativePath, cfg.Checksum); err != nil {
					return nil, err
				}
			}
			if cfg.RemoveControl {
				_ = state.RemoveAll(tentativePath)
			}
			return &Result{
				OutPath:    tentativePath,
				TotalBytes: priorCF.TotalSize,
				Downloaded: 0,
				Resumed:    true,
				Duration:   time.Since(startTime),
				StatusCode: http.StatusOK,
			}, nil
		}
	}

	// Fast-path resume when we already know TotalSize from priorCF: skip initial GET(0-) probe
	// and go straight into parallel missing-range workers!
	if priorCF != nil && priorCF.TotalSize > 0 {
		return executeResumed(ctx, client, selector, cfg, tentativePath, activeCtrlPath, priorCF, startTime)
	}

	// Initial single-RTT GET probe:
	// Request Range: bytes=0- when Split > 1 or resuming a plain partial file,
	// so we simultaneously discover TotalSize, Accept-Ranges, Content-Disposition, AND start streaming byte 0!
	probeIdx, probeURI := selector.Acquire(cfg.MaxConnPerServ)
	probeRangeStart := int64(-1)
	if cfg.Split > 1 {
		probeRangeStart = 0
	}
	if resumed && len(priorCompleted) == 1 && priorCompleted[0].Start == 0 && priorCompleted[0].End > 0 {
		probeRangeStart = priorCompleted[0].End
	}

	if cfg.UseHead && !resumed {
		if hresp, herr := doProbeRequest(ctx, client, cfg, probeURI, http.MethodHead, -1, -1, existingModTime); herr == nil {
			hresp.Body.Close()
			if hresp.StatusCode == http.StatusNotModified {
				selector.Release(probeIdx)
				return &Result{OutPath: tentativePath, NotModified: true, StatusCode: hresp.StatusCode, Duration: time.Since(startTime)}, nil
			}
		}
	}

	resp, err := doProbeWithRetry(ctx, client, selector, &probeIdx, &probeURI, cfg, probeRangeStart, existingModTime)
	if err != nil {
		selector.Release(probeIdx)
		return nil, err
	}

	if resp.StatusCode == http.StatusNotModified {
		resp.Body.Close()
		selector.Release(probeIdx)
		return &Result{
			OutPath:     tentativePath,
			NotModified: true,
			StatusCode:  resp.StatusCode,
			Duration:    time.Since(startTime),
		}, nil
	}

	// Handle 416 Range Not Satisfiable when plain partial file is already complete!
	if resp.StatusCode == http.StatusRequestedRangeNotSatisfiable && resumed && len(priorCompleted) == 1 {
		resp.Body.Close()
		selector.Release(probeIdx)
		if total := parseTotalFromContentRange(resp.Header.Get("Content-Range")); total > 0 && priorCompleted[0].End == total {
			if cfg.Checksum.Algorithm != "" {
				if err := checksum.VerifyFile(tentativePath, cfg.Checksum); err != nil {
					return nil, err
				}
			}
			return &Result{
				OutPath:    tentativePath,
				TotalBytes: total,
				Downloaded: 0,
				Resumed:    true,
				Duration:   time.Since(startTime),
				StatusCode: http.StatusOK,
			}, nil
		}
		return nil, &HTTPStatusError{StatusCode: resp.StatusCode, URI: probeURI}
	}

	// Parse total size & range support from response headers.
	totalSize, acceptRanges := inspectResponseMeta(resp)

	// Resolve final output path (checking Content-Disposition if -o not explicitly set).
	finalName := cfg.Out
	if finalName == "" {
		if cd := filenameFromContentDisposition(resp.Header.Get("Content-Disposition"), cfg.ContentDispUTF8); cd != "" {
			finalName = cd
		} else {
			finalName = FilenameFromURL(resp.Request.URL.String())
		}
	}
	outPath := ResolveOutputPath(cfg.Dir, finalName)
	if !cfg.Continue {
		var collErr error
		outPath, collErr = ResolveCollisions(outPath, cfg.AllowOverwrite, cfg.AutoFileRename)
		if collErr != nil {
			resp.Body.Close()
			selector.Release(probeIdx)
			return nil, collErr
		}
	}
	if err := os.MkdirAll(filepath.Dir(outPath), 0o755); err != nil {
		resp.Body.Close()
		selector.Release(probeIdx)
		return nil, err
	}

	if resumed && probeRangeStart > 0 && resp.StatusCode == http.StatusOK {
		resp.Body.Close()
		selector.Release(probeIdx)
		if cfg.AlwaysResume != nil && *cfg.AlwaysResume {
			return nil, fmt.Errorf("%w: resume is required", errRangeIgnored)
		}
		return restartWithoutRanges(ctx, cfg, outPath)
	}

	etag := resp.Header.Get("ETag")
	lastMod := resp.Header.Get("Last-Modified")

	// If Content-Disposition or an HTTP redirect resolved a different filename than tentativePath,
	// re-check for an existing control file or partial file at outPath before opening/truncating!
	if cfg.Continue && !resumed && outPath != tentativePath {
		if cf, matchedPath, cfErr := state.LoadFor(outPath); cfErr == nil && cf.TotalSize > 0 {
			if fi, statErr := os.Stat(outPath); statErr == nil && !fi.IsDir() {
				resp.Body.Close()
				selector.Release(probeIdx)
				if len(state.MissingRanges(cf.TotalSize, cf.Completed)) == 0 {
					if cfg.Checksum.Algorithm != "" {
						if err := checksum.VerifyFile(outPath, cfg.Checksum); err != nil {
							return nil, err
						}
					}
					if cfg.RemoveControl {
						_ = state.RemoveAll(outPath)
					}
					return &Result{
						OutPath:    outPath,
						TotalBytes: cf.TotalSize,
						Downloaded: 0,
						Resumed:    true,
						Duration:   time.Since(startTime),
						StatusCode: http.StatusOK,
					}, nil
				}
				return executeResumed(ctx, client, selector, cfg, outPath, matchedPath, cf, startTime)
			}
		} else if acceptRanges && totalSize > 0 {
			if fi, statErr := os.Stat(outPath); statErr == nil && !fi.IsDir() && fi.Size() > 0 {
				if fi.Size() == totalSize {
					resp.Body.Close()
					selector.Release(probeIdx)
					if cfg.Checksum.Algorithm != "" {
						if err := checksum.VerifyFile(outPath, cfg.Checksum); err != nil {
							return nil, err
						}
					}
					return &Result{
						OutPath:    outPath,
						TotalBytes: totalSize,
						Downloaded: 0,
						Resumed:    true,
						Duration:   time.Since(startTime),
						StatusCode: http.StatusOK,
					}, nil
				}
				if fi.Size() < totalSize {
					resp.Body.Close()
					selector.Release(probeIdx)
					syntheticCF := &state.ControlFile{
						URIs:         cfg.URIs,
						OutPath:      outPath,
						TotalSize:    totalSize,
						ETag:         etag,
						LastModified: lastMod,
						Completed:    []state.Range{{Start: 0, End: fi.Size()}},
					}
					return executeResumed(ctx, client, selector, cfg, outPath, state.ControlPath(outPath), syntheticCF, startTime)
				}
			}
		}
	}

	// Determine whether we can/should do single-stream fast path or multi-segment work-stealing.
	canSplit := acceptRanges && totalSize > 0 && cfg.Split > 1 && totalSize >= cfg.MinSplitSize*2
	if resp.Header.Get("Content-Encoding") == "gzip" && cfg.AcceptGzip {
		canSplit = false
	}

	// FAST PATH: Single-stream download directly from the already-open probe response!
	// Zero HEAD requests, zero extra goroutines, zero control file overhead, inline hashing!
	if !canSplit {
		defer resp.Body.Close()
		defer selector.Release(probeIdx)

		var openFlags int
		var writeOffset int64
		if resumed && resp.StatusCode == http.StatusPartialContent && probeRangeStart > 0 {
			openFlags = os.O_CREATE | os.O_WRONLY
			writeOffset = probeRangeStart
		} else {
			if resumed && cfg.AlwaysResume != nil && *cfg.AlwaysResume {
				return nil, fmt.Errorf("server does not support resume for %s", probeURI)
			}
			openFlags = os.O_CREATE | os.O_WRONLY | os.O_TRUNC
			writeOffset = 0
			resumed = false
		}

		f, err := os.OpenFile(outPath, openFlags, 0o644)
		if err != nil {
			return nil, err
		}
		isGzip := strings.EqualFold(resp.Header.Get("Content-Encoding"), "gzip") && cfg.AcceptGzip
		if !isGzip && writeOffset == 0 && totalSize > 0 && cfg.FileAllocation != "none" && (cfg.NoFileAllocationLimit <= 0 || totalSize >= cfg.NoFileAllocationLimit) {
			if err := PreallocateFile(f, totalSize, cfg.FileAllocation); err == nil && acceptRanges {
				savePath := state.ControlPath(outPath)
				if outPath == tentativePath {
					savePath = activeCtrlPath
				}
				_ = state.Save(savePath, &state.ControlFile{
					URIs:         cfg.URIs,
					OutPath:      outPath,
					TotalSize:    totalSize,
					ETag:         etag,
					LastModified: lastMod,
				})
			}
		}

		var reader io.Reader = resp.Body
		if isGzip {
			gz, gzErr := gzip.NewReader(resp.Body)
			if gzErr != nil {
				f.Close()
				return nil, gzErr
			}
			defer gz.Close()
			reader = gz
		}

		// Inline checksum if starting from byte 0 (zero extra disk pass!).
		var inlineHash hash.Hash
		realtimeCS := cfg.RealtimeChunkChecksum == nil || *cfg.RealtimeChunkChecksum
		if realtimeCS && writeOffset == 0 && cfg.Checksum.Algorithm != "" {
			inlineHash, _ = checksum.NewHash(cfg.Checksum.Algorithm)
		}

		var downloaded atomic.Int64
		stopProgress := startProgressLoop(ctx, cfg, outPath, totalSize, writeOffset, &downloaded, func() int { return 1 }, startTime)

		bp := ioBufPool.Get().(*[]byte)
		buf := *bp
		pos := writeOffset
		var copyErr error

		for {
			if ctx.Err() != nil {
				copyErr = ctx.Err()
				break
			}
			n, rerr := reader.Read(buf)
			if n > 0 {
				if cfg.GlobalLimiter != nil {
					if lerr := cfg.GlobalLimiter.Wait(ctx, n); lerr != nil {
						copyErr = lerr
						break
					}
				}
				if cfg.JobLimiter != nil {
					if lerr := cfg.JobLimiter.Wait(ctx, n); lerr != nil {
						copyErr = lerr
						break
					}
				}
				if _, werr := f.WriteAt(buf[:n], pos); werr != nil {
					copyErr = werr
					break
				}
				if inlineHash != nil {
					_, _ = inlineHash.Write(buf[:n])
				}
				pos += int64(n)
				downloaded.Add(int64(n))
			}
			if rerr != nil {
				if rerr != io.EOF {
					copyErr = rerr
				}
				break
			}
		}
		ioBufPool.Put(bp)
		stopProgress()
		closeErr := f.Close()

		if copyErr != nil {
			// Save control file so interrupted downloads can resume.
			if acceptRanges && totalSize > 0 && pos > 0 {
				savePath := state.ControlPath(outPath)
				if outPath == tentativePath {
					savePath = activeCtrlPath
				}
				_ = state.Save(savePath, &state.ControlFile{
					URIs:         cfg.URIs,
					OutPath:      outPath,
					TotalSize:    totalSize,
					ETag:         etag,
					LastModified: lastMod,
					Completed:    []state.Range{{Start: 0, End: pos}},
				})
			} else if !acceptRanges {
				// Avoid leaving a preallocated full-size file without a control file on abort.
				_ = os.Truncate(outPath, pos)
			}
			return nil, copyErr
		}
		if closeErr != nil {
			return nil, closeErr
		}

		// Verify checksum (inline if available, else full file).
		if cfg.Checksum.Algorithm != "" {
			if inlineHash != nil {
				got := hex.EncodeToString(inlineHash.Sum(nil))
				if got != cfg.Checksum.Digest {
					return nil, fmt.Errorf("checksum mismatch (%s): expected %s, got %s", cfg.Checksum.Algorithm, cfg.Checksum.Digest, got)
				}
			} else if err := checksum.VerifyFile(outPath, cfg.Checksum); err != nil {
				return nil, err
			}
		}

		applyRemoteTime(outPath, cfg.RemoteTime, lastMod)
		if cfg.RemoveControl {
			_ = state.RemoveAll(outPath)
		}

		dur := time.Since(startTime)
		dlBytes := downloaded.Load()
		finalTotal := totalSize
		if finalTotal <= 0 {
			finalTotal = pos
		}
		avgSpeed := 0.0
		if dur.Seconds() > 0 {
			avgSpeed = float64(dlBytes) / dur.Seconds()
		}
		selector.ReportSpeed(probeIdx, dlBytes, avgSpeed)

		return &Result{
			OutPath:        outPath,
			TotalBytes:     finalTotal,
			Downloaded:     dlBytes,
			Duration:       dur,
			AverageSpeed:   avgSpeed,
			Resumed:        resumed,
			StatusCode:     resp.StatusCode,
			ETag:           etag,
			LastModified:   lastMod,
			MirrorSnapshot: selector.Snapshot(),
		}, nil
	}

	// MULTI-SEGMENT WORK-STEALING PATH:
	// Worker 0 reuses the already-open probe response for Segment 0 (saving 1 RTT + TCP handshake!),
	// while Workers 1..N-1 immediately launch in parallel!
	var openFlags int
	if resumed {
		openFlags = os.O_CREATE | os.O_WRONLY
	} else {
		openFlags = os.O_CREATE | os.O_WRONLY | os.O_TRUNC
	}
	f, err := os.OpenFile(outPath, openFlags, 0o644)
	if err != nil {
		resp.Body.Close()
		selector.Release(probeIdx)
		return nil, err
	}
	defer f.Close()

	ctrlPath := state.ControlPath(outPath)
	if outPath == tentativePath {
		ctrlPath = activeCtrlPath
	}

	if !resumed && cfg.FileAllocation != "none" && (cfg.NoFileAllocationLimit <= 0 || totalSize >= cfg.NoFileAllocationLimit) {
		if err := PreallocateFile(f, totalSize, cfg.FileAllocation); err != nil {
			resp.Body.Close()
			selector.Release(probeIdx)
			return nil, err
		}
		// Write initial 0-completed control file immediately after preallocation so an abrupt
		// kill before the first 3s checkpoint cannot mistake a preallocated file for complete.
		_ = state.Save(ctrlPath, &state.ControlFile{
			URIs:         cfg.URIs,
			OutPath:      outPath,
			TotalSize:    totalSize,
			ETag:         etag,
			LastModified: lastMod,
		})
	}

	var missing []state.Range
	if resumed && len(priorCompleted) > 0 {
		missing = state.MissingRanges(totalSize, priorCompleted)
	} else {
		missing = []state.Range{{Start: 0, End: totalSize}}
	}

	numWorkers := cfg.Split
	maxPossible := cfg.MaxConnPerServ * len(cfg.URIs)
	if maxPossible > 0 && numWorkers > maxPossible {
		numWorkers = maxPossible
	}
	if cfg.ReuseURI != nil && !*cfg.ReuseURI && len(cfg.URIs) > 0 && numWorkers > len(cfg.URIs) {
		numWorkers = len(cfg.URIs)
	}
	if numWorkers < 1 {
		numWorkers = 1
	}

	minSplit := cfg.MinSplitSize
	if cfg.PieceLength > minSplit {
		minSplit = cfg.PieceLength
	}
	sched := NewScheduler(totalSize, minSplit, numWorkers, missing, priorCompleted)
	if cfg.StreamPieceSelector != "" {
		sched.SetPieceSelector(cfg.StreamPieceSelector)
	}
	seg0 := sched.ClaimFirst()
	if seg0 == nil {
		resp.Body.Close()
		selector.Release(probeIdx)
		return &Result{OutPath: outPath, TotalBytes: totalSize, Resumed: resumed, Duration: time.Since(startTime)}, nil
	}

	// Ensure our probe response actually starts at seg0.Start; if not, close it and let worker 0 fetch normally.
	var initialResp *http.Response
	if (!resumed && seg0.Start == 0) || (resumed && probeRangeStart == seg0.Start && resp.StatusCode == http.StatusPartialContent) {
		initialResp = resp
	} else {
		resp.Body.Close()
		selector.Release(probeIdx)
		probeIdx = -1
	}

	return runSegmentedWorkers(ctx, client, selector, sched, f, cfg, outPath, ctrlPath, totalSize, etag, lastMod, state.CompletedBytes(priorCompleted), resumed, startTime, numWorkers, seg0, initialResp, probeIdx)
}

func executeResumed(ctx context.Context, client *http.Client, selector *MirrorSelector, cfg JobConfig, outPath, ctrlPath string, cf *state.ControlFile, startTime time.Time) (*Result, error) {
	f, err := os.OpenFile(outPath, os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	missing := state.MissingRanges(cf.TotalSize, cf.Completed)
	numWorkers := cfg.Split
	maxPossible := cfg.MaxConnPerServ * len(cfg.URIs)
	if maxPossible > 0 && numWorkers > maxPossible {
		numWorkers = maxPossible
	}
	if numWorkers < 1 {
		numWorkers = 1
	}

	minSplit := cfg.MinSplitSize
	if cfg.PieceLength > minSplit {
		minSplit = cfg.PieceLength
	}
	sched := NewScheduler(cf.TotalSize, minSplit, numWorkers, missing, cf.Completed)
	if cfg.StreamPieceSelector != "" {
		sched.SetPieceSelector(cfg.StreamPieceSelector)
	}
	return runSegmentedWorkers(ctx, client, selector, sched, f, cfg, outPath, ctrlPath, cf.TotalSize, cf.ETag, cf.LastModified, state.CompletedBytes(cf.Completed), true, startTime, numWorkers, nil, nil, -1)
}

func runSegmentedWorkers(
	ctx context.Context,
	client *http.Client,
	selector *MirrorSelector,
	sched *Scheduler,
	f *os.File,
	cfg JobConfig,
	outPath string,
	ctrlPath string,
	totalSize int64,
	etag, lastMod string,
	initialCompleted int64,
	resumed bool,
	startTime time.Time,
	numWorkers int,
	seg0 *Segment,
	initialResp *http.Response,
	initialMirrorIdx int,
) (*Result, error) {
	jobCtx, cancelJob := context.WithCancel(ctx)
	defer cancelJob()
	if initialResp != nil {
		// The initial probe used the parent's context. Close its body on worker
		// cancellation too, so a stalled probe cannot block fallback forever.
		stopClose := context.AfterFunc(jobCtx, func() { initialResp.Body.Close() })
		defer stopClose()
	}

	var downloaded atomic.Int64
	var firstErr error
	var errOnce sync.Once
	setErr := func(err error) {
		if err != nil {
			errOnce.Do(func() {
				firstErr = err
				cancelJob()
			})
		}
	}

	stopProgress := startProgressLoop(jobCtx, cfg, outPath, totalSize, initialCompleted, &downloaded, sched.ActiveCount, startTime)
	defer stopProgress()

	// Periodic checkpointing every 3s for long downloads (zero overhead for fast <3s downloads).
	stopCheckpoint := make(chan struct{})
	checkpointDone := make(chan struct{})
	go func() {
		defer close(checkpointDone)
		saveInterval := 3 * time.Second
		if cfg.AutoSaveInterval > 0 {
			saveInterval = cfg.AutoSaveInterval
		}
		t := time.NewTicker(saveInterval)
		defer t.Stop()
		for {
			select {
			case <-stopCheckpoint:
				return
			case <-jobCtx.Done():
				return
			case <-t.C:
				_ = state.Save(ctrlPath, &state.ControlFile{
					URIs:         cfg.URIs,
					OutPath:      outPath,
					TotalSize:    totalSize,
					ETag:         etag,
					LastModified: lastMod,
					Completed:    sched.CompletedRanges(),
				})
			}
		}
	}()

	// Serialize pwrite64 per file in user space to eliminate Linux inode i_rwsem spin CPU on ext4/btrfs.
	var writeMu sync.Mutex
	var wg sync.WaitGroup
	for w := 0; w < numWorkers; w++ {
		wg.Add(1)
		workerID := w
		go func() {
			defer wg.Done()

			// Worker 0 handles seg0 + initialResp if provided.
			if workerID == 0 && seg0 != nil {
				if initialResp != nil {
					err := streamSegmentFromResp(jobCtx, f, &writeMu, seg0, initialResp, cfg, &downloaded, selector, initialMirrorIdx)
					initialResp.Body.Close()
					selector.Release(initialMirrorIdx)
					sched.Complete(seg0)
					if err != nil && jobCtx.Err() == nil && seg0.Remaining() > 0 {
						// Remainder was requeued by sched.Complete; loop will retry it.
					}
				} else {
					err := fetchSegmentWithRetries(jobCtx, client, selector, f, &writeMu, seg0, cfg, &downloaded)
					sched.Complete(seg0)
					if err != nil {
						setErr(err)
						return
					}
				}
			}

			// Work-stealing loop: claim pending or steal half of the largest active segment!
			for {
				if jobCtx.Err() != nil {
					return
				}
				seg := sched.ClaimNext()
				if seg == nil {
					return
				}
				err := fetchSegmentWithRetries(jobCtx, client, selector, f, &writeMu, seg, cfg, &downloaded)
				sched.Complete(seg)
				if err != nil {
					setErr(err)
					return
				}
			}
		}()
	}

	wg.Wait()
	close(stopCheckpoint)
	<-checkpointDone
	stopProgress()

	if ctx.Err() == nil && errors.Is(firstErr, errRangeIgnored) && !(resumed && cfg.AlwaysResume != nil && *cfg.AlwaysResume) {
		// All segment writers, checkpoint saves, and progress callbacks must be
		// stopped before discarding their state and opening the same path again.
		if err := f.Close(); err != nil {
			return nil, err
		}
		return restartWithoutRanges(ctx, cfg, outPath)
	}

	if firstErr != nil || ctx.Err() != nil || !sched.Done() {
		// Save checkpoint for seamless resume.
		_ = state.Save(ctrlPath, &state.ControlFile{
			URIs:         cfg.URIs,
			OutPath:      outPath,
			TotalSize:    totalSize,
			ETag:         etag,
			LastModified: lastMod,
			Completed:    sched.CompletedRanges(),
		})
		if firstErr != nil {
			return nil, firstErr
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, errors.New("download incomplete")
	}

	// Verify checksum if configured.
	if cfg.Checksum.Algorithm != "" {
		if err := checksum.VerifyFile(outPath, cfg.Checksum); err != nil {
			return nil, err
		}
	}

	applyRemoteTime(outPath, cfg.RemoteTime, lastMod)
	if cfg.RemoveControl {
		_ = state.RemoveAll(outPath)
	}

	dur := time.Since(startTime)
	dlBytes := downloaded.Load()
	avgSpeed := 0.0
	if dur.Seconds() > 0 {
		avgSpeed = float64(dlBytes) / dur.Seconds()
	}
	return &Result{
		OutPath:        outPath,
		TotalBytes:     totalSize,
		Downloaded:     dlBytes,
		Duration:       dur,
		AverageSpeed:   avgSpeed,
		Resumed:        resumed,
		StatusCode:     http.StatusOK,
		ETag:           etag,
		LastModified:   lastMod,
		MirrorSnapshot: selector.Snapshot(),
	}, nil
}

func fetchSegmentWithRetries(
	ctx context.Context,
	client *http.Client,
	selector *MirrorSelector,
	f *os.File,
	writeMu *sync.Mutex,
	seg *Segment,
	cfg JobConfig,
	downloaded *atomic.Int64,
) error {
	var lastErr error
	notFoundCount := 0

	for attempt := 0; attempt < cfg.MaxTries; {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if seg.Offset() >= seg.End() {
			return nil
		}

		mirrorIdx, uri, err := selector.AcquireContext(ctx, cfg.MaxConnPerServ)
		if err != nil {
			return err
		}
		start := seg.Offset()
		end := seg.End()
		if start >= end {
			selector.Release(mirrorIdx)
			return nil
		}

		resp, err := doRangeRequest(ctx, client, cfg, uri, start, end-1)
		if err != nil {
			selector.ReportFailure(mirrorIdx)
			selector.Release(mirrorIdx)
			lastErr = err
			if selector.HasHealthyMirror() {
				continue
			}
			attempt++
			if attempt >= cfg.MaxTries {
				return lastErr
			}
			if err := sleepRetry(ctx, cfg.RetryWait, attempt-1); err != nil {
				return err
			}
			continue
		}

		if resp.StatusCode == http.StatusNotFound {
			resp.Body.Close()
			selector.ReportPermanentFailure(mirrorIdx)
			selector.Release(mirrorIdx)
			notFoundCount++
			lastErr = &HTTPStatusError{StatusCode: resp.StatusCode, URI: uri}
			if selector.HasHealthyMirror() {
				continue
			}
			if cfg.MaxFileNotFound > 0 && notFoundCount >= cfg.MaxFileNotFound {
				return lastErr
			}
			attempt++
			if attempt >= cfg.MaxTries {
				return lastErr
			}
			if err := sleepRetry(ctx, cfg.RetryWait, attempt-1); err != nil {
				return err
			}
			continue
		}

		if resp.StatusCode == http.StatusOK && start > 0 {
			// A full-file body cannot be written at a segment's offset. Some
			// origins temporarily ignore Range while preparing/caching a file.
			resp.Body.Close()
			selector.Release(mirrorIdx)
			lastErr = fmt.Errorf("%w: HTTP 200 for %s (requested bytes %d-%d)", errRangeIgnored, uri, start, end-1)
			attempt++
			if attempt >= cfg.MaxTries {
				return lastErr
			}
			if err := sleepRetry(ctx, cfg.RetryWait, attempt-1); err != nil {
				return err
			}
			continue
		}

		if resp.StatusCode != http.StatusPartialContent && !(resp.StatusCode == http.StatusOK && start == 0) {
			resp.Body.Close()
			lastErr = &HTTPStatusError{StatusCode: resp.StatusCode, URI: uri}
			if !isRetryableHTTPStatus(resp.StatusCode, cfg) {
				selector.ReportPermanentFailure(mirrorIdx)
				selector.Release(mirrorIdx)
				if selector.HasHealthyMirror() {
					continue
				}
				return lastErr
			}
			selector.ReportFailure(mirrorIdx)
			selector.Release(mirrorIdx)
			if selector.HasHealthyMirror() {
				continue
			}
			attempt++
			if attempt >= cfg.MaxTries {
				return lastErr
			}
			if err := sleepRetry(ctx, cfg.RetryWait, attempt-1); err != nil {
				return err
			}
			continue
		}

		err = streamSegmentFromResp(ctx, f, writeMu, seg, resp, cfg, downloaded, selector, mirrorIdx)
		resp.Body.Close()

		if err == nil || seg.Offset() >= seg.End() {
			selector.Release(mirrorIdx)
			return nil
		}
		lastErr = err
		selector.ReportFailure(mirrorIdx)
		selector.Release(mirrorIdx)
		if selector.HasHealthyMirror() {
			continue
		}
		attempt++
		if attempt >= cfg.MaxTries {
			return lastErr
		}
		if err := sleepRetry(ctx, cfg.RetryWait, attempt-1); err != nil {
			return err
		}
	}
	return lastErr
}

// Reuse the single-stream engine once, with resume and caller-supplied range
// headers disabled. Split=1 and Continue=false prevent recursive fallback.
func restartWithoutRanges(ctx context.Context, cfg JobConfig, outPath string) (*Result, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := os.Truncate(outPath, 0); err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	if err := state.RemoveAll(outPath); err != nil {
		return nil, err
	}
	cfg.Dir = filepath.Dir(outPath)
	cfg.Out = filepath.Base(outPath)
	cfg.Split = 1
	cfg.MaxConnPerServ = 1
	cfg.Continue = false
	cfg.AllowOverwrite = true
	cfg.AutoFileRename = false
	cfg.ConditionalGet = false
	cfg.UseHead = false
	headers := make(http.Header, len(cfg.Headers))
	for key, values := range cfg.Headers {
		switch {
		case strings.EqualFold(key, "Range"), strings.EqualFold(key, "If-Range"),
			strings.EqualFold(key, "If-Modified-Since"), strings.EqualFold(key, "If-None-Match"):
			continue
		}
		headers[key] = values
	}
	cfg.Headers = headers
	return Execute(ctx, cfg)
}

// streamSegmentFromResp copies bytes from resp.Body into f at seg.Offset(),
// dynamically respecting seg.End() (which may shrink if a peer steals the tail!).
func streamSegmentFromResp(
	ctx context.Context,
	f *os.File,
	writeMu *sync.Mutex,
	seg *Segment,
	resp *http.Response,
	cfg JobConfig,
	downloaded *atomic.Int64,
	selector *MirrorSelector,
	mirrorIdx int,
) error {
	bp := ioBufPool.Get().(*[]byte)
	defer ioBufPool.Put(bp)
	buf := *bp

	segStart := time.Now()
	var segBytes int64
	lowSpeedWindowStart := segStart
	var lowSpeedWindowBytes int64

	hasLimiter := cfg.GlobalLimiter != nil || cfg.JobLimiter != nil
	hasMultiURI := len(cfg.URIs) > 1
	checkInterval := 2 * time.Second
	if hasMultiURI {
		checkInterval = 250 * time.Millisecond
	}

	flush := func(data []byte, curOff int64) (int64, error) {
		if len(data) == 0 {
			return 0, nil
		}
		// Re-check End in case a thief shrank it while we were reading.
		curEnd := seg.End()
		writeLen := int64(len(data))
		if curOff+writeLen > curEnd {
			writeLen = curEnd - curOff
		}
		if writeLen <= 0 {
			return 0, nil
		}
		writeMu.Lock()
		_, werr := f.WriteAt(data[:writeLen], curOff)
		writeMu.Unlock()
		if werr != nil {
			return 0, werr
		}
		seg.Advance(writeLen)
		downloaded.Add(writeLen)
		segBytes += writeLen
		lowSpeedWindowBytes += writeLen

		// Periodic speed report, adaptive slow-mirror hedging, & lowest-speed-limit enforcement.
		if hasMultiURI || cfg.LowestSpeed > 0 || lowSpeedWindowBytes >= 4<<20 {
			now := time.Now()
			winDur := now.Sub(lowSpeedWindowStart)
			if winDur >= checkInterval {
				bps := float64(lowSpeedWindowBytes) / winDur.Seconds()
				selector.ReportSpeed(mirrorIdx, lowSpeedWindowBytes, bps)
				if cfg.LowestSpeed > 0 && winDur >= 2*time.Second && bps < float64(cfg.LowestSpeed) {
					return writeLen, fmt.Errorf("speed %.0f B/s below lowest-speed-limit %d B/s", bps, cfg.LowestSpeed)
				}
				// Hedge away from slow mirrors when a much faster mirror is available.
				if hasMultiURI && seg.Remaining() > 128<<10 {
					if best := selector.BestSpeed(); best > 0 && bps < best*0.20 {
						selector.ReportFailure(mirrorIdx)
						return writeLen, fmt.Errorf("mirror speed %.0f B/s far below fastest mirror %.0f B/s", bps, best)
					}
				}
				lowSpeedWindowStart = now
				lowSpeedWindowBytes = 0
			}
		}
		return writeLen, nil
	}

	// Keep coalescing cap modest when rate-limiting so pacing stays smooth.
	coalesceCap := len(buf)
	if hasLimiter && coalesceCap > 64<<10 {
		coalesceCap = 64 << 10
	}

	for {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		curOff := seg.Offset()
		curEnd := seg.End()
		rem := curEnd - curOff
		if rem <= 0 {
			// Segment completed (possibly shortened by work-stealing).
			if segBytes > 0 {
				if elapsed := time.Since(segStart).Seconds(); elapsed > 0 {
					selector.ReportSpeed(mirrorIdx, segBytes, float64(segBytes)/elapsed)
				}
			}
			return nil
		}

		target := int64(coalesceCap)
		if rem < target {
			target = rem
		}

		buffered := 0
		var rerr error
		for int64(buffered) < target {
			n, err := resp.Body.Read(buf[buffered:target])
			if n > 0 {
				if cfg.GlobalLimiter != nil {
					if lerr := cfg.GlobalLimiter.Wait(ctx, n); lerr != nil {
						if _, ferr := flush(buf[:buffered], curOff); ferr != nil {
							return ferr
						}
						return lerr
					}
				}
				if cfg.JobLimiter != nil {
					if lerr := cfg.JobLimiter.Wait(ctx, n); lerr != nil {
						if _, ferr := flush(buf[:buffered], curOff); ferr != nil {
							return ferr
						}
						return lerr
					}
				}
				buffered += n
				if hasLimiter {
					break
				}
			}
			if err != nil {
				rerr = err
				break
			}
		}

		if buffered > 0 {
			if _, ferr := flush(buf[:buffered], curOff); ferr != nil {
				return ferr
			}
		}

		if rerr != nil {
			if rerr == io.EOF {
				if segBytes > 0 {
					if elapsed := time.Since(segStart).Seconds(); elapsed > 0 {
						selector.ReportSpeed(mirrorIdx, segBytes, float64(segBytes)/elapsed)
					}
				}
				if seg.Offset() >= seg.End() {
					return nil
				}
				return io.ErrUnexpectedEOF
			}
			return rerr
		}
	}
}

// HTTPStatusError represents an unexpected HTTP status code.
type HTTPStatusError struct {
	StatusCode int
	URI        string
}

func (e *HTTPStatusError) Error() string {
	return fmt.Sprintf("HTTP %d for %s", e.StatusCode, e.URI)
}

func isRetryableHTTPStatus(code int, cfg JobConfig) bool {
	switch code {
	case http.StatusRequestTimeout, http.StatusTooManyRequests:
		return true
	case http.StatusBadRequest:
		return cfg.RetryOn400
	case http.StatusForbidden:
		return cfg.RetryOn403
	case http.StatusNotAcceptable:
		return cfg.RetryOn406
	}
	if code >= 500 && code < 600 {
		return true
	}
	if code >= 400 && code < 500 {
		return false
	}
	return cfg.RetryOnUnknown
}

func doProbeWithRetry(ctx context.Context, client *http.Client, selector *MirrorSelector, idx *int, uri *string, cfg JobConfig, rangeStart int64, modTime time.Time) (*http.Response, error) {
	var lastErr error
	for attempt := 0; attempt < cfg.MaxTries; {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		resp, err := doProbeRequest(ctx, client, cfg, *uri, http.MethodGet, rangeStart, -1, modTime)
		if err == nil {
			if resp.StatusCode >= 200 && resp.StatusCode < 300 || resp.StatusCode == http.StatusNotModified || resp.StatusCode == http.StatusRequestedRangeNotSatisfiable {
				return resp, nil
			}
			resp.Body.Close()
			lastErr = &HTTPStatusError{StatusCode: resp.StatusCode, URI: *uri}
			if !isRetryableHTTPStatus(resp.StatusCode, cfg) {
				selector.ReportPermanentFailure(*idx)
				selector.Release(*idx)
				if !selector.HasHealthyMirror() {
					*idx = -1
					return nil, lastErr
				}
				nextIdx, nextURI, aerr := selector.AcquireContext(ctx, cfg.MaxConnPerServ)
				if aerr != nil {
					*idx = -1
					return nil, aerr
				}
				*idx, *uri = nextIdx, nextURI
				continue
			}
		} else {
			lastErr = err
		}

		selector.ReportFailure(*idx)
		selector.Release(*idx)
		if selector.HasHealthyMirror() {
			nextIdx, nextURI, aerr := selector.AcquireContext(ctx, cfg.MaxConnPerServ)
			if aerr != nil {
				*idx = -1
				return nil, aerr
			}
			*idx, *uri = nextIdx, nextURI
			continue
		}
		attempt++
		if attempt >= cfg.MaxTries {
			*idx = -1
			return nil, lastErr
		}
		if err := sleepRetry(ctx, cfg.RetryWait, attempt-1); err != nil {
			*idx = -1
			return nil, err
		}
		nextIdx, nextURI, aerr := selector.AcquireContext(ctx, cfg.MaxConnPerServ)
		if aerr != nil {
			*idx = -1
			return nil, aerr
		}
		*idx, *uri = nextIdx, nextURI
	}
	*idx = -1
	return nil, lastErr
}

func doProbeRequest(ctx context.Context, client *http.Client, cfg JobConfig, rawURL, method string, rangeStart, rangeEnd int64, ifModSince time.Time) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, method, rawURL, nil)
	if err != nil {
		return nil, err
	}
	applyRequestHeaders(req, cfg)
	if rangeStart >= 0 {
		if rangeEnd >= rangeStart {
			req.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", rangeStart, rangeEnd))
		} else {
			req.Header.Set("Range", fmt.Sprintf("bytes=%d-", rangeStart))
		}
	}
	if !ifModSince.IsZero() {
		req.Header.Set("If-Modified-Since", ifModSince.UTC().Format(http.TimeFormat))
	}
	resp, err := client.Do(req)
	if err == nil && resp.StatusCode == http.StatusUnauthorized && cfg.HTTPAuthChallenge && (cfg.HTTPUser != "" || cfg.Netrc != nil) {
		resp.Body.Close()
		req2, rerr := http.NewRequestWithContext(ctx, method, rawURL, nil)
		if rerr != nil {
			return nil, rerr
		}
		cfgAuth := cfg
		cfgAuth.HTTPAuthChallenge = false
		applyRequestHeaders(req2, cfgAuth)
		if rangeStart >= 0 {
			if rangeEnd >= rangeStart {
				req2.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", rangeStart, rangeEnd))
			} else {
				req2.Header.Set("Range", fmt.Sprintf("bytes=%d-", rangeStart))
			}
		}
		if !ifModSince.IsZero() {
			req2.Header.Set("If-Modified-Since", ifModSince.UTC().Format(http.TimeFormat))
		}
		return client.Do(req2)
	}
	return resp, err
}

func doRangeRequest(ctx context.Context, client *http.Client, cfg JobConfig, rawURL string, start, end int64) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, err
	}
	applyRequestHeaders(req, cfg)
	req.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", start, end))
	resp, err := client.Do(req)
	if err == nil && resp.StatusCode == http.StatusUnauthorized && cfg.HTTPAuthChallenge && (cfg.HTTPUser != "" || cfg.Netrc != nil) {
		resp.Body.Close()
		req2, rerr := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
		if rerr != nil {
			return nil, rerr
		}
		cfgAuth := cfg
		cfgAuth.HTTPAuthChallenge = false
		applyRequestHeaders(req2, cfgAuth)
		req2.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", start, end))
		return client.Do(req2)
	}
	return resp, err
}

func applyRequestHeaders(req *http.Request, cfg JobConfig) {
	req.Header.Set("User-Agent", cfg.UserAgent)
	if cfg.Referer != "" {
		if cfg.Referer == "*" {
			req.Header.Set("Referer", req.URL.String())
		} else {
			req.Header.Set("Referer", cfg.Referer)
		}
	}
	if cfg.AcceptGzip {
		req.Header.Set("Accept-Encoding", "gzip")
	} else {
		req.Header.Set("Accept-Encoding", "identity")
	}
	if cfg.NoCache {
		req.Header.Set("Cache-Control", "no-cache")
		req.Header.Set("Pragma", "no-cache")
	}
	for k, vals := range cfg.Headers {
		for _, v := range vals {
			req.Header.Add(k, v)
		}
	}
	if cfg.HTTPWantDigest && req.Header.Get("Want-Digest") == "" {
		req.Header.Set("Want-Digest", "sha-256, sha-512, sha")
	}
	if !cfg.HTTPAuthChallenge {
		if cfg.HTTPUser != "" {
			req.SetBasicAuth(cfg.HTTPUser, cfg.HTTPPasswd)
		} else if cfg.Netrc != nil && req.Header.Get("Authorization") == "" {
			if user, pass, ok := cfg.Netrc.Lookup(req.URL.Hostname()); ok {
				req.SetBasicAuth(user, pass)
			}
		}
	}
}

func inspectResponseMeta(resp *http.Response) (totalSize int64, acceptRanges bool) {
	if resp.StatusCode == http.StatusPartialContent {
		acceptRanges = true
		if total := parseTotalFromContentRange(resp.Header.Get("Content-Range")); total > 0 {
			return total, true
		}
	}
	if strings.EqualFold(strings.TrimSpace(resp.Header.Get("Accept-Ranges")), "bytes") {
		acceptRanges = true
	}
	if resp.ContentLength > 0 {
		totalSize = resp.ContentLength
	}
	return totalSize, acceptRanges
}

func parseTotalFromContentRange(cr string) int64 {
	// Format: "bytes 0-99/1000" or "bytes */1000"
	idx := strings.LastIndexByte(cr, '/')
	if idx < 0 || idx+1 >= len(cr) {
		return -1
	}
	s := strings.TrimSpace(cr[idx+1:])
	if s == "*" {
		return -1
	}
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil {
		return -1
	}
	return n
}

func sanitizeBasename(raw string) string {
	raw = strings.ReplaceAll(strings.TrimSpace(raw), "\\", "/")
	base := path.Base(raw)
	if base == "" || base == "." || base == ".." || base == "/" {
		return ""
	}
	return base
}

func filenameFromContentDisposition(cd string, defaultUTF8 bool) string {
	if cd == "" {
		return ""
	}
	_, params, err := mime.ParseMediaType(cd)
	if err != nil {
		if defaultUTF8 {
			if idx := strings.Index(strings.ToLower(cd), "filename="); idx >= 0 {
				raw := strings.Trim(strings.TrimSpace(cd[idx+len("filename="):]), `"`)
				if semi := strings.IndexByte(raw, ';'); semi >= 0 {
					raw = strings.Trim(strings.TrimSpace(raw[:semi]), `"`)
				}
				if raw != "" {
					return sanitizeBasename(raw)
				}
			}
		}
		return ""
	}
	if fn := params["filename"]; fn != "" {
		return sanitizeBasename(fn)
	}
	return ""
}

func loadServerStats(path string, timeout time.Duration, selector *MirrorSelector) {
	data, err := os.ReadFile(path)
	if err != nil {
		return
	}
	now := time.Now().Unix()
	lines := strings.Split(string(data), "\n")
	for _, line := range lines {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		parts := strings.Split(line, ",")
		if len(parts) < 3 {
			continue
		}
		host := strings.TrimSpace(parts[0])
		speed, err := strconv.ParseFloat(strings.TrimSpace(parts[1]), 64)
		if err != nil || speed <= 0 {
			continue
		}
		if timeout > 0 && len(parts) >= 4 {
			if ts, err := strconv.ParseInt(strings.TrimSpace(parts[3]), 10, 64); err == nil {
				if now-ts > int64(timeout.Seconds()) {
					continue
				}
			}
		}
		for i, ms := range selector.Snapshot() {
			if u, err := url.Parse(ms.URI); err == nil && strings.EqualFold(u.Hostname(), host) {
				selector.ReportSpeed(i, 1, speed)
			}
		}
	}
}

func saveServerStats(path string, selector *MirrorSelector) {
	snap := selector.Snapshot()
	if len(snap) == 0 {
		return
	}
	now := time.Now().Unix()
	var b strings.Builder
	for _, ms := range snap {
		if ms.EWMA <= 0 {
			continue
		}
		if u, err := url.Parse(ms.URI); err == nil && u.Hostname() != "" {
			fmt.Fprintf(&b, "%s,%.0f,%d,%d\n", u.Hostname(), ms.EWMA, ms.TotalBytes, now)
		}
	}
	if b.Len() > 0 {
		_ = os.MkdirAll(filepath.Dir(path), 0o755)
		_ = os.WriteFile(path, []byte(b.String()), 0o644)
	}
}

// ExpandPath expands a leading "~" or "~/" (or "~\") to the current user's home directory.
func ExpandPath(p string) string {
	if p == "" {
		return ""
	}
	if p == "~" {
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			return home
		}
		return p
	}
	if strings.HasPrefix(p, "~/") || strings.HasPrefix(p, `~\`) {
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			return filepath.Join(home, p[2:])
		}
	}
	return p
}

// FilenameFromURL extracts a decoded basename from a URL, falling back to "index.html".
func FilenameFromURL(raw string) string {
	return filenameFromURL(raw)
}

func filenameFromURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return "index.html"
	}
	base := path.Base(u.Path)
	if base == "" || base == "/" || base == "." {
		return "index.html"
	}
	if unescaped, err := url.PathUnescape(base); err == nil && unescaped != "" {
		base = unescaped
	}
	if clean := sanitizeBasename(base); clean != "" {
		return clean
	}
	return "index.html"
}

// ResolveOutputPath expands "~" on dir and out, returning out if absolute or joining dir and out.
func ResolveOutputPath(dir, out string) string {
	dir = ExpandPath(dir)
	out = ExpandPath(out)
	if filepath.IsAbs(out) {
		return out
	}
	return filepath.Join(dir, out)
}

// ResolveCollisions resolves an existing file collision according to allowOverwrite and autoRename.
// When both allowOverwrite and autoRename are false and outPath already exists, it returns an error wrapping os.ErrExist.
func ResolveCollisions(outPath string, allowOverwrite, autoRename bool) (string, error) {
	if allowOverwrite {
		return outPath, nil
	}
	if _, err := os.Stat(outPath); errors.Is(err, os.ErrNotExist) {
		return outPath, nil
	}
	if !autoRename {
		return "", fmt.Errorf("file already exists: %s: %w", outPath, os.ErrExist)
	}
	// aria2c convention: file.ext -> file.1.ext, file.2.ext (or file.1 if no ext).
	ext := filepath.Ext(outPath)
	stem := strings.TrimSuffix(outPath, ext)
	for i := 1; i < 10000; i++ {
		cand := fmt.Sprintf("%s.%d%s", stem, i, ext)
		if _, err := os.Stat(cand); errors.Is(err, os.ErrNotExist) {
			return cand, nil
		}
	}
	return "", fmt.Errorf("file already exists: %s: %w", outPath, os.ErrExist)
}

func applyRemoteTime(outPath string, remoteTime bool, lastMod string) {
	if !remoteTime || lastMod == "" {
		return
	}
	if t, err := http.ParseTime(lastMod); err == nil {
		_ = os.Chtimes(outPath, t, t)
	}
}

func sleepRetry(ctx context.Context, retryWait time.Duration, attempt int) error {
	wait := retryWait
	if wait <= 0 {
		wait = time.Duration(100*(1<<min(attempt, 4))) * time.Millisecond
	}
	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func startProgressLoop(
	ctx context.Context,
	cfg JobConfig,
	outPath string,
	totalSize int64,
	initialCompleted int64,
	downloaded *atomic.Int64,
	activeConns func() int,
	startTime time.Time,
) func() {
	if cfg.OnProgress == nil {
		return func() {}
	}
	tick := cfg.ProgressTick
	if tick <= 0 {
		tick = 250 * time.Millisecond
	}
	done := make(chan struct{})
	exited := make(chan struct{})
	var once sync.Once

	go func() {
		defer close(exited)
		ticker := time.NewTicker(tick)
		defer ticker.Stop()
		var lastBytes int64
		lastTime := startTime
		var ewma float64
		name := filepath.Base(outPath)

		emit := func() {
			now := time.Now()
			cur := downloaded.Load()
			dt := now.Sub(lastTime).Seconds()
			if dt > 0 {
				inst := float64(cur-lastBytes) / dt
				if ewma == 0 {
					ewma = inst
				} else {
					ewma = 0.4*inst + 0.6*ewma
				}
				lastBytes = cur
				lastTime = now
			}
			completed := initialCompleted + cur
			var eta time.Duration
			if totalSize > 0 && ewma > 0 && totalSize > completed {
				eta = time.Duration(float64(totalSize-completed)/ewma) * time.Second
			}
			cfg.OnProgress(ProgressSnapshot{
				CompletedBytes: completed,
				TotalBytes:     totalSize,
				Speed:          ewma,
				ActiveConns:    activeConns(),
				Elapsed:        now.Sub(startTime),
				ETA:            eta,
				Filename:       name,
			})
		}

		// Emit initial snapshot immediately so resolved filename & total size appear right away.
		emit()
		for {
			select {
			case <-done:
				emit()
				return
			case <-ctx.Done():
				return
			case <-ticker.C:
				emit()
			}
		}
	}()

	return func() {
		once.Do(func() { close(done) })
		<-exited
	}
}
