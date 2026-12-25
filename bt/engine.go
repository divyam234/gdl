package bt

import (
	"context"
	"crypto/rand"
	"crypto/sha1"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Config configures a BitTorrent Session.
type Config struct {
	Dir              string
	Out              string        // optional -o override (file path for single-file, root dir for multi-file)
	AllocMode        string        // "prealloc", "falloc", "trunc", "none"
	SelectFile       string        // aria2c --select-file spec (e.g. "1,3-5")
	SeedRatio        float64       // 0 = stop immediately after download (unless SeedTime > 0); e.g. 1.0 = seed to 1.0 ratio
	SeedTime         time.Duration // 0 = no time limit
	SeedOnly         bool          // true = keep seeding until ctx is canceled (ignores SeedRatio/SeedTime)
	MaxPeers         int           // max simultaneous connected peers (default 55)
	ListenPort       string        // e.g. "6881-6999", "6881", or "" / "0" for ephemeral
	EnableDHT        bool
	EnablePEX        bool
	EnableLPD        bool
	Sequential       bool
	MaxDownloadSpeed int64 // bytes/sec, 0 = unlimited
	MaxUploadSpeed   int64 // bytes/sec, 0 = unlimited
	InitialUploaded  int64 // persisted uploaded bytes to seed the counter across restarts
	HTTPClient       *http.Client
	OnProgress       func(Snapshot)
	OnMetadata       func([]byte)
	IndexOut                 map[int]string
	ExtraTrackers            []string
	ExcludeTrackers          []string
	InitialPeers             []string
	TrackerConnectTimeout    time.Duration
	TrackerTimeout           time.Duration
	TrackerInterval          time.Duration
	MetadataOnly             bool
	SaveMetadata             bool
	LoadSavedMetadata        bool
	HashCheckSeed            *bool
	SeedUnverified           bool
	RemoveUnselectedFile     bool
	PrioritizePiece          string
	StopTimeout              time.Duration
	MaxOpenFiles             int
	RequestPeerSpeedLimit    int64
	ExternalIP               string
	LPDInterface             string
	EnableHookAfterHashCheck bool
	ForceEncryption          bool
	RequireCrypto            bool
	MinCryptoLevel           string
	EnableDHT6               bool
	DHTEntryPoint            string
	DHTEntryPoint6           string
	DHTFilePath              string
	DHTFilePath6             string
	DHTListenPort            string
	DHTListenAddr6           string
	DHTMessageTimeout        time.Duration
	PeerIDPrefix             string
	PeerAgent                string
	HashCheckOnly            bool
	PauseMetadata            bool
	OnDownloadComplete       func(*Result)
}

// Snapshot is a live status view of a BitTorrent session (used by gdl.Progress, Manager, RPC, and UI).
type Snapshot struct {
	InfoHash      string          `json:"infoHash"`
	Name          string          `json:"name"`
	Comment       string          `json:"comment,omitempty"`
	CreationDate  int64           `json:"creationDate,omitempty"`
	MetadataReady bool            `json:"metadataReady"`
	Completed     int64           `json:"completed"`
	Total         int64           `json:"total"`
	Uploaded      int64           `json:"uploaded"`
	DownloadSpeed int64           `json:"downloadSpeed"`
	UploadSpeed   int64           `json:"uploadSpeed"`
	NumPeers      int             `json:"numPeers"`
	NumSeeders    int             `json:"numSeeders"`
	Seeder        bool            `json:"seeder"`
	Bitfield      string          `json:"bitfield"`
	NumPieces     int             `json:"numPieces"`
	PieceLength   int64           `json:"pieceLength"`
	Files         []FileProgress  `json:"files"`
	Peers         []PeerInfo      `json:"peers"`
	Trackers      []TrackerStatus `json:"trackers"`
	PrimaryPath   string          `json:"primaryPath"`
}

// Result summarizes a finished BitTorrent session.
type Result struct {
	InfoHash   string
	Name       string
	Path       string
	Downloaded int64
	Total      int64
	Uploaded   int64
	Duration   time.Duration
	Files      []FileProgress
}

type pieceWriteJob struct {
	index int
	data  []byte
}

// Session manages a single BitTorrent torrent download & seeding swarm.
type Session struct {
	cfg      Config
	infoHash InfoHash
	peerID   [20]byte
	name     string

	mu            sync.RWMutex
	meta          *Metainfo
	storage       *Storage
	scheduler     *Scheduler
	trackers      []string
	trackerStates map[string]*TrackerStatus
	webSeeds      []string
	initialPeers  []string

	// Magnet BEP 9 metadata assembly.
	metaMu       sync.Mutex
	metaBuf      []byte
	metaHave     []bool
	metaReadyCh  chan struct{}
	metaReady    bool

	// Peer pool.
	peersMu    sync.RWMutex
	peers      map[string]*peerConn
	knownPeers map[string]time.Time
	dialing    map[string]struct{}
	peerCh     chan PeerAddr

	// Listener.
	ln         net.Listener
	listenPort atomic.Uint32

	// Piece verification + write worker pool.
	writeCh chan pieceWriteJob

	// Counters & rate limiting.
	downloadedWire atomic.Int64
	uploadedBytes  atomic.Int64
	dlSpeed        atomic.Int64
	ulSpeed        atomic.Int64
	seeder         atomic.Bool
	completeCh     chan struct{}
	completeOnce   sync.Once

	dlLimiter *tokenBucket
	ulLimiter *tokenBucket
}

// NewSessionFromMetainfo creates a BitTorrent session from a parsed Metainfo.
func NewSessionFromMetainfo(meta *Metainfo, cfg Config) (*Session, error) {
	if meta == nil {
		return nil, errors.New("bt: nil metainfo")
	}
	s := newBaseSession(meta.InfoHash, meta.Name, cfg)
	s.meta = meta
	s.metaReady = true
	close(s.metaReadyCh)
	s.trackers = filterTrackers(meta.Trackers(), cfg.ExtraTrackers, cfg.ExcludeTrackers)
	s.webSeeds = append([]string(nil), meta.URLList...)
	s.initialPeers = append([]string(nil), cfg.InitialPeers...)
	for _, tr := range s.trackers {
		s.trackerStates[tr] = &TrackerStatus{URL: tr, Status: "idle"}
	}
	st, err := OpenStorageWithOptions(meta, cfg.Dir, StorageOptions{
		Out:            cfg.Out,
		AllocMode:      cfg.AllocMode,
		SelectFile:     cfg.SelectFile,
		IndexOut:       cfg.IndexOut,
		HashCheckSeed:  cfg.HashCheckSeed,
		SeedUnverified: cfg.SeedUnverified,
		MaxOpenFiles:   cfg.MaxOpenFiles,
		HashCheckOnly:  cfg.HashCheckOnly,
	})
	if err != nil {
		return nil, err
	}
	s.storage = st
	if initUp := max(cfg.InitialUploaded, st.UploadedBytes()); initUp > s.uploadedBytes.Load() {
		s.uploadedBytes.Store(initUp)
	}
	s.scheduler = NewScheduler(meta, st, cfg.Sequential)
	if cfg.PrioritizePiece != "" {
		s.scheduler.SetPrioritizePiece(cfg.PrioritizePiece)
	}
	if st.IsComplete() {
		s.seeder.Store(true)
	}
	return s, nil
}

// NewSessionFromMagnet creates a BitTorrent session from a magnet URI (fetches metadata via BEP 9).
func NewSessionFromMagnet(mag *Magnet, cfg Config) (*Session, error) {
	if mag == nil {
		return nil, errors.New("bt: nil magnet")
	}
	name := mag.DisplayName
	if name == "" {
		name = mag.InfoHash.Hex()
	}
	s := newBaseSession(mag.InfoHash, name, cfg)
	s.trackers = filterTrackers(mag.Trackers, cfg.ExtraTrackers, cfg.ExcludeTrackers)
	s.webSeeds = append([]string(nil), mag.WebSeeds...)
	s.initialPeers = append(append([]string(nil), mag.Peers...), cfg.InitialPeers...)
	for _, tr := range s.trackers {
		s.trackerStates[tr] = &TrackerStatus{URL: tr, Status: "idle"}
	}
	// If LoadSavedMetadata is enabled, try loading <infoHash>.torrent from Dir before fetching over BEP 9.
	if cfg.LoadSavedMetadata {
		savedPath := filepath.Join(cfg.Dir, mag.InfoHash.Hex()+".torrent")
		if raw, rerr := os.ReadFile(savedPath); rerr == nil {
			if meta, err := ParseMetainfo(raw); err == nil && meta.InfoHash == mag.InfoHash {
			meta.URLList = append(meta.URLList, s.webSeeds...)
			st, err := OpenStorageWithOptions(meta, cfg.Dir, StorageOptions{
				Out:            cfg.Out,
				AllocMode:      cfg.AllocMode,
				SelectFile:     cfg.SelectFile,
				IndexOut:       cfg.IndexOut,
				HashCheckSeed:  cfg.HashCheckSeed,
				SeedUnverified: cfg.SeedUnverified,
				MaxOpenFiles:   cfg.MaxOpenFiles,
				HashCheckOnly:  cfg.HashCheckOnly,
			})
			if err == nil {
				s.meta = meta
				s.name = meta.Name
				s.storage = st
				if initUp := max(cfg.InitialUploaded, st.UploadedBytes()); initUp > s.uploadedBytes.Load() {
					s.uploadedBytes.Store(initUp)
				}
				s.scheduler = NewScheduler(meta, st, cfg.Sequential)
				if cfg.PrioritizePiece != "" {
					s.scheduler.SetPrioritizePiece(cfg.PrioritizePiece)
				}
				s.metaReady = true
				close(s.metaReadyCh)
				if st.IsComplete() {
					s.seeder.Store(true)
				}
			}
		}
		}
	}
	return s, nil
}

func filterTrackers(base, extra, exclude []string) []string {
	exclSet := make(map[string]struct{}, len(exclude))
	excludeAll := false
	for _, ex := range exclude {
		ex = strings.TrimSpace(ex)
		if ex == "*" {
			excludeAll = true
		} else if ex != "" {
			exclSet[ex] = struct{}{}
		}
	}
	seen := make(map[string]struct{})
	var out []string
	add := func(list []string, isExtra bool) {
		for _, tr := range list {
			tr = strings.TrimSpace(tr)
			if tr == "" {
				continue
			}
			if !isExtra && excludeAll {
				continue
			}
			if _, drop := exclSet[tr]; drop {
				continue
			}
			if _, dup := seen[tr]; dup {
				continue
			}
			seen[tr] = struct{}{}
			out = append(out, tr)
		}
	}
	add(base, false)
	add(extra, true)
	return out
}

func newBaseSession(ih InfoHash, name string, cfg Config) *Session {
	if cfg.MaxPeers <= 0 {
		cfg.MaxPeers = 80
	}
	if cfg.HTTPClient == nil {
		cfg.HTTPClient = &http.Client{Timeout: 15 * time.Second}
	}
	var pid [20]byte
	prefix := strings.TrimSpace(cfg.PeerIDPrefix)
	if prefix == "" {
		prefix = "-GD1200-"
	}
	n := copy(pid[:], prefix)
	if n < len(pid) {
		_, _ = rand.Read(pid[n:])
	}

	s := &Session{
		cfg:           cfg,
		infoHash:      ih,
		peerID:        pid,
		name:          name,
		trackerStates: make(map[string]*TrackerStatus),
		metaReadyCh:   make(chan struct{}),
		peers:         make(map[string]*peerConn),
		knownPeers:    make(map[string]time.Time),
		dialing:       make(map[string]struct{}),
		peerCh:        make(chan PeerAddr, 1024),
		writeCh:       make(chan pieceWriteJob, 16),
		completeCh:    make(chan struct{}),
		dlLimiter:     newTokenBucket(cfg.MaxDownloadSpeed),
		ulLimiter:     newTokenBucket(cfg.MaxUploadSpeed),
	}
	if cfg.InitialUploaded > 0 {
		s.uploadedBytes.Store(cfg.InitialUploaded)
	}
	return s
}

// SetMaxDownloadSpeed dynamically updates the session download speed cap (bytes/sec, 0 = unlimited).
func (s *Session) SetMaxDownloadSpeed(bytesPerSec int64) {
	if s.dlLimiter != nil {
		s.dlLimiter.setRate(bytesPerSec)
	}
}

// SetMaxUploadSpeed dynamically updates the session upload speed cap (bytes/sec, 0 = unlimited).
func (s *Session) SetMaxUploadSpeed(bytesPerSec int64) {
	if s.ulLimiter != nil {
		s.ulLimiter.setRate(bytesPerSec)
	}
}

// SetSequential dynamically updates sequential piece selection on a running session.
func (s *Session) SetSequential(seq bool) {
	s.mu.Lock()
	s.cfg.Sequential = seq
	sched := s.scheduler
	s.mu.Unlock()
	if sched != nil {
		sched.SetSequential(seq)
	}
}

// SetPrioritizePiece dynamically updates piece head/tail prioritization on a running session.
func (s *Session) SetPrioritizePiece(spec string) {
	s.mu.Lock()
	s.cfg.PrioritizePiece = spec
	sched := s.scheduler
	s.mu.Unlock()
	if sched != nil {
		sched.SetPrioritizePiece(spec)
	}
}

// ListenPort returns the active TCP listen port (0 if not listening).
func (s *Session) ListenPort() uint16 {
	return uint16(s.listenPort.Load())
}

// InfoHashHex returns the hex-encoded info hash.
func (s *Session) InfoHashHex() string {
	return s.infoHash.Hex()
}

// AddPeer adds a direct peer endpoint (host:port) to the swarm.
func (s *Session) AddPeer(hostPort string) {
	host, portStr, err := net.SplitHostPort(strings.TrimSpace(hostPort))
	if err != nil {
		return
	}
	port, err := strconv.Atoi(portStr)
	if err != nil || port <= 0 || port > 65535 {
		return
	}
	ip := net.ParseIP(host)
	if ip == nil {
		ips, err := net.LookupIP(host)
		if err != nil || len(ips) == 0 {
			return
		}
		ip = ips[0]
	}
	s.addPeers([]PeerAddr{{IP: ip, Port: uint16(port)}})
}

// SelectFiles updates selected files dynamically on a running session.
func (s *Session) SelectFiles(spec string) error {
	st := s.getStorage()
	if st == nil {
		return errors.New("bt: metadata not ready yet")
	}
	if err := st.SetSelectedFiles(spec); err != nil {
		return err
	}
	if sched := s.getScheduler(); sched != nil {
		sched.SyncNeeded()
	}
	// Wake up peers in case new pieces are now wanted.
	s.peersMu.RLock()
	for _, p := range s.peers {
		go func(pc *peerConn) {
			_ = pc.maybeInterestedAndRequest()
		}(p)
	}
	s.peersMu.RUnlock()
	return nil
}

// Snapshot returns a thread-safe live snapshot of the torrent session.
func (s *Session) Snapshot() Snapshot {
	s.mu.RLock()
	meta := s.meta
	st := s.storage
	name := s.name
	trackers := make([]TrackerStatus, 0, len(s.trackerStates))
	for _, tr := range s.trackers {
		if ts, ok := s.trackerStates[tr]; ok {
			trackers = append(trackers, *ts)
		}
	}
	s.mu.RUnlock()

	snap := Snapshot{
		InfoHash:      s.infoHash.Hex(),
		Name:          name,
		MetadataReady: meta != nil,
		Uploaded:      s.uploadedBytes.Load(),
		DownloadSpeed: s.dlSpeed.Load(),
		UploadSpeed:   s.ulSpeed.Load(),
		Seeder:        s.seeder.Load(),
		Trackers:      trackers,
	}
	if meta != nil {
		snap.Name = meta.Name
		snap.Comment = meta.Comment
		snap.CreationDate = meta.CreationDate
		snap.NumPieces = meta.NumPieces()
		snap.PieceLength = meta.PieceLength
	}
	if st != nil {
		comp, total, _, _ := st.Progress()
		snap.Completed = comp
		snap.Total = total
		snap.Bitfield = st.BitfieldHex()
		snap.Files = st.FilesProgress()
		snap.PrimaryPath = st.PrimaryPath()
	}

	s.peersMu.RLock()
	peers := make([]PeerInfo, 0, len(s.peers))
	seeders := 0
	for _, p := range s.peers {
		pi := p.snapshotInfo()
		if pi.Seeder {
			seeders++
		}
		peers = append(peers, pi)
	}
	s.peersMu.RUnlock()
	snap.Peers = peers
	snap.NumPeers = len(peers)
	snap.NumSeeders = seeders
	return snap
}

// Run executes the BitTorrent download (and optional seeding) until completion or ctx cancellation.
func (s *Session) Run(ctx context.Context) (*Result, error) {
	start := time.Now()
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	// If HashCheckOnly is set, return immediately after verifying existing storage without network I/O.
	if s.cfg.HashCheckOnly {
		snap := s.Snapshot()
		if st := s.getStorage(); st != nil {
			_ = st.Close()
		}
		return &Result{
			InfoHash:   snap.InfoHash,
			Name:       snap.Name,
			Path:       snap.PrimaryPath,
			Downloaded: snap.Completed,
			Total:      snap.Total,
			Uploaded:   snap.Uploaded,
			Duration:   time.Since(start),
			Files:      snap.Files,
		}, nil
	}

	// Start TCP listener for incoming peers.
	if err := s.startListener(); err == nil {
		defer s.ln.Close()
		go s.acceptLoop(runCtx)
	}

	// Start parallel SHA-1 verification + disk write workers.
	workers := runtime.NumCPU()
	if workers > 8 {
		workers = 8
	}
	if workers < 2 {
		workers = 2
	}
	var writeWG sync.WaitGroup
	for i := 0; i < workers; i++ {
		writeWG.Add(1)
		go func() {
			defer writeWG.Done()
			s.writeWorker(runCtx)
		}()
	}

	// Start peer dialer pool.
	dialWorkers := min(32, s.cfg.MaxPeers)
	for i := 0; i < dialWorkers; i++ {
		go s.dialLoop(runCtx)
	}

	// Feed initial x.pe peers (e.g. from magnet).
	for _, hp := range s.initialPeers {
		s.AddPeer(hp)
	}

	// Start tracker announce loops.
	for _, tr := range s.trackers {
		go s.trackerLoop(runCtx, tr)
	}

	// Start DHT & LPD if enabled and not private.
	if (s.cfg.EnableDHT || s.cfg.EnableDHT6) && !s.isPrivate() {
		go DHTLookupWithOptions(runCtx, s.infoHash, s.ListenPort(), DHTOptions{
			EntryPoint:     s.cfg.DHTEntryPoint,
			EntryPoint6:    s.cfg.DHTEntryPoint6,
			FilePath:       s.cfg.DHTFilePath,
			FilePath6:      s.cfg.DHTFilePath6,
			ListenPort:     s.cfg.DHTListenPort,
			ListenAddr6:    s.cfg.DHTListenAddr6,
			MessageTimeout: s.cfg.DHTMessageTimeout,
			EnableIPv6:     s.cfg.EnableDHT6,
		}, s.addPeers)
	}
	if s.cfg.EnableLPD && !s.isPrivate() {
		go StartLPDWithInterface(runCtx, s.infoHash, s.ListenPort(), s.cfg.LPDInterface, s.addPeers)
	}

	// Start speed & progress reporting ticker.
	metricsDone := make(chan struct{})
	go func() {
		defer close(metricsDone)
		s.metricsLoop(runCtx)
	}()

	// Start BEP 19 WebSeeds once metadata is ready.
	if len(s.webSeeds) > 0 {
		go func() {
			select {
			case <-runCtx.Done():
				return
			case <-s.metaReadyCh:
				s.runWebSeeds(runCtx)
			}
		}()
	}

	// Check if already complete (e.g. fast-resume or seeding mode).
	if st := s.getStorage(); st != nil && st.IsComplete() {
		s.markComplete()
	}

	// Optional bt-stop-timeout: abort if download speed stays 0 for StopTimeout before completion.
	stopTimeoutCh := make(chan error, 1)
	if s.cfg.StopTimeout > 0 {
		go func() {
			t := time.NewTicker(1 * time.Second)
			defer t.Stop()
			zeroSince := time.Now()
			for {
				select {
				case <-runCtx.Done():
					return
				case <-s.completeCh:
					return
				case <-t.C:
					if s.dlSpeed.Load() > 0 {
						zeroSince = time.Now()
					} else if time.Since(zeroSince) >= s.cfg.StopTimeout {
						stopTimeoutCh <- fmt.Errorf("bt: stopped due to zero download speed for %v", s.cfg.StopTimeout)
						return
					}
				}
			}
		}()
	}

	// Wait for download completion, stop-timeout, or cancellation.
	var seedStart time.Time
	select {
	case <-runCtx.Done():
		s.shutdown(cancel, &writeWG, metricsDone, false)
		return nil, ctx.Err()
	case stopErr := <-stopTimeoutCh:
		s.shutdown(cancel, &writeWG, metricsDone, false)
		return nil, stopErr
	case <-s.completeCh:
		if s.cfg.MetadataOnly || s.cfg.PauseMetadata {
			snap := s.Snapshot()
			s.shutdown(cancel, &writeWG, metricsDone, false)
			return &Result{
				InfoHash:   snap.InfoHash,
				Name:       snap.Name,
				Path:       snap.PrimaryPath,
				Downloaded: snap.Completed,
				Total:      snap.Total,
				Uploaded:   snap.Uploaded,
				Duration:   time.Since(start),
				Files:      snap.Files,
			}, nil
		}
		if s.cfg.RemoveUnselectedFile {
			if st := s.getStorage(); st != nil {
				st.RemoveUnselectedFiles()
			}
		}
		s.seeder.Store(true)
		seedStart = time.Now()
		// Emit completion progress immediately.
		snapNow := s.Snapshot()
		if s.cfg.OnProgress != nil {
			s.cfg.OnProgress(snapNow)
		}
		if s.cfg.OnDownloadComplete != nil {
			s.cfg.OnDownloadComplete(&Result{
				InfoHash:   snapNow.InfoHash,
				Name:       snapNow.Name,
				Path:       snapNow.PrimaryPath,
				Downloaded: snapNow.Completed,
				Total:      snapNow.Total,
				Uploaded:   snapNow.Uploaded,
				Duration:   time.Since(start),
				Files:      snapNow.Files,
			})
		}
		// Announce completed event to trackers (best-effort async).
		go s.announceAllOnce("completed")
	}

	// Seeding phase: honour SeedOnly, SeedRatio, and SeedTime.
	if s.cfg.SeedOnly || s.cfg.SeedRatio > 0 || s.cfg.SeedTime > 0 {
		seedTicker := time.NewTicker(1 * time.Second)
		defer seedTicker.Stop()
	seedLoop:
		for {
			select {
			case <-runCtx.Done():
				break seedLoop
			case <-seedTicker.C:
				if s.cfg.SeedOnly {
					continue
				}
				if s.cfg.SeedTime > 0 && time.Since(seedStart) >= s.cfg.SeedTime {
					break seedLoop
				}
				if s.cfg.SeedRatio > 0 {
					st := s.getStorage()
					var total int64
					if st != nil {
						_, total, _, _ = st.Progress()
					}
					if total > 0 && float64(s.uploadedBytes.Load())/float64(total) >= s.cfg.SeedRatio {
						break seedLoop
					}
				}
			}
		}
	}

	// Clean shutdown.
	snap := s.Snapshot()
	completed := stIsComplete(s.getStorage())
	s.shutdown(cancel, &writeWG, metricsDone, completed)

	if ctx.Err() != nil && !s.cfg.SeedOnly {
		return nil, ctx.Err()
	}
	return &Result{
		InfoHash:   snap.InfoHash,
		Name:       snap.Name,
		Path:       snap.PrimaryPath,
		Downloaded: snap.Completed,
		Total:      snap.Total,
		Uploaded:   snap.Uploaded,
		Duration:   time.Since(start),
		Files:      snap.Files,
	}, nil
}

func stIsComplete(st *Storage) bool {
	return st != nil && st.IsComplete()
}

func (s *Session) shutdown(cancel context.CancelFunc, writeWG *sync.WaitGroup, metricsDone <-chan struct{}, completed bool) {
	cancel()
	// Close all peers cleanly.
	s.peersMu.Lock()
	for _, p := range s.peers {
		p.Close()
	}
	s.peersMu.Unlock()

	writeWG.Wait()
	// writeWorkers and metricsLoop exit when runCtx is canceled above.
	if metricsDone != nil {
		<-metricsDone
	}

	if !completed {
		s.announceStopped()
	}

	if st := s.getStorage(); st != nil {
		if completed {
			st.RemoveResume()
		} else {
			_ = st.SaveResume(s.uploadedBytes.Load())
		}
		_ = st.Close()
	}
}

func (s *Session) announceStopped() {
	s.mu.RLock()
	var working []string
	for _, tr := range s.trackers {
		if ts, ok := s.trackerStates[tr]; ok && ts.Status == "working" {
			working = append(working, tr)
		}
	}
	s.mu.RUnlock()
	if len(working) == 0 {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 1*time.Second)
	defer cancel()
	var downloaded, left int64
	if st := s.getStorage(); st != nil {
		comp, total, _, _ := st.Progress()
		downloaded = comp
		left = max(0, total-comp)
	}
	uploaded := s.uploadedBytes.Load()
	port := s.ListenPort()
	var wg sync.WaitGroup
	for _, tr := range working {
		wg.Add(1)
		go func(trURL string) {
			defer wg.Done()
			_, _ = Announce(ctx, s.cfg.HTTPClient, trURL, AnnounceRequest{
				InfoHash:   s.infoHash,
				PeerID:     s.peerID,
				Port:       port,
				Uploaded:   uploaded,
				Downloaded: downloaded,
				Left:       left,
				Event:      "stopped",
				UserAgent:  s.cfg.PeerAgent,
				ExternalIP: s.cfg.ExternalIP,
				Timeout:    1 * time.Second,
			})
		}(tr)
	}
	wg.Wait()
}

func (s *Session) startListener() error {
	portSpec := strings.TrimSpace(s.cfg.ListenPort)
	if portSpec == "" || portSpec == "0" {
		ln, err := net.Listen("tcp", ":0")
		if err != nil {
			return err
		}
		s.ln = ln
		if ta, ok := ln.Addr().(*net.TCPAddr); ok {
			s.listenPort.Store(uint32(ta.Port))
		}
		return nil
	}
	// Support range "6881-6999" or single port "6881".
	lo, hi := 6881, 6881
	if dash := strings.IndexByte(portSpec, '-'); dash >= 0 {
		l, err1 := strconv.Atoi(strings.TrimSpace(portSpec[:dash]))
		h, err2 := strconv.Atoi(strings.TrimSpace(portSpec[dash+1:]))
		if err1 == nil && err2 == nil && l > 0 && h >= l {
			lo, hi = l, h
		}
	} else if p, err := strconv.Atoi(portSpec); err == nil && p > 0 {
		lo, hi = p, p
	}
	for port := lo; port <= hi; port++ {
		ln, err := net.Listen("tcp", fmt.Sprintf(":%d", port))
		if err == nil {
			s.ln = ln
			s.listenPort.Store(uint32(port))
			return nil
		}
	}
	// Fallback to ephemeral port.
	ln, err := net.Listen("tcp", ":0")
	if err != nil {
		return err
	}
	s.ln = ln
	if ta, ok := ln.Addr().(*net.TCPAddr); ok {
		s.listenPort.Store(uint32(ta.Port))
	}
	return nil
}

func (s *Session) acceptLoop(ctx context.Context) {
	for {
		conn, err := s.ln.Accept()
		if err != nil {
			return
		}
		if ctx.Err() != nil {
			conn.Close()
			return
		}
		s.peersMu.RLock()
		count := len(s.peers)
		s.peersMu.RUnlock()
		if count >= s.cfg.MaxPeers {
			conn.Close()
			continue
		}
		go s.handleIncomingPeer(ctx, conn)
	}
}

func (s *Session) handleIncomingPeer(ctx context.Context, conn net.Conn) {
	host, portStr, _ := net.SplitHostPort(conn.RemoteAddr().String())
	port, _ := strconv.Atoi(portStr)
	p := newPeerConn(s, conn, host, uint16(port))
	if err := p.handshake(s.infoHash, s.peerID, true); err != nil {
		p.Close()
		return
	}
	if !s.registerPeer(p) {
		p.Close()
		return
	}
	p.run(ctx)
}

const (
	maxKnownPeers     = 4096
	peerRetryCooldown = 5 * time.Minute
)

func (s *Session) addPeers(addrs []PeerAddr) {
	now := time.Now()
	s.peersMu.Lock()
	var toQueue []PeerAddr
	for _, a := range addrs {
		if a.Port == 0 || a.IP == nil {
			continue
		}
		key := a.String()
		if _, ok := s.peers[key]; ok {
			continue
		}
		if _, ok := s.dialing[key]; ok {
			continue
		}
		if lastSeen, ok := s.knownPeers[key]; ok && now.Sub(lastSeen) < peerRetryCooldown {
			continue
		}
		if len(s.knownPeers) >= maxKnownPeers {
			for k, ts := range s.knownPeers {
				if now.Sub(ts) >= peerRetryCooldown {
					delete(s.knownPeers, k)
				}
			}
			for k := range s.knownPeers {
				if len(s.knownPeers) < maxKnownPeers {
					break
				}
				delete(s.knownPeers, k)
			}
		}
		s.knownPeers[key] = now
		toQueue = append(toQueue, a)
	}
	s.peersMu.Unlock()

	for _, a := range toQueue {
		select {
		case s.peerCh <- a:
		default:
		}
	}
}

func (s *Session) dialLoop(ctx context.Context) {
	dialer := net.Dialer{Timeout: 5 * time.Second}
	for {
		select {
		case <-ctx.Done():
			return
		case addr := <-s.peerCh:
			key := addr.String()
			s.peersMu.Lock()
			if len(s.peers) >= s.cfg.MaxPeers {
				s.peersMu.Unlock()
				continue
			}
			if _, ok := s.peers[key]; ok {
				s.peersMu.Unlock()
				continue
			}
			if _, ok := s.dialing[key]; ok {
				s.peersMu.Unlock()
				continue
			}
			s.dialing[key] = struct{}{}
			s.peersMu.Unlock()

			conn, err := dialer.DialContext(ctx, "tcp", key)
			if err != nil {
				s.peersMu.Lock()
				delete(s.dialing, key)
				s.peersMu.Unlock()
				continue
			}
			p := newPeerConn(s, conn, addr.IP.String(), addr.Port)
			if err := p.handshake(s.infoHash, s.peerID, false); err != nil {
				p.Close()
				s.peersMu.Lock()
				delete(s.dialing, key)
				s.peersMu.Unlock()
				continue
			}
			if !s.registerPeer(p) {
				p.Close()
				s.peersMu.Lock()
				delete(s.dialing, key)
				s.peersMu.Unlock()
				continue
			}
			s.peersMu.Lock()
			delete(s.dialing, key)
			s.peersMu.Unlock()

			go p.run(ctx)
		}
	}
}

func (s *Session) registerPeer(p *peerConn) bool {
	s.peersMu.Lock()
	defer s.peersMu.Unlock()
	if len(s.peers) >= s.cfg.MaxPeers {
		return false
	}
	if _, exists := s.peers[p.key]; exists {
		return false
	}
	s.peers[p.key] = p
	return true
}

func (s *Session) removePeer(p *peerConn) {
	s.peersMu.Lock()
	delete(s.peers, p.key)
	s.peersMu.Unlock()

	if sched := s.getScheduler(); sched != nil {
		isSeed := p.seeder.Load()
		var bf []uint64
		if !isSeed {
			p.mu.Lock()
			bf = p.has
			p.mu.Unlock()
		}
		sched.removePeerBitset(p.key, isSeed, bf)
	}
}

func (s *Session) submitVerifiedPieceWrite(index int, data []byte) {
	select {
	case s.writeCh <- pieceWriteJob{index: index, data: data}:
	default:
		// If channel is full, write synchronously rather than dropping.
		s.processPieceWrite(pieceWriteJob{index: index, data: data})
	}
}

func (s *Session) writeWorker(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case job := <-s.writeCh:
			s.processPieceWrite(job)
		}
	}
}

func (s *Session) processPieceWrite(job pieceWriteJob) {
	st := s.getStorage()
	sched := s.getScheduler()
	if st == nil {
		return
	}
	err := st.WritePiece(job.index, job.data)
	if sched != nil {
		sched.ReleasePieceBuf(job.data)
	}
	if err != nil {
		// Piece failed SHA-1 verification; requeue so scheduler will re-request it cleanly.
		if sched != nil {
			sched.RequeuePiece(job.index)
		}
		return
	}
	// Broadcast HAVE only to non-seeder peers (seeders already have all pieces!).
	s.broadcastHave(job.index)
	if st.IsComplete() {
		s.markComplete()
	}
}

func (s *Session) broadcastHave(index int) {
	s.peersMu.RLock()
	var peers []*peerConn
	for _, p := range s.peers {
		if !p.isSeeder() {
			peers = append(peers, p)
		}
	}
	s.peersMu.RUnlock()
	for _, p := range peers {
		_ = p.sendHave(index)
	}
}

func (s *Session) cancelBlockOnPeers(peerKeys []string, index, begin, length int) {
	s.peersMu.RLock()
	targets := make([]*peerConn, 0, len(peerKeys))
	for _, k := range peerKeys {
		if p, ok := s.peers[k]; ok {
			targets = append(targets, p)
		}
	}
	s.peersMu.RUnlock()
	for _, p := range targets {
		_ = p.sendCancel(index, begin, length)
	}
}

func (s *Session) markComplete() {
	s.completeOnce.Do(func() {
		close(s.completeCh)
	})
}

func (s *Session) trackerLoop(ctx context.Context, trURL string) {
	event := "started"
	for {
		if ctx.Err() != nil {
			return
		}
		s.updateTrackerStatus(trURL, "updating", 0, 0, 0, "", 0)
		var downloaded, left int64
		if st := s.getStorage(); st != nil {
			comp, total, _, _ := st.Progress()
			downloaded = comp
			left = max(0, total-comp)
		} else {
			left = 1 // metadata not yet fetched
		}
		req := AnnounceRequest{
			InfoHash:   s.infoHash,
			PeerID:     s.peerID,
			Port:       s.ListenPort(),
			Uploaded:   s.uploadedBytes.Load(),
			Downloaded: downloaded,
			Left:       left,
			Event:          event,
			NumWant:        200,
			ExternalIP:     s.cfg.ExternalIP,
			UserAgent:      s.cfg.PeerAgent,
			ConnectTimeout: s.cfg.TrackerConnectTimeout,
			Timeout:        s.cfg.TrackerTimeout,
		}
		resp, err := Announce(ctx, s.cfg.HTTPClient, trURL, req)
		wait := 60 * time.Second
		if s.cfg.TrackerInterval > 0 {
			wait = s.cfg.TrackerInterval
		}
		if err != nil {
			s.updateTrackerStatus(trURL, "error", 0, 0, 0, err.Error(), time.Now().Add(wait).Unix())
		} else {
			event = ""
			if s.cfg.TrackerInterval <= 0 && resp.Interval >= 15*time.Second && resp.Interval <= 30*time.Minute {
				wait = resp.Interval
			}
			s.updateTrackerStatus(trURL, "working", resp.Seeders, resp.Leechers, len(resp.Peers), "", time.Now().Add(wait).Unix())
			if len(resp.Peers) > 0 {
				s.addPeers(resp.Peers)
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
	}
}

func (s *Session) announceAllOnce(event string) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var downloaded int64
	if st := s.getStorage(); st != nil {
		downloaded, _, _, _ = st.Progress()
	}
	for _, tr := range s.trackers {
		_, _ = Announce(ctx, s.cfg.HTTPClient, tr, AnnounceRequest{
			InfoHash:   s.infoHash,
			PeerID:     s.peerID,
			Port:       s.ListenPort(),
			Uploaded:   s.uploadedBytes.Load(),
			Downloaded: downloaded,
			Left:       0,
			Event:      event,
			UserAgent:  s.cfg.PeerAgent,
		})
	}
}

func (s *Session) updateTrackerStatus(url, status string, seeders, leechers, peers int, lastErr string, nextAnn int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	ts, ok := s.trackerStates[url]
	if !ok {
		ts = &TrackerStatus{URL: url}
		s.trackerStates[url] = ts
	}
	ts.Status = status
	if seeders > 0 || status == "working" {
		ts.Seeders = seeders
		ts.Leechers = leechers
		ts.Peers = peers
	}
	ts.LastError = lastErr
	ts.NextAnnounce = nextAnn
}

func (s *Session) metricsLoop(ctx context.Context) {
	t := time.NewTicker(250 * time.Millisecond)
	defer t.Stop()
	var lastDL, lastUL int64
	lastTime := time.Now()
	resumeTick := 0
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-t.C:
			dt := now.Sub(lastTime).Seconds()
			if dt <= 0 {
				continue
			}
			dl := s.downloadedWire.Load()
			ul := s.uploadedBytes.Load()
			s.dlSpeed.Store(int64(float64(dl-lastDL) / dt))
			s.ulSpeed.Store(int64(float64(ul-lastUL) / dt))
			lastDL, lastUL, lastTime = dl, ul, now

			s.peersMu.RLock()
			for _, p := range s.peers {
				p.updateSpeeds(now)
			}
			s.peersMu.RUnlock()

			if s.cfg.OnProgress != nil {
				s.cfg.OnProgress(s.lightSnapshot())
			}

			// Periodically rotate out 0-speed peers when at MaxPeers and fresh candidates exist.
			resumeTick++
			if resumeTick%180 == 0 {
				// 45s idle keep-alive check (replaces per-peer keep-alive goroutines/tickers).
				s.peersMu.RLock()
				var idlePeers []*peerConn
				for _, p := range s.peers {
					seq := p.sendSeq.Load()
					if seq == p.lastKeepAliveSeq {
						idlePeers = append(idlePeers, p)
					} else {
						p.lastKeepAliveSeq = seq
					}
				}
				s.peersMu.RUnlock()
				for _, p := range idlePeers {
					if err := p.sendKeepAlive(); err != nil {
						p.Close()
					}
				}
			}
			if resumeTick%20 == 0 && !s.seeder.Load() {
				s.evictSlowPeers(now)
				if st := s.getStorage(); st != nil {
					_ = st.SaveResume(ul)
				}
			}
		}
	}
}

// lightSnapshot builds a low-overhead Snapshot for high-frequency OnProgress callbacks
// without allocating and hex-encoding per-peer bitfields.
func (s *Session) lightSnapshot() Snapshot {
	s.mu.RLock()
	meta := s.meta
	st := s.storage
	name := s.name
	s.mu.RUnlock()

	snap := Snapshot{
		InfoHash:      s.infoHash.Hex(),
		Name:          name,
		MetadataReady: meta != nil,
		Uploaded:      s.uploadedBytes.Load(),
		DownloadSpeed: s.dlSpeed.Load(),
		UploadSpeed:   s.ulSpeed.Load(),
		Seeder:        s.seeder.Load(),
	}
	if meta != nil {
		snap.Name = meta.Name
		snap.NumPieces = meta.NumPieces()
		snap.PieceLength = meta.PieceLength
	}
	if st != nil {
		comp, total, _, _ := st.Progress()
		snap.Completed = comp
		snap.Total = total
		snap.PrimaryPath = st.PrimaryPath()
	}
	s.peersMu.RLock()
	numPeers := len(s.peers)
	seeders := 0
	for _, p := range s.peers {
		if p.isSeeder() {
			seeders++
		}
	}
	s.peersMu.RUnlock()
	snap.NumPeers = numPeers
	snap.NumSeeders = seeders
	return snap
}

func (s *Session) evictSlowPeers(now time.Time) {
	if len(s.peerCh) == 0 {
		return
	}
	s.peersMu.RLock()
	if len(s.peers) < s.cfg.MaxPeers-4 {
		s.peersMu.RUnlock()
		return
	}
	var victims []*peerConn
	for _, p := range s.peers {
		if now.Sub(p.connectedAt) >= 12*time.Second &&
			((p.dlSpeed.Load() == 0 && p.dlBytes.Load() == 0) ||
				(s.cfg.RequestPeerSpeedLimit > 0 && s.dlSpeed.Load() < s.cfg.RequestPeerSpeedLimit && p.dlSpeed.Load() < s.cfg.RequestPeerSpeedLimit/4)) {
			victims = append(victims, p)
			if len(victims) >= 6 {
				break
			}
		}
	}
	s.peersMu.RUnlock()
	for _, p := range victims {
		p.Close()
	}
}

// BEP 9 magnet metadata assembly.
func (s *Session) needsMetadata() bool {
	s.metaMu.Lock()
	defer s.metaMu.Unlock()
	return !s.metaReady
}

func (s *Session) rawInfoBytes() []byte {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.meta == nil {
		return nil
	}
	return s.meta.RawInfo
}

func (s *Session) isPrivate() bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.meta != nil && s.meta.Private
}

func (s *Session) getStorage() *Storage {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.storage
}

func (s *Session) getScheduler() *Scheduler {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.scheduler
}

func (s *Session) onMetadataPiece(piece, totalSize int, data []byte) {
	if totalSize <= 0 || totalSize > 16*1024*1024 || piece < 0 {
		return
	}
	numPieces := (totalSize + metadataPieceSize - 1) / metadataPieceSize
	if piece >= numPieces {
		return
	}

	s.metaMu.Lock()
	if s.metaReady {
		s.metaMu.Unlock()
		return
	}
	if len(s.metaBuf) != totalSize {
		s.metaBuf = make([]byte, totalSize)
		s.metaHave = make([]bool, numPieces)
	}
	start := piece * metadataPieceSize
	end := min(start+metadataPieceSize, totalSize)
	if len(data) < end-start {
		s.metaMu.Unlock()
		return
	}
	copy(s.metaBuf[start:end], data[:end-start])
	s.metaHave[piece] = true

	allHave := true
	for _, h := range s.metaHave {
		if !h {
			allHave = false
			break
		}
	}
	if !allHave {
		s.metaMu.Unlock()
		return
	}

	raw := make([]byte, len(s.metaBuf))
	copy(raw, s.metaBuf)
	if sha1.Sum(raw) != s.infoHash {
		// Corrupted metadata; reset and retry.
		s.metaBuf = nil
		s.metaHave = nil
		s.metaMu.Unlock()
		return
	}
	meta, err := ParseInfoBytes(raw)
	if err != nil {
		s.metaMu.Unlock()
		return
	}
	meta.URLList = append([]string(nil), s.webSeeds...)
	var torrentBytes []byte
	if s.cfg.SaveMetadata || s.cfg.OnMetadata != nil {
		torrentBytes = buildTorrentBytes(raw, s.trackers, s.webSeeds)
	}
	if s.cfg.SaveMetadata && len(torrentBytes) > 0 {
		s.writeMetadataTorrent(torrentBytes)
	}
	var st *Storage
	var sched *Scheduler
	if !s.cfg.MetadataOnly {
		st, err = OpenStorageWithOptions(meta, s.cfg.Dir, StorageOptions{
			Out:            s.cfg.Out,
			AllocMode:      s.cfg.AllocMode,
			SelectFile:     s.cfg.SelectFile,
			IndexOut:       s.cfg.IndexOut,
			HashCheckSeed:  s.cfg.HashCheckSeed,
			SeedUnverified: s.cfg.SeedUnverified,
			MaxOpenFiles:   s.cfg.MaxOpenFiles,
			HashCheckOnly:  s.cfg.HashCheckOnly,
		})
		if err != nil {
			s.metaMu.Unlock()
			return
		}
		if initUp := max(s.cfg.InitialUploaded, st.UploadedBytes()); initUp > s.uploadedBytes.Load() {
			s.uploadedBytes.Store(initUp)
		}
		sched = NewScheduler(meta, st, s.cfg.Sequential)
		if s.cfg.PrioritizePiece != "" {
			sched.SetPrioritizePiece(s.cfg.PrioritizePiece)
		}
	}

	s.mu.Lock()
	s.meta = meta
	s.name = meta.Name
	s.storage = st
	s.scheduler = sched
	s.mu.Unlock()

	s.metaReady = true
	close(s.metaReadyCh)
	s.metaMu.Unlock()

	if s.cfg.OnMetadata != nil && len(torrentBytes) > 0 {
		s.cfg.OnMetadata(torrentBytes)
	}

	if s.cfg.MetadataOnly || s.cfg.PauseMetadata || (st != nil && st.IsComplete()) {
		s.markComplete()
		return
	}
	// Kick all already-connected peers so they send/use bitfields and start downloading!
	s.peersMu.RLock()
	for _, p := range s.peers {
		go func(pc *peerConn) {
			_ = pc.sendInitialBitfield()
			pc.applyPendingBitfield()
			_ = pc.maybeInterestedAndRequest()
		}(p)
	}
	s.peersMu.RUnlock()
}

func buildTorrentBytes(rawInfo []byte, trackers, webSeeds []string) []byte {
	var buf []byte
	buf = append(buf, 'd')
	if len(trackers) > 0 {
		if ann, err := Encode(trackers[0]); err == nil {
			buf = append(buf, []byte("8:announce")...)
			buf = append(buf, ann...)
		}
		if len(trackers) > 1 {
			al := make([]any, 0, len(trackers))
			for _, tr := range trackers {
				al = append(al, []any{tr})
			}
			if enc, err := Encode(al); err == nil {
				buf = append(buf, []byte("13:announce-list")...)
				buf = append(buf, enc...)
			}
		}
	}
	buf = append(buf, []byte("4:info")...)
	buf = append(buf, rawInfo...)
	if len(webSeeds) > 0 {
		if enc, err := Encode(webSeeds); err == nil {
			buf = append(buf, []byte("8:url-list")...)
			buf = append(buf, enc...)
		}
	}
	buf = append(buf, 'e')
	return buf
}

func (s *Session) writeMetadataTorrent(torrentBytes []byte) {
	dir := s.cfg.Dir
	if dir == "" {
		dir = "."
	}
	_ = os.MkdirAll(dir, 0o755)
	outPath := filepath.Join(dir, s.infoHash.Hex()+".torrent")
	_ = os.WriteFile(outPath, torrentBytes, 0o644)
}

// BEP 19 WebSeed parallel downloader (fetches wanted pieces over HTTP Range requests).
func (s *Session) runWebSeeds(ctx context.Context) {
	st := s.getStorage()
	if st == nil || len(s.webSeeds) == 0 {
		return
	}
	meta := st.meta
	for _, wsURL := range s.webSeeds {
		if meta.IsMultiFile {
			continue // simple single-file BEP 19 URL directly targets the file
		}
		go func(u string) {
			numPieces := meta.NumPieces()
			for i := 0; i < numPieces; i++ {
				if ctx.Err() != nil || st.IsComplete() {
					return
				}
				if !st.WantPiece(i) {
					continue
				}
				start := int64(i) * meta.PieceLength
				pLen := meta.PieceSize(i)
				req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
				if err != nil {
					return
				}
				req.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", start, start+pLen-1))
				resp, err := s.cfg.HTTPClient.Do(req)
				if err != nil {
					return
				}
				if resp.StatusCode != http.StatusPartialContent && resp.StatusCode != http.StatusOK {
					resp.Body.Close()
					return
				}
				buf := make([]byte, pLen)
				_, rerr := io.ReadFull(resp.Body, buf)
				resp.Body.Close()
				if rerr != nil {
					return
				}
				s.downloadedWire.Add(pLen)
				s.waitDownloadRate(ctx, int(pLen))
				if err := st.WritePiece(i, buf); err == nil {
					if sched := s.getScheduler(); sched != nil {
						sched.MarkPieceDone(i)
					}
					s.broadcastHave(i)
					if st.IsComplete() {
						s.markComplete()
						return
					}
				}
			}
		}(wsURL)
	}
}

func (s *Session) waitDownloadRate(ctx context.Context, n int) {
	if s.dlLimiter != nil {
		s.dlLimiter.wait(ctx, int64(n))
	}
}

func (s *Session) waitUploadRate(ctx context.Context, n int) {
	if s.ulLimiter != nil {
		s.ulLimiter.wait(ctx, int64(n))
	}
}

// Simple lock-based token bucket rate limiter (zero external deps).
type tokenBucket struct {
	mu     sync.Mutex
	rate   float64 // bytes/sec
	tokens float64
	burst  float64
	last   time.Time
}

func newTokenBucket(bytesPerSec int64) *tokenBucket {
	var rate, burst float64
	if bytesPerSec > 0 {
		rate = float64(bytesPerSec)
		burst = rate
		if burst < 64*1024 {
			burst = 64 * 1024
		}
	}
	return &tokenBucket{
		rate:   rate,
		tokens: burst,
		burst:  burst,
		last:   time.Now(),
	}
}

func (tb *tokenBucket) setRate(bytesPerSec int64) {
	if tb == nil {
		return
	}
	tb.mu.Lock()
	defer tb.mu.Unlock()
	if bytesPerSec <= 0 {
		tb.rate = 0
		tb.burst = 0
		tb.tokens = 0
		tb.last = time.Now()
		return
	}
	rate := float64(bytesPerSec)
	burst := rate
	if burst < 64*1024 {
		burst = 64 * 1024
	}
	tb.rate = rate
	tb.burst = burst
	if tb.tokens > burst {
		tb.tokens = burst
	}
	tb.last = time.Now()
}

func (tb *tokenBucket) wait(ctx context.Context, n int64) {
	if tb == nil || n <= 0 {
		return
	}
	tb.mu.Lock()
	if tb.rate <= 0 {
		tb.mu.Unlock()
		return
	}
	now := time.Now()
	elapsed := now.Sub(tb.last).Seconds()
	tb.last = now
	tb.tokens += elapsed * tb.rate
	if tb.tokens > tb.burst {
		tb.tokens = tb.burst
	}
	tb.tokens -= float64(n)
	var waitDur time.Duration
	if tb.tokens < 0 {
		waitDur = time.Duration((-tb.tokens / tb.rate) * float64(time.Second))
	}
	tb.mu.Unlock()

	if waitDur > 0 {
		t := time.NewTimer(waitDur)
		defer t.Stop()
		select {
		case <-ctx.Done():
		case <-t.C:
		}
	}
}
