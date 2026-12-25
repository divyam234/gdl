package gdl

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/divyam234/gdl/bt"
	"github.com/divyam234/gdl/checksum"
	"github.com/divyam234/gdl/engine"
	"github.com/divyam234/gdl/state"
)

// Task represents a managed download in a Manager queue.
type Task struct {
	GID      string
	Request  Request
	Status   Status
	Progress Progress
	Result   *Result
	Err      error

	mu       sync.RWMutex
	cancel   context.CancelFunc
	runGen   uint64
	runDone  chan struct{}
	done     chan struct{}
	doneOnce sync.Once
	btSession *bt.Session
	btSnap    *bt.Snapshot
}

func (t *Task) closeDone() {
	t.doneOnce.Do(func() { close(t.done) })
}

// Snapshot returns a thread-safe copy of the Task's current state.
func (t *Task) Snapshot() TaskSnapshot {
	t.mu.RLock()
	defer t.mu.RUnlock()
	var btSnap *bt.Snapshot
	if t.btSession != nil {
		s := t.btSession.Snapshot()
		btSnap = &s
	} else if t.btSnap != nil {
		s := *t.btSnap
		btSnap = &s
	}
	isTorrent := len(t.Request.TorrentData) > 0 || (len(t.Request.URIs) > 0 && bt.IsTorrentSource(t.Request.URIs[0])) || btSnap != nil
	infoHash := t.Progress.InfoHash
	if infoHash == "" && btSnap != nil {
		infoHash = btSnap.InfoHash
	}
	if infoHash == "" && t.Result != nil {
		infoHash = t.Result.InfoHash
	}
	var cs string
	if t.Request.Checksum.Algorithm != "" {
		cs = t.Request.Checksum.Algorithm + "=" + t.Request.Checksum.Digest
	}
	var seedRatio *float64
	if t.Request.SeedRatio != nil {
		v := *t.Request.SeedRatio
		seedRatio = &v
	}
	var seedTime *time.Duration
	if t.Request.SeedTime != nil {
		v := *t.Request.SeedTime
		seedTime = &v
	}
	var btSeq *bool
	if t.Request.BTSequential != nil {
		v := *t.Request.BTSequential
		btSeq = &v
	}
	return TaskSnapshot{
		GID:              t.GID,
		URIs:             append([]string(nil), t.Request.URIs...),
		Dir:              t.Request.Dir,
		Out:              t.Request.Out,
		Category:         t.Request.Category,
		PackageID:        t.Request.PackageID,
		PackageName:      t.Request.PackageName,
		Split:            t.Request.Split,
		MaxConnPerServer: t.Request.MaxConnPerServer,
		MinSplitSize:     t.Request.MinSplitSize,
		RateLimit:        t.Request.RateLimit,
		UploadLimit:      t.Request.UploadLimit,
		LowestSpeedLimit: t.Request.LowestSpeedLimit,
		UserAgent:        t.Request.UserAgent,
		Referer:          t.Request.Referer,
		Checksum:         cs,
		AllProxy:         t.Request.AllProxy,
		Status:           t.Status,
		Progress:         t.Progress,
		Result:           t.Result,
		Err:              t.Err,
		IsTorrent:        isTorrent,
		InfoHash:         infoHash,
		SelectFile:       t.Request.SelectFile,
		SeedRatio:        seedRatio,
		SeedTime:         seedTime,
		BTSequential:     btSeq,
		BTMaxPeers:       t.Request.BTMaxPeers,
		BTSnapshot:       btSnap,
	}
}

// Wait blocks until the task completes, fails, or is removed.
func (t *Task) Wait(ctx context.Context) (*Result, error) {
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-t.done:
		t.mu.RLock()
		defer t.mu.RUnlock()
		return t.Result, t.Err
	}
}

// TaskSnapshot is an immutable view of a Task.
type TaskSnapshot struct {
	GID              string
	URIs             []string
	Dir              string
	Out              string
	Category         string
	PackageID        string
	PackageName      string
	Split            int
	MaxConnPerServer int
	MinSplitSize     int64
	RateLimit        int64
	UploadLimit      int64
	LowestSpeedLimit int64
	UserAgent        string
	Referer          string
	Checksum         string
	AllProxy         string
	Status           Status
	Progress         Progress
	Result           *Result
	Err              error
	FileMissing      bool
	IsTorrent        bool
	InfoHash         string
	SelectFile       string
	SeedRatio        *float64
	SeedTime         *time.Duration
	BTSequential     *bool
	BTMaxPeers       int
	BTSnapshot       *bt.Snapshot
}

// Category groups downloads with an optional default save directory, color accent,
// and file extensions used for automatic categorization.
type Category struct {
	Name       string   `json:"name"`
	Dir        string   `json:"dir,omitempty"`
	Color      string   `json:"color,omitempty"`
	Extensions []string `json:"extensions,omitempty"`
}

// DefaultCategories returns the built-in IDM-style download categories and extensions.
func DefaultCategories() []Category {
	return []Category{
		{
			Name:       "Compressed",
			Color:      "#f59e0b",
			Extensions: []string{"zip", "rar", "7z", "tar", "gz", "bz2", "xz", "zst", "tgz", "tbz2", "lz4", "cab", "arj", "lzh"},
		},
		{
			Name:       "Documents",
			Color:      "#38bdf8",
			Extensions: []string{"pdf", "doc", "docx", "xls", "xlsx", "ppt", "pptx", "txt", "md", "csv", "epub", "odt", "rtf"},
		},
		{
			Name:       "Music",
			Color:      "#a855f7",
			Extensions: []string{"mp3", "flac", "wav", "aac", "ogg", "opus", "m4a", "wma", "alac"},
		},
		{
			Name:       "Programs",
			Color:      "#10b981",
			Extensions: []string{"exe", "msi", "dmg", "pkg", "deb", "rpm", "appimage", "apk", "ipa", "iso", "img", "bin", "run", "sh", "flatpak", "snap"},
		},
		{
			Name:       "Video",
			Color:      "#f43f5e",
			Extensions: []string{"mp4", "mkv", "avi", "mov", "webm", "flv", "wmv", "m4v", "ts", "m3u8"},
		},
	}
}

func normalizeExtensions(exts []string) []string {
	if len(exts) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(exts))
	out := make([]string, 0, len(exts))
	for _, raw := range exts {
		e := strings.ToLower(strings.TrimSpace(raw))
		e = strings.TrimPrefix(e, "*")
		e = strings.TrimPrefix(e, ".")
		if e == "" {
			continue
		}
		if _, ok := seen[e]; ok {
			continue
		}
		seen[e] = struct{}{}
		out = append(out, e)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// TaskEdit describes mutable parameters for a paused, waiting, or stopped download.
// Output filename (Out) and output path are intentionally excluded.
type TaskEdit struct {
	URIs             []string
	Category         *string
	Split            *int
	MaxConnPerServer *int
	MinSplitSize     *int64
	RateLimit        *int64
	UploadLimit      *int64
	LowestSpeedLimit *int64
	UserAgent        *string
	Referer          *string
	SeedRatio        *float64
	SeedTime         *time.Duration
	BTSequential     *bool
}

// GlobalStat aggregates live statistics across all tasks in a Manager.
type GlobalStat struct {
	DownloadSpeed float64
	UploadSpeed   float64
	NumActive     int
	NumWaiting    int
	NumStopped    int
}

// TaskRecord is a persistence-friendly snapshot of a managed download task.
type TaskRecord struct {
	GID              string
	URIs             []string
	Dir              string
	Out              string
	OutPath          string
	Category         string
	PackageID        string
	PackageName      string
	Status           Status
	TotalBytes       int64
	CompletedBytes   int64
	ErrorMessage     string
	Split            int
	MaxConnPerServer int
	MinSplitSize     int64
	RateLimit        int64
	LowestSpeedLimit int64
	UserAgent        string
	Referer          string
	Resumed          bool
	InfoHash         string
	TorrentData      []byte
	SelectFile       string
	UploadBytes      int64
	UploadLimit      int64
	SeedRatio        *float64
	SeedTime         *time.Duration
	BTSequential     *bool
	BTMaxPeers       int
	Checksum         string
	Headers          http.Header
	AllProxy         string
}

// Store is an optional persistence backend for Manager tasks and global options.
// Implementations live in separate packages (e.g. SQLite behind the "sqlite" build tag)
// so Go library consumers do not pull in database dependencies.
type Store interface {
	SaveTask(rec TaskRecord) error
	DeleteTask(gid string) error
	PurgeStopped() error
	ListTasks() ([]TaskRecord, error)
	GetOptions() (map[string]string, error)
	SetOptions(opts map[string]string) error
	ListCategories() ([]Category, error)
	SaveCategory(cat Category) error
	DeleteCategory(name string) error
	Close() error
}

// Manager orchestrates a concurrent queue of downloads with pause/unpause/remove/session support.
type Manager struct {
	client *Client

	semMu     sync.Mutex
	semMax    int
	semActive int
	semWaitCh chan struct{}

	eventMu        sync.RWMutex
	eventListeners []func(event, gid string)

	mu           sync.RWMutex
	tasks        map[string]*Task
	order        []string
	baseCtx      context.Context
	cancel       context.CancelFunc
	wg           sync.WaitGroup
	shutdownOnce sync.Once
	store        Store
	categories   map[string]Category
}

// NewManager creates a download queue manager backed by client.
func NewManager(client *Client) *Manager {
	ctx, cancel := context.WithCancel(context.Background())
	maxConc := client.cfg.MaxConcurrent
	if maxConc <= 0 {
		maxConc = 5
	}
	cats := make(map[string]Category)
	for _, c := range DefaultCategories() {
		cats[c.Name] = c
	}
	return &Manager{
		client:     client,
		semMax:     maxConc,
		semWaitCh:  make(chan struct{}),
		tasks:      make(map[string]*Task),
		categories: cats,
		baseCtx:    ctx,
		cancel:     cancel,
	}
}

// SetMaxConcurrent dynamically updates the maximum number of simultaneous active downloads.
func (m *Manager) SetMaxConcurrent(n int) {
	if n <= 0 {
		return
	}
	m.semMu.Lock()
	m.semMax = n
	close(m.semWaitCh)
	m.semWaitCh = make(chan struct{})
	m.semMu.Unlock()
}

func (m *Manager) acquireSlot(ctx context.Context) bool {
	for {
		m.semMu.Lock()
		if m.semActive < m.semMax {
			m.semActive++
			m.semMu.Unlock()
			return true
		}
		waitCh := m.semWaitCh
		m.semMu.Unlock()
		select {
		case <-ctx.Done():
			return false
		case <-waitCh:
		}
	}
}

func (m *Manager) releaseSlot() {
	m.semMu.Lock()
	if m.semActive > 0 {
		m.semActive--
	}
	close(m.semWaitCh)
	m.semWaitCh = make(chan struct{})
	m.semMu.Unlock()
}

// AddEventListener registers a callback invoked on task lifecycle events (e.g. aria2.onDownloadStart).
func (m *Manager) AddEventListener(fn func(event, gid string)) {
	if fn == nil {
		return
	}
	m.eventMu.Lock()
	m.eventListeners = append(m.eventListeners, fn)
	m.eventMu.Unlock()
}

func (m *Manager) emitEvent(event, gid string) {
	m.eventMu.RLock()
	listeners := make([]func(event, gid string), len(m.eventListeners))
	copy(listeners, m.eventListeners)
	m.eventMu.RUnlock()
	for _, fn := range listeners {
		fn(event, gid)
	}
}

// Client returns the underlying Client.
func (m *Manager) Client() *Client { return m.client }

// SetStore attaches an optional persistence backend to the Manager.
func (m *Manager) SetStore(s Store) {
	m.mu.Lock()
	m.store = s
	m.mu.Unlock()
}

// Store returns the attached persistence backend, if any.
func (m *Manager) Store() Store {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.store
}

// RestoreFromStore loads previously persisted tasks from the attached Store into memory.
// Completed/errored/removed tasks are restored into history; interrupted active/waiting/paused
// tasks are restored as paused with Continue=true so they can be safely resumed.
func (m *Manager) RestoreFromStore() error {
	s := m.Store()
	if s == nil {
		return nil
	}
	recs, err := s.ListTasks()
	if err != nil {
		return err
	}
	cats, err := s.ListCategories()
	if err != nil {
		return err
	}
	defaultDir := engine.ExpandPath(m.client.ConfigSnapshot().Dir)
	m.mu.Lock()
	m.categories = make(map[string]Category, len(cats))
	for _, c := range cats {
		if c.Name != "" {
			c.Dir = engine.ExpandPath(strings.TrimSpace(c.Dir))
			c.Extensions = normalizeExtensions(c.Extensions)
			m.categories[c.Name] = c
		}
	}
	var reconciled []TaskRecord
	for _, rec := range recs {
		if rec.GID == "" {
			continue
		}
		if _, exists := m.tasks[rec.GID]; exists {
			continue
		}
		req := Request{
			GID:              rec.GID,
			URIs:             append([]string(nil), rec.URIs...),
			Dir:              engine.ExpandPath(rec.Dir),
			Out:              engine.ExpandPath(rec.Out),
			Category:         rec.Category,
			Split:            rec.Split,
			MaxConnPerServer: rec.MaxConnPerServer,
			MinSplitSize:     rec.MinSplitSize,
			RateLimit:        rec.RateLimit,
			UploadLimit:      rec.UploadLimit,
			LowestSpeedLimit: rec.LowestSpeedLimit,
			UserAgent:        rec.UserAgent,
			Referer:          rec.Referer,
			Headers:          cloneHeaders(rec.Headers),
			AllProxy:         rec.AllProxy,
			PackageID:        rec.PackageID,
			PackageName:      rec.PackageName,
			TorrentData:      append([]byte(nil), rec.TorrentData...),
			SelectFile:       rec.SelectFile,
			BTMaxPeers:       rec.BTMaxPeers,
		}
		if rec.Checksum != "" {
			if cs, err := checksum.Parse(rec.Checksum); err == nil {
				req.Checksum = cs
			}
		}
		if rec.SeedRatio != nil {
			v := *rec.SeedRatio
			req.SeedRatio = &v
		}
		if rec.SeedTime != nil {
			v := *rec.SeedTime
			req.SeedTime = &v
		}
		if rec.BTSequential != nil {
			v := *rec.BTSequential
			req.BTSequential = &v
		}
		st := rec.Status
		isTerminal := st == StatusComplete || st == StatusError || st == StatusRemoved
		completedBytes := rec.CompletedBytes
		totalBytes := rec.TotalBytes
		uploadBytes := rec.UploadBytes
		infoHash := rec.InfoHash
		progressFilename := rec.OutPath
		wasReconciled := false
		isTorrent := isTorrentRequest(req) || infoHash != ""

		var btSnap *bt.Snapshot
		var bitfield string
		var numPieces int
		var pieceLength int64

		if !isTerminal {
			st = StatusPaused
			cont := true
			req.Continue = &cont
			req.Paused = true
		}

		if isTorrent {
			effectiveDir := engine.ExpandPath(coalesceStr(req.Dir, defaultDir))
			if effectiveDir == "" {
				effectiveDir = "."
			}
			if infoHash == "" && len(req.URIs) > 0 && bt.IsMagnet(req.URIs[0]) {
				if mag, merr := bt.ParseMagnet(req.URIs[0]); merr == nil {
					infoHash = mag.InfoHash.Hex()
					if req.Out == mag.InfoHash.Hex() || (mag.DisplayName != "" && req.Out == mag.DisplayName) {
						req.Out = ""
						wasReconciled = true
					}
					if totalBytes == 0 && mag.ExactLength > 0 {
						totalBytes = mag.ExactLength
					}
				}
			}
			meta, _ := loadTorrentMeta(req.TorrentData, effectiveDir, infoHash)
			if meta != nil {
				infoHash = meta.InfoHash.Hex()
				if req.Out != "" {
					defPaths, defPrimary := bt.ResolveStoragePaths(meta, effectiveDir, "", req.IndexOut)
					curPaths, curPrimary := bt.ResolveStoragePaths(meta, effectiveDir, req.Out, req.IndexOut)
					cleanDir := filepath.Clean(effectiveDir)
					cleanOut := filepath.Clean(req.Out)
					doubledDir := cleanDir != "." && !filepath.IsAbs(req.Out) &&
						(cleanOut == cleanDir || strings.HasPrefix(cleanOut, cleanDir+string(os.PathSeparator)))
					if req.Out == infoHash || filepath.Clean(req.Out) == filepath.Clean(defPrimary) || doubledDir ||
						(filepath.Clean(curPrimary) != filepath.Clean(defPrimary) && !anyPathExists(curPaths) && anyPathExists(defPaths)) {
						req.Out = ""
						wasReconciled = true
					}
				}
				inspected, missing := bt.InspectOfflineSnapshot(meta, effectiveDir, req.Out, req.SelectFile, req.IndexOut, uploadBytes, st == StatusComplete)
				btSnap = &inspected
				progressFilename = inspected.PrimaryPath
				totalBytes = inspected.Total
				uploadBytes = inspected.Uploaded
				bitfield = inspected.Bitfield
				numPieces = inspected.NumPieces
				pieceLength = inspected.PieceLength
				if !isTerminal {
					if inspected.Completed > 0 {
						if inspected.Completed != completedBytes {
							wasReconciled = true
						}
						completedBytes = inspected.Completed
					} else if completedBytes > 0 {
						if missing || !anySelectedFileExists(inspected.Files) {
							removeResumeFiles(effectiveDir, infoHash)
							completedBytes = 0
							wasReconciled = true
						}
					}
				}
			}
		} else if !isTerminal && completedBytes > 0 {
			tmpSnap := TaskSnapshot{
				URIs:     req.URIs,
				Dir:      req.Dir,
				Out:      req.Out,
				Progress: Progress{Filename: rec.OutPath},
			}
			outPath := resolveOutPathFor(tmpSnap, defaultDir)
			if outPath != "" {
				if _, err := os.Stat(outPath); errors.Is(err, os.ErrNotExist) {
					_ = state.RemoveAll(outPath)
					completedBytes = 0
					wasReconciled = true
				}
			}
		}

		t := &Task{
			GID:     rec.GID,
			Request: req,
			Status:  st,
			Progress: Progress{
				Filename:       progressFilename,
				TotalBytes:     totalBytes,
				CompletedBytes: completedBytes,
				UploadBytes:    uploadBytes,
				InfoHash:       infoHash,
				Bitfield:       bitfield,
				NumPieces:      numPieces,
				PieceLength:    pieceLength,
			},
			btSnap: btSnap,
			done:   make(chan struct{}),
		}
		if st == StatusComplete {
			t.Result = &Result{
				OutPath:     progressFilename,
				TotalBytes:  totalBytes,
				Resumed:     rec.Resumed,
				InfoHash:    infoHash,
				UploadBytes: uploadBytes,
			}
		}
		if rec.ErrorMessage != "" {
			t.Err = errors.New(rec.ErrorMessage)
		}
		if isTerminal {
			t.closeDone()
		}
		m.tasks[rec.GID] = t
		m.order = append(m.order, rec.GID)
		if wasReconciled {
			reconciled = append(reconciled, taskToRecord(t, defaultDir))
		}
	}
	m.mu.Unlock()
	for _, rec := range reconciled {
		_ = s.SaveTask(rec)
	}
	return nil
}

func isTorrentRequest(req Request) bool {
	return len(req.TorrentData) > 0 || (len(req.URIs) > 0 && bt.IsTorrentSource(req.URIs[0]))
}

func loadTorrentMeta(torrentData []byte, effectiveDir, infoHash string) (*bt.Metainfo, bool) {
	if len(torrentData) > 0 {
		if meta, err := bt.ParseMetainfo(torrentData); err == nil {
			return meta, false
		}
	}
	if infoHash != "" {
		savedPath := filepath.Join(effectiveDir, infoHash+".torrent")
		if raw, err := os.ReadFile(savedPath); err == nil {
			if meta, perr := bt.ParseMetainfo(raw); perr == nil && meta.InfoHash.Hex() == infoHash {
				return meta, true
			}
		}
	}
	return nil, false
}

func anyPathExists(paths []string) bool {
	for _, p := range paths {
		if _, err := os.Stat(p); err == nil {
			return true
		}
	}
	return false
}

func anySelectedFileExists(files []bt.FileProgress) bool {
	for _, f := range files {
		if !f.Selected || f.Length <= 0 {
			continue
		}
		if st, err := os.Stat(f.Path); err == nil && !st.IsDir() {
			return true
		}
	}
	return false
}

func removeResumeFiles(effectiveDir, infoHash string) {
	if infoHash == "" {
		return
	}
	rp := bt.ResumePath(effectiveDir, infoHash)
	_ = os.Remove(rp)
	_ = os.Remove(rp + ".tmp")
}

func taskToRecord(t *Task, defaultDir string) TaskRecord {
	snap := t.Snapshot()
	outPath := resolveOutPathFor(snap, defaultDir)
	total := snap.Progress.TotalBytes
	completed := snap.Progress.CompletedBytes
	upload := snap.Progress.UploadBytes
	infoHash := snap.InfoHash
	resumed := false
	if snap.BTSnapshot != nil {
		if snap.BTSnapshot.Uploaded > upload {
			upload = snap.BTSnapshot.Uploaded
		}
		if infoHash == "" {
			infoHash = snap.BTSnapshot.InfoHash
		}
	}
	if snap.Result != nil {
		if snap.Result.TotalBytes > 0 {
			total = snap.Result.TotalBytes
		}
		if snap.Result.UploadBytes > upload {
			upload = snap.Result.UploadBytes
		}
		if infoHash == "" {
			infoHash = snap.Result.InfoHash
		}
		resumed = snap.Result.Resumed
	}
	errMsg := ""
	if snap.Err != nil {
		errMsg = snap.Err.Error()
	}

	t.mu.RLock()
	torrentData := append([]byte(nil), t.Request.TorrentData...)
	headers := cloneHeaders(t.Request.Headers)
	t.mu.RUnlock()

	return TaskRecord{
		GID:              snap.GID,
		URIs:             snap.URIs,
		Dir:              snap.Dir,
		Out:              snap.Out,
		OutPath:          outPath,
		Category:         snap.Category,
		Status:           snap.Status,
		TotalBytes:       total,
		CompletedBytes:   completed,
		ErrorMessage:     errMsg,
		Split:            snap.Split,
		MaxConnPerServer: snap.MaxConnPerServer,
		MinSplitSize:     snap.MinSplitSize,
		RateLimit:        snap.RateLimit,
		UploadLimit:      snap.UploadLimit,
		LowestSpeedLimit: snap.LowestSpeedLimit,
		UserAgent:        snap.UserAgent,
		Referer:          snap.Referer,
		Resumed:          resumed,
		InfoHash:         infoHash,
		TorrentData:      torrentData,
		SelectFile:       snap.SelectFile,
		UploadBytes:      upload,
		SeedRatio:        snap.SeedRatio,
		SeedTime:         snap.SeedTime,
		BTSequential:     snap.BTSequential,
		BTMaxPeers:       snap.BTMaxPeers,
		Checksum:         snap.Checksum,
		Headers:          headers,
		AllProxy:         snap.AllProxy,
		PackageID:        snap.PackageID,
		PackageName:      snap.PackageName,
	}
}

func (m *Manager) persistTask(t *Task) {
	if t == nil {
		return
	}
	if s := m.Store(); s != nil {
		defaultDir := engine.ExpandPath(m.client.ConfigSnapshot().Dir)
		_ = s.SaveTask(taskToRecord(t, defaultDir))
	}
}

// Add enqueues a new download task and starts it as soon as a concurrency slot is available.
func (m *Manager) Add(req Request) (*Task, error) {
	if len(req.URIs) == 0 && len(req.TorrentData) == 0 {
		return nil, fmt.Errorf("gdl: no URIs or torrent data provided")
	}
	gid := req.GID
	if gid == "" {
		gid = newGID()
	}
	req.Dir = engine.ExpandPath(req.Dir)
	req.Out = engine.ExpandPath(req.Out)
	if req.Category == "" {
		req.Category = m.matchCategory(req)
	}
	if req.Category != "" && req.Dir == "" {
		m.mu.RLock()
		if cat, ok := m.categories[req.Category]; ok && cat.Dir != "" {
			req.Dir = engine.ExpandPath(cat.Dir)
		}
		m.mu.RUnlock()
	}
	initStatus := StatusWaiting
	if req.Paused {
		initStatus = StatusPaused
	}
	task := &Task{
		GID:     gid,
		Request: req,
		Status:  initStatus,
		done:    make(chan struct{}),
	}

	effectiveDir := engine.ExpandPath(coalesceStr(req.Dir, m.client.ConfigSnapshot().Dir))
	if effectiveDir == "" {
		effectiveDir = "."
	}
	if len(req.TorrentData) > 0 {
		if meta, err := bt.ParseMetainfo(req.TorrentData); err == nil {
			inspected, _ := bt.InspectOfflineSnapshot(meta, effectiveDir, req.Out, req.SelectFile, req.IndexOut, 0, false)
			task.btSnap = &inspected
			task.Progress = Progress{
				Filename:       inspected.PrimaryPath,
				TotalBytes:     inspected.Total,
				CompletedBytes: inspected.Completed,
				InfoHash:       meta.InfoHash.Hex(),
				Bitfield:       inspected.Bitfield,
				NumPieces:      meta.NumPieces(),
				PieceLength:    meta.PieceLength,
			}
			if task.Request.Category == "" {
				task.Request.Category = m.matchCategoryFilename(meta.Name)
			}
		}
	} else if len(req.URIs) > 0 && bt.IsMagnet(req.URIs[0]) {
		if mag, err := bt.ParseMagnet(req.URIs[0]); err == nil {
			task.Progress = Progress{
				Filename:   coalesceStr(mag.DisplayName, mag.InfoHash.Hex()),
				TotalBytes: mag.ExactLength,
				InfoHash:   mag.InfoHash.Hex(),
			}
			if meta, _ := loadTorrentMeta(nil, effectiveDir, mag.InfoHash.Hex()); meta != nil {
				inspected, _ := bt.InspectOfflineSnapshot(meta, effectiveDir, req.Out, req.SelectFile, req.IndexOut, 0, false)
				task.btSnap = &inspected
				task.Progress.Filename = inspected.PrimaryPath
				task.Progress.TotalBytes = inspected.Total
				task.Progress.CompletedBytes = inspected.Completed
				task.Progress.Bitfield = inspected.Bitfield
				task.Progress.NumPieces = meta.NumPieces()
				task.Progress.PieceLength = meta.PieceLength
				if task.Request.Category == "" {
					task.Request.Category = m.matchCategoryFilename(meta.Name)
				}
			}
		}
	}

	m.mu.Lock()
	m.tasks[gid] = task
	m.order = append(m.order, gid)
	m.mu.Unlock()
	m.persistTask(task)

	if !req.Paused {
		m.startTask(task)
	}
	return task, nil
}

// AddURL is a convenience helper to enqueue a single URL with functional options.
func (m *Manager) AddURL(rawURL string, opts ...Option) (*Task, error) {
	req := Request{URIs: []string{rawURL}}
	for _, opt := range opts {
		opt(&req)
	}
	return m.Add(req)
}

// AddTorrent enqueues a BitTorrent download from raw .torrent bytes.
func (m *Manager) AddTorrent(torrentData []byte, opts ...Option) (*Task, error) {
	if len(torrentData) == 0 {
		return nil, fmt.Errorf("gdl: empty torrent data")
	}
	req := Request{TorrentData: append([]byte(nil), torrentData...)}
	for _, opt := range opts {
		opt(&req)
	}
	return m.Add(req)
}

// GetPeers returns connected BitTorrent peers for a task (used by aria2.getPeers).
func (m *Manager) GetPeers(gid string) ([]bt.PeerInfo, error) {
	m.mu.RLock()
	t, ok := m.tasks[gid]
	m.mu.RUnlock()
	if !ok {
		return nil, fmt.Errorf("gdl: GID %s not found", gid)
	}
	t.mu.RLock()
	sess := t.btSession
	t.mu.RUnlock()
	if sess == nil {
		return []bt.PeerInfo{}, nil
	}
	return sess.Snapshot().Peers, nil
}

// SelectFiles dynamically updates selected files for a BitTorrent task (aria2 --select-file syntax).
func (m *Manager) SelectFiles(gid, spec string) error {
	m.mu.RLock()
	t, ok := m.tasks[gid]
	m.mu.RUnlock()
	if !ok {
		return fmt.Errorf("gdl: GID %s not found", gid)
	}
	defaultDir := engine.ExpandPath(m.client.ConfigSnapshot().Dir)

	t.mu.Lock()
	t.Request.SelectFile = spec
	sess := t.btSession
	torrentData := append([]byte(nil), t.Request.TorrentData...)
	dir := t.Request.Dir
	out := t.Request.Out
	indexOut := t.Request.IndexOut
	infoHash := t.Progress.InfoHash
	if infoHash == "" && t.btSnap != nil {
		infoHash = t.btSnap.InfoHash
	}
	uploadBytes := t.Progress.UploadBytes
	if t.btSnap != nil && t.btSnap.Uploaded > uploadBytes {
		uploadBytes = t.btSnap.Uploaded
	}
	isComplete := t.Status == StatusComplete
	t.mu.Unlock()

	if sess != nil {
		if err := sess.SelectFiles(spec); err != nil {
			return err
		}
		snap := sess.Snapshot()
		t.mu.Lock()
		t.Progress.TotalBytes = snap.Total
		t.Progress.CompletedBytes = snap.Completed
		t.Progress.Bitfield = snap.Bitfield
		t.mu.Unlock()
		m.persistTask(t)
		return nil
	}

	effectiveDir := engine.ExpandPath(coalesceStr(dir, defaultDir))
	if effectiveDir == "" {
		effectiveDir = "."
	}
	if meta, _ := loadTorrentMeta(torrentData, effectiveDir, infoHash); meta != nil {
		if _, err := bt.ParseSelectFile(spec, len(meta.Files)); err != nil {
			return err
		}
		inspected, _ := bt.InspectOfflineSnapshot(meta, effectiveDir, out, spec, indexOut, uploadBytes, isComplete)
		t.mu.Lock()
		t.btSnap = &inspected
		t.Progress.TotalBytes = inspected.Total
		t.Progress.CompletedBytes = inspected.Completed
		t.Progress.Bitfield = inspected.Bitfield
		t.Progress.Filename = inspected.PrimaryPath
		t.mu.Unlock()
	} else {
		t.mu.Lock()
		if t.btSnap != nil && len(t.btSnap.Files) > 0 {
			sel, err := bt.ParseSelectFile(spec, len(t.btSnap.Files))
			if err != nil {
				t.mu.Unlock()
				return err
			}
			var total, comp int64
			for i := range t.btSnap.Files {
				t.btSnap.Files[i].Selected = sel[i]
				if sel[i] {
					total += t.btSnap.Files[i].Length
					comp += t.btSnap.Files[i].CompletedLength
				}
			}
			t.btSnap.Total = total
			t.btSnap.Completed = comp
			t.Progress.TotalBytes = total
			t.Progress.CompletedBytes = comp
		}
		t.mu.Unlock()
	}
	m.persistTask(t)
	return nil
}

func (m *Manager) startTask(task *Task) {
	task.mu.Lock()
	prevDone := task.runDone
	task.runGen++
	gen := task.runGen
	runDone := make(chan struct{})
	task.runDone = runDone
	tctx, tcancel := context.WithCancel(m.baseCtx)
	task.cancel = tcancel
	task.mu.Unlock()

	m.wg.Add(1)
	go func() {
		defer m.wg.Done()
		defer close(runDone)
		defer tcancel()

		// Wait for any previous run of this task to finish checkpointing (.gdl) and closing files
		// before starting a resumed run so Pause -> Unpause never races with state.Save.
		if prevDone != nil {
			<-prevDone
		}

		task.mu.Lock()
		if task.runGen != gen || task.Status == StatusPaused || task.Status == StatusRemoved {
			task.mu.Unlock()
			return
		}
		task.mu.Unlock()

		// Acquire concurrency slot (aborting promptly if paused/removed/shut down while waiting).
		if !m.acquireSlot(tctx) {
			task.mu.Lock()
			if task.runGen == gen && m.baseCtx.Err() != nil && task.Status == StatusWaiting {
				task.Status = StatusPaused
				task.Err = nil
				task.closeDone()
			}
			task.mu.Unlock()
			if m.baseCtx.Err() != nil {
				m.persistTask(task)
			}
			return
		}
		var semOnce sync.Once
		releaseSem := func() {
			semOnce.Do(func() { m.releaseSlot() })
		}
		defer releaseSem()

		task.mu.Lock()
		if task.runGen != gen || task.Status == StatusPaused || task.Status == StatusRemoved {
			task.mu.Unlock()
			return
		}
		task.Status = StatusActive
		isTorrent := isTorrentRequest(task.Request)
		if !isTorrent && task.Request.Out == "" && task.Progress.Filename != "" {
			task.Request.Out = task.Progress.Filename
		}
		req := task.Request
		initUp := task.Progress.UploadBytes
		if task.btSnap != nil && task.btSnap.Uploaded > initUp {
			initUp = task.btSnap.Uploaded
		}
		req.InitialUploaded = initUp
		task.mu.Unlock()
		m.persistTask(task)

		req.OnBTMetadata = func(torrentBytes []byte) {
			if len(torrentBytes) == 0 {
				return
			}
			task.mu.Lock()
			if task.runGen != gen {
				task.mu.Unlock()
				return
			}
			task.Request.TorrentData = append([]byte(nil), torrentBytes...)
			task.mu.Unlock()
			m.persistTask(task)
		}

		userOnProgress := req.OnProgress
		req.OnProgress = func(p Progress) {
			task.mu.Lock()
			if task.runGen != gen {
				task.mu.Unlock()
				return
			}
			task.Progress = p
			resolvedChanged := false
			if !isTorrent && task.Request.Out == "" && p.Filename != "" {
				task.Request.Out = p.Filename
				resolvedChanged = true
			}
			needCat := task.Request.Category == "" && p.Filename != ""
			task.mu.Unlock()

			if needCat {
				if cat := m.matchCategoryFilename(filepath.Base(p.Filename)); cat != "" {
					task.mu.Lock()
					if task.runGen == gen && task.Request.Category == "" {
						task.Request.Category = cat
						resolvedChanged = true
					}
					task.mu.Unlock()
				}
			}
			if resolvedChanged {
				m.persistTask(task)
			}
			if userOnProgress != nil {
				userOnProgress(p)
			}
			if m.client.cfg.Hooks.OnProgress != nil {
				m.client.cfg.Hooks.OnProgress(task.GID, p)
			}
		}

		if m.client.cfg.Hooks.OnStart != nil {
			m.client.cfg.Hooks.OnStart(task.GID, &req)
		}
		m.emitEvent("aria2.onDownloadStart", task.GID)

		req.OnBTSession = func(sess *bt.Session) {
			task.mu.Lock()
			if task.runGen == gen {
				task.btSession = sess
			}
			task.mu.Unlock()
		}
		userOnBTComplete := req.OnBTComplete
		req.OnBTComplete = func(btRes *Result) {
			if m.client.ConfigSnapshot().BTDetachSeedOnly {
				releaseSem()
			}
			if userOnBTComplete != nil {
				userOnBTComplete(btRes)
			}
			if m.client.cfg.Hooks.OnBTComplete != nil {
				m.client.cfg.Hooks.OnBTComplete(task.GID, btRes)
			}
		}

		var (
			res *Result
			err error
		)
		if req.CustomRunner != nil {
			res, err = req.CustomRunner(tctx, req.OnProgress)
		} else {
			res, err = m.client.Do(tctx, req)
		}
		tcancel()
		// Capture final BT snapshot before clearing live session reference.
		task.mu.Lock()
		if task.runGen == gen && task.btSession != nil {
			s := task.btSession.Snapshot()
			task.btSnap = &s
			task.btSession = nil
			task.Progress.UploadBytes = s.Uploaded
			if s.Total > 0 {
				task.Progress.TotalBytes = s.Total
				task.Progress.CompletedBytes = s.Completed
			}
			if s.InfoHash != "" {
				task.Progress.InfoHash = s.InfoHash
			}
			task.Progress.Bitfield = s.Bitfield
			task.Progress.NumPieces = s.NumPieces
			task.Progress.PieceLength = s.PieceLength
			if s.MetadataReady && s.PrimaryPath != "" {
				task.Progress.Filename = s.PrimaryPath
			}
		}
		task.mu.Unlock()

		task.mu.Lock()
		if task.runGen != gen {
			// Superseded by a newer Unpause/restart; do not clobber the newer run's state.
			task.mu.Unlock()
			return
		}
		if task.Status == StatusPaused {
			// Paused intentionally; leave task.done open so Unpause can resume it!
			task.Progress.Speed = 0
			task.Progress.ActiveConns = 0
			task.mu.Unlock()
			m.persistTask(task)
			if m.client.cfg.Hooks.OnPause != nil {
				m.client.cfg.Hooks.OnPause(task.GID)
			}
			m.emitEvent("aria2.onDownloadPause", task.GID)
			return
		}
		if task.Status == StatusRemoved {
			task.Err = context.Canceled
			task.closeDone()
			task.mu.Unlock()
			m.persistTask(task)
			m.trimStoppedResults()
			if m.client.cfg.Hooks.OnStop != nil {
				m.client.cfg.Hooks.OnStop(task.GID)
			}
			m.emitEvent("aria2.onDownloadStop", task.GID)
			return
		}
		if err != nil {
			if m.baseCtx.Err() != nil {
				// Graceful manager shutdown: checkpoint progress as paused so it resumes cleanly on restart.
				task.Status = StatusPaused
				task.Err = nil
				task.closeDone()
				task.mu.Unlock()
				m.persistTask(task)
				return
			}
			task.Status = StatusError
			task.Err = err
			task.closeDone()
			task.mu.Unlock()
			m.persistTask(task)
			m.trimStoppedResults()
			if m.client.cfg.Hooks.OnError != nil {
				m.client.cfg.Hooks.OnError(task.GID, err)
			}
			m.emitEvent("aria2.onDownloadError", task.GID)
			return
		}
		var completedCat string
		if res != nil && res.OutPath != "" && task.Request.Category == "" {
			task.mu.Unlock()
			completedCat = m.matchCategoryFilename(filepath.Base(res.OutPath))
			task.mu.Lock()
			if task.runGen != gen {
				task.mu.Unlock()
				return
			}
		}
		if !isTorrent && res != nil && res.OutPath != "" && task.Request.Out == "" {
			task.Request.Out = filepath.Base(res.OutPath)
		}
		if completedCat != "" && task.Request.Category == "" {
			task.Request.Category = completedCat
		}
		task.Status = StatusComplete
		task.Result = res
		task.Progress.CompletedBytes = res.TotalBytes
		task.Progress.TotalBytes = res.TotalBytes
		task.closeDone()
		task.mu.Unlock()
		m.persistTask(task)
		m.trimStoppedResults()

		if m.client.cfg.Hooks.OnComplete != nil {
			m.client.cfg.Hooks.OnComplete(task.GID, res)
		}
		m.emitEvent("aria2.onDownloadComplete", task.GID)
	}()
}

func cloneHeaders(h http.Header) http.Header {
	if len(h) == 0 {
		return nil
	}
	out := make(http.Header, len(h))
	for k, vals := range h {
		out[k] = append([]string(nil), vals...)
	}
	return out
}

// RetryTask clones an existing task's request (including TorrentData and options)
// and enqueues it as a fresh active/waiting download with a new GID.
func (m *Manager) RetryTask(gid string) (*Task, error) {
	m.mu.RLock()
	orig, ok := m.tasks[gid]
	m.mu.RUnlock()
	if !ok {
		return nil, fmt.Errorf("GID %s not found", gid)
	}
	orig.mu.RLock()
	req := orig.Request
	req.GID = ""
	req.Paused = false
	req.URIs = append([]string(nil), req.URIs...)
	req.TorrentData = append([]byte(nil), req.TorrentData...)
	req.Headers = cloneHeaders(req.Headers)
	req.BTTracker = append([]string(nil), req.BTTracker...)
	req.BTExcludeTracker = append([]string(nil), req.BTExcludeTracker...)
	if len(req.IndexOut) > 0 {
		cp := make(map[int]string, len(req.IndexOut))
		for k, v := range req.IndexOut {
			cp[k] = v
		}
		req.IndexOut = cp
	}
	if req.Continue != nil {
		v := *req.Continue
		req.Continue = &v
	}
	if req.AllowOverwrite != nil {
		v := *req.AllowOverwrite
		req.AllowOverwrite = &v
	}
	if req.AutoFileRename != nil {
		v := *req.AutoFileRename
		req.AutoFileRename = &v
	}
	if req.RemoveControl != nil {
		v := *req.RemoveControl
		req.RemoveControl = &v
	}
	if req.SeedRatio != nil {
		v := *req.SeedRatio
		req.SeedRatio = &v
	}
	if req.SeedTime != nil {
		v := *req.SeedTime
		req.SeedTime = &v
	}
	if req.BTSequential != nil {
		v := *req.BTSequential
		req.BTSequential = &v
	}
	if req.EnableDHT != nil {
		v := *req.EnableDHT
		req.EnableDHT = &v
	}
	if req.EnablePEX != nil {
		v := *req.EnablePEX
		req.EnablePEX = &v
	}
	if req.EnableLPD != nil {
		v := *req.EnableLPD
		req.EnableLPD = &v
	}
	req.OnProgress = nil
	req.OnBTSession = nil
	req.OnBTComplete = nil
	req.OnBTMetadata = nil
	orig.mu.RUnlock()
	return m.Add(req)
}

// Pause pauses an active or waiting task (checkpointing progress for resume).
func (m *Manager) Pause(gid string) error {
	m.mu.RLock()
	task, ok := m.tasks[gid]
	m.mu.RUnlock()
	if !ok {
		return fmt.Errorf("GID %s not found", gid)
	}
	task.mu.Lock()
	if task.Status == StatusActive || task.Status == StatusWaiting {
		task.Status = StatusPaused
		task.Progress.Speed = 0
		task.Progress.ActiveConns = 0
		if task.cancel != nil {
			task.cancel()
		}
	}
	task.mu.Unlock()
	m.persistTask(task)
	return nil
}

// Unpause resumes a paused task with Continue=true.
func (m *Manager) Unpause(gid string) error {
	m.mu.RLock()
	task, ok := m.tasks[gid]
	m.mu.RUnlock()
	if !ok {
		return fmt.Errorf("GID %s not found", gid)
	}
	task.mu.Lock()
	if task.Status != StatusPaused && task.Status != StatusError && task.Status != StatusRemoved {
		task.mu.Unlock()
		return nil
	}
	if task.Status == StatusError || task.Status == StatusRemoved {
		task.Err = nil
		task.done = make(chan struct{})
		task.doneOnce = sync.Once{}
	}
	cont := true
	task.Request.Continue = &cont
	task.Status = StatusWaiting
	task.mu.Unlock()
	m.startTask(task)
	return nil
}

// Remove cancels and marks a task as removed.
func (m *Manager) Remove(gid string) error {
	m.mu.RLock()
	task, ok := m.tasks[gid]
	m.mu.RUnlock()
	if !ok {
		return fmt.Errorf("GID %s not found", gid)
	}
	task.mu.Lock()
	prev := task.Status
	task.Status = StatusRemoved
	if task.cancel != nil {
		task.cancel()
	}
	if prev == StatusPaused {
		task.Err = context.Canceled
		task.closeDone()
	}
	task.mu.Unlock()
	m.persistTask(task)
	return nil
}

// DeleteTask cancels (if active/waiting/paused), removes a task from memory and persistent storage,
// and optionally deletes its downloaded/partial file and .gdl/.aria2 control files from disk.
func (m *Manager) DeleteTask(gid string, deleteFiles bool) error {
	m.mu.RLock()
	task, ok := m.tasks[gid]
	m.mu.RUnlock()
	if !ok {
		return fmt.Errorf("GID %s not found", gid)
	}

	task.mu.Lock()
	runDone := task.runDone
	if task.Status == StatusActive || task.Status == StatusWaiting || task.Status == StatusPaused {
		task.Status = StatusRemoved
		if task.cancel != nil {
			task.cancel()
		}
		task.Err = context.Canceled
		task.closeDone()
	}
	task.mu.Unlock()

	// Wait for any active worker goroutine to finish closing files and checkpointing
	// so we never race with file deletion or leave stale .gdl sidecars behind.
	if runDone != nil {
		<-runDone
	}

	if deleteFiles {
		snap := task.Snapshot()
		defaultDir := engine.ExpandPath(m.client.ConfigSnapshot().Dir)
		effectiveDir := engine.ExpandPath(coalesceStr(snap.Dir, defaultDir))
		if effectiveDir == "" {
			effectiveDir = "."
		}
		if snap.IsTorrent {
			cleanBase := filepath.Clean(effectiveDir)
			var infoHash, rootDir string
			var filePaths []string
			infoHash = snap.InfoHash
			if snap.BTSnapshot != nil && len(snap.BTSnapshot.Files) > 0 {
				if infoHash == "" {
					infoHash = snap.BTSnapshot.InfoHash
				}
				rootDir = snap.BTSnapshot.PrimaryPath
				for _, f := range snap.BTSnapshot.Files {
					if f.Path != "" {
						filePaths = append(filePaths, f.Path)
					}
				}
			}
			task.mu.RLock()
			torrentData := append([]byte(nil), task.Request.TorrentData...)
			indexOut := task.Request.IndexOut
			task.mu.RUnlock()
			if len(filePaths) == 0 {
				if meta, _ := loadTorrentMeta(torrentData, effectiveDir, infoHash); meta != nil {
					if infoHash == "" {
						infoHash = meta.InfoHash.Hex()
					}
					fp, primary := bt.ResolveStoragePaths(meta, effectiveDir, snap.Out, indexOut)
					filePaths = fp
					if meta.IsMultiFile {
						rootDir = primary
					}
				}
			} else if len(filePaths) == 1 && filepath.Clean(rootDir) == filepath.Clean(filePaths[0]) {
				// Single-file torrent: rootDir is the file itself, not a directory to prune.
				rootDir = ""
			}
			if infoHash != "" {
				removeResumeFiles(effectiveDir, infoHash)
				savedMeta := filepath.Join(effectiveDir, infoHash+".torrent")
				if _, err := os.Stat(savedMeta); err == nil && !isSameFileAsURI(savedMeta, snap.URIs) {
					_ = os.Remove(savedMeta)
				}
			}
			if len(filePaths) > 0 {
				for _, fp := range filePaths {
					_ = os.Remove(fp)
					_ = state.RemoveAll(fp)
				}
				if rootDir != "" {
					cleanRoot := filepath.Clean(rootDir)
					for _, fp := range filePaths {
						pruneEmptyDirsUpTo(filepath.Dir(fp), cleanRoot, cleanBase)
					}
				}
			} else if outPath := resolveOutPathFor(snap, defaultDir); outPath != "" && filepath.Clean(outPath) != cleanBase {
				_ = os.Remove(outPath)
				_ = state.RemoveAll(outPath)
			}
		} else if outPath := resolveOutPathFor(snap, defaultDir); outPath != "" {
			_ = os.Remove(outPath)
			_ = state.RemoveAll(outPath)
		}
	}

	m.mu.Lock()
	delete(m.tasks, gid)
	kept := m.order[:0]
	for _, id := range m.order {
		if id != gid {
			kept = append(kept, id)
		}
	}
	m.order = kept
	st := m.store
	m.mu.Unlock()

	if st != nil {
		_ = st.DeleteTask(gid)
	}
	return nil
}

func isSameFileAsURI(savedMeta string, uris []string) bool {
	if len(uris) == 0 {
		return false
	}
	src := strings.TrimSpace(uris[0])
	if src == "" || bt.IsMagnet(src) || strings.HasPrefix(strings.ToLower(src), "http://") || strings.HasPrefix(strings.ToLower(src), "https://") {
		return false
	}
	src = engine.ExpandPath(src)
	if fi1, err1 := os.Stat(savedMeta); err1 == nil {
		if fi2, err2 := os.Stat(src); err2 == nil && os.SameFile(fi1, fi2) {
			return true
		}
	}
	abs1, err1 := filepath.Abs(savedMeta)
	abs2, err2 := filepath.Abs(src)
	return err1 == nil && err2 == nil && filepath.Clean(abs1) == filepath.Clean(abs2)
}

func pruneEmptyDirsUpTo(dir, cleanRoot, cleanBase string) {
	cur := filepath.Clean(dir)
	for {
		if cur == cleanBase || cur == "." || cur == string(os.PathSeparator) || cur == filepath.Dir(cur) {
			return
		}
		if err := os.Remove(cur); err != nil {
			return
		}
		if cur == cleanRoot {
			return
		}
		next := filepath.Dir(cur)
		if next == cur {
			return
		}
		cur = next
	}
}

func joinIfNotPrefixed(dir, p string) string {
	if p == "" {
		return ""
	}
	if filepath.IsAbs(p) {
		return p
	}
	cleanDir := filepath.Clean(dir)
	if dir == "" || cleanDir == "." {
		return p
	}
	cleanP := filepath.Clean(p)
	if cleanP == cleanDir || strings.HasPrefix(cleanP, cleanDir+string(os.PathSeparator)) {
		return p
	}
	return filepath.Join(dir, p)
}

func resolveOutPathFor(snap TaskSnapshot, defaultDir string) string {
	defaultDir = engine.ExpandPath(defaultDir)
	dir := engine.ExpandPath(coalesceStr(snap.Dir, defaultDir))
	if snap.Result != nil && snap.Result.OutPath != "" {
		return engine.ExpandPath(snap.Result.OutPath)
	}
	if snap.IsTorrent {
		if snap.BTSnapshot != nil && snap.BTSnapshot.PrimaryPath != "" {
			return snap.BTSnapshot.PrimaryPath
		}
		if snap.Progress.Filename != "" {
			return joinIfNotPrefixed(dir, engine.ExpandPath(snap.Progress.Filename))
		}
		return ""
	}
	if out := engine.ExpandPath(strings.TrimSpace(snap.Out)); out != "" {
		if filepath.IsAbs(out) || dir == "" {
			return out
		}
		return filepath.Join(dir, out)
	}
	if fn := engine.ExpandPath(strings.TrimSpace(snap.Progress.Filename)); fn != "" {
		return joinIfNotPrefixed(dir, fn)
	}
	var name string
	if len(snap.URIs) > 0 {
		if u, err := url.Parse(snap.URIs[0]); err == nil && u.Path != "" {
			base := path.Base(u.Path)
			if base != "" && base != "/" && base != "." {
				if unescaped, uerr := url.PathUnescape(base); uerr == nil && unescaped != "" {
					base = unescaped
				}
				name = base
			}
		}
	}
	if name == "" {
		return ""
	}
	if filepath.IsAbs(name) || dir == "" {
		return name
	}
	return filepath.Join(dir, name)
}

// ResolveOutPath returns the canonical on-disk output path for snap without double-joining dir.
func (m *Manager) ResolveOutPath(snap TaskSnapshot) string {
	defaultDir := engine.ExpandPath(m.client.ConfigSnapshot().Dir)
	return resolveOutPathFor(snap, defaultDir)
}

func (m *Manager) populateFileMissing(snap *TaskSnapshot) {
	if snap.Status != StatusComplete && !(snap.Status == StatusPaused && snap.Progress.CompletedBytes > 0) {
		return
	}
	if snap.IsTorrent && snap.BTSnapshot != nil && len(snap.BTSnapshot.Files) > 0 {
		selectedCount := 0
		missingSelected := 0
		completedSelectedCount := 0
		missingCompletedSelected := 0
		for _, f := range snap.BTSnapshot.Files {
			if !f.Selected || f.Length <= 0 {
				continue
			}
			selectedCount++
			_, err := os.Stat(f.Path)
			isMissing := errors.Is(err, os.ErrNotExist)
			if isMissing {
				missingSelected++
			}
			if f.CompletedLength > 0 {
				completedSelectedCount++
				if isMissing {
					missingCompletedSelected++
				}
			}
		}
		if snap.Status == StatusComplete {
			if missingSelected > 0 {
				snap.FileMissing = true
			}
			return
		}
		// StatusPaused: flag missing if any selected file with downloaded bytes is gone,
		// or (when per-file progress is unavailable) if all selected files are gone.
		if missingCompletedSelected > 0 || (completedSelectedCount == 0 && selectedCount > 0 && missingSelected == selectedCount) {
			snap.FileMissing = true
		}
		return
	}
	outPath := m.ResolveOutPath(*snap)
	if outPath == "" {
		return
	}
	if _, err := os.Stat(outPath); errors.Is(err, os.ErrNotExist) {
		snap.FileMissing = true
	}
}

// Get returns a snapshot of a task by GID.
func (m *Manager) Get(gid string) (TaskSnapshot, bool) {
	m.mu.RLock()
	task, ok := m.tasks[gid]
	m.mu.RUnlock()
	if !ok {
		return TaskSnapshot{}, false
	}
	snap := task.Snapshot()
	m.populateFileMissing(&snap)
	return snap, true
}

// ListByStatus returns snapshots of tasks matching any of the provided statuses.
func (m *Manager) ListByStatus(statuses ...Status) []TaskSnapshot {
	want := make(map[Status]bool, len(statuses))
	for _, s := range statuses {
		want[s] = true
	}
	m.mu.RLock()
	var out []TaskSnapshot
	for _, gid := range m.order {
		snap := m.tasks[gid].Snapshot()
		if len(want) == 0 || want[snap.Status] {
			out = append(out, snap)
		}
	}
	m.mu.RUnlock()
	for i := range out {
		m.populateFileMissing(&out[i])
	}
	return out
}

// PruneMissing removes completed tasks whose output files are missing from disk
// (from both memory and the attached store) and reconciles paused tasks whose
// partial files were deleted from disk by cleaning orphaned control files and
// resetting their completed progress to zero. Returns the number of removed tasks.
func (m *Manager) PruneMissing() int {
	m.mu.RLock()
	tasks := make([]*Task, 0, len(m.order))
	for _, gid := range m.order {
		if t, ok := m.tasks[gid]; ok {
			tasks = append(tasks, t)
		}
	}
	st := m.store
	m.mu.RUnlock()

	toRemove := make(map[string]struct{})
	var reconciled []TaskRecord
	defaultDir := engine.ExpandPath(m.client.ConfigSnapshot().Dir)

	for _, t := range tasks {
		snap := t.Snapshot()
		if snap.IsTorrent {
			m.populateFileMissing(&snap)
			if !snap.FileMissing {
				continue
			}
			switch snap.Status {
			case StatusComplete:
				toRemove[snap.GID] = struct{}{}
			case StatusPaused:
				if snap.Progress.CompletedBytes > 0 {
					effectiveDir := engine.ExpandPath(coalesceStr(snap.Dir, defaultDir))
					if effectiveDir == "" {
						effectiveDir = "."
					}
					t.mu.RLock()
					torrentData := append([]byte(nil), t.Request.TorrentData...)
					indexOut := t.Request.IndexOut
					t.mu.RUnlock()
					meta, _ := loadTorrentMeta(torrentData, effectiveDir, snap.InfoHash)
					if meta != nil {
						inspected, _ := bt.InspectOfflineSnapshot(meta, effectiveDir, snap.Out, snap.SelectFile, indexOut, snap.Progress.UploadBytes, false)
						if inspected.Completed == 0 {
							removeResumeFiles(effectiveDir, meta.InfoHash.Hex())
						}
						t.mu.Lock()
						if t.Status == StatusPaused {
							t.btSnap = &inspected
							t.Progress.CompletedBytes = inspected.Completed
							t.Progress.TotalBytes = inspected.Total
							t.Progress.Bitfield = inspected.Bitfield
							t.Progress.Filename = inspected.PrimaryPath
							t.mu.Unlock()
							reconciled = append(reconciled, taskToRecord(t, defaultDir))
						} else {
							t.mu.Unlock()
						}
					} else {
						removeResumeFiles(effectiveDir, snap.InfoHash)
						t.mu.Lock()
						if t.Status == StatusPaused {
							t.Progress.CompletedBytes = 0
							t.mu.Unlock()
							reconciled = append(reconciled, taskToRecord(t, defaultDir))
						} else {
							t.mu.Unlock()
						}
					}
				}
			}
			continue
		}
		outPath := resolveOutPathFor(snap, defaultDir)
		if outPath == "" {
			continue
		}
		if _, err := os.Stat(outPath); !errors.Is(err, os.ErrNotExist) {
			continue
		}
		switch snap.Status {
		case StatusComplete:
			toRemove[snap.GID] = struct{}{}
		case StatusPaused:
			if snap.Progress.CompletedBytes > 0 {
				_ = state.RemoveAll(outPath)
				t.mu.Lock()
				if t.Status == StatusPaused {
					t.Progress.CompletedBytes = 0
					t.mu.Unlock()
					reconciled = append(reconciled, taskToRecord(t, defaultDir))
				} else {
					t.mu.Unlock()
				}
			}
		}
	}

	var removedGIDs []string
	if len(toRemove) > 0 {
		m.mu.Lock()
		kept := m.order[:0]
		for _, gid := range m.order {
			if _, drop := toRemove[gid]; drop {
				if t, ok := m.tasks[gid]; ok {
					t.mu.RLock()
					isComplete := t.Status == StatusComplete
					t.mu.RUnlock()
					if isComplete {
						delete(m.tasks, gid)
						removedGIDs = append(removedGIDs, gid)
						continue
					}
				}
			}
			kept = append(kept, gid)
		}
		m.order = kept
		m.mu.Unlock()
	}

	if st != nil {
		for _, gid := range removedGIDs {
			_ = st.DeleteTask(gid)
		}
		for _, rec := range reconciled {
			_ = st.SaveTask(rec)
		}
	}
	return len(removedGIDs)
}

// PurgeStopped removes completed/errored/removed tasks from memory.
func (m *Manager) PurgeStopped() {
	m.mu.Lock()
	defer m.mu.Unlock()
	kept := m.order[:0]
	for _, gid := range m.order {
		t := m.tasks[gid]
		t.mu.RLock()
		st := t.Status
		t.mu.RUnlock()
		if st == StatusComplete || st == StatusError || st == StatusRemoved {
			delete(m.tasks, gid)
		} else {
			kept = append(kept, gid)
		}
	}
	m.order = kept
	if m.store != nil {
		_ = m.store.PurgeStopped()
	}
}

// PauseAll pauses all active or waiting tasks.
func (m *Manager) PauseAll() {
	m.mu.RLock()
	gids := append([]string(nil), m.order...)
	m.mu.RUnlock()
	for _, gid := range gids {
		_ = m.Pause(gid)
	}
}

// UnpauseAll resumes all paused tasks.
func (m *Manager) UnpauseAll() {
	m.mu.RLock()
	gids := append([]string(nil), m.order...)
	m.mu.RUnlock()
	for _, gid := range gids {
		_ = m.Unpause(gid)
	}
}

// RemoveResult removes a single completed/errored/removed task from memory.
func (m *Manager) RemoveResult(gid string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	t, ok := m.tasks[gid]
	if !ok {
		return fmt.Errorf("GID %s not found", gid)
	}
	t.mu.RLock()
	st := t.Status
	t.mu.RUnlock()
	if st != StatusComplete && st != StatusError && st != StatusRemoved {
		return fmt.Errorf("GID %s is not stopped", gid)
	}
	delete(m.tasks, gid)
	kept := m.order[:0]
	for _, id := range m.order {
		if id != gid {
			kept = append(kept, id)
		}
	}
	m.order = kept
	if m.store != nil {
		_ = m.store.DeleteTask(gid)
	}
	return nil
}

// UpdateTaskOption updates mutable per-download options (e.g. max-download-limit, out, dir).
func (m *Manager) UpdateTaskOption(gid string, fn func(*Request)) error {
	m.mu.RLock()
	task, ok := m.tasks[gid]
	m.mu.RUnlock()
	if !ok {
		return fmt.Errorf("GID %s not found", gid)
	}
	task.mu.Lock()
	fn(&task.Request)
	sess := task.btSession
	dl := task.Request.RateLimit
	ul := task.Request.UploadLimit
	seq := task.Request.BTSequential
	pri := task.Request.BTPrioritizePiece
	task.mu.Unlock()
	if sess != nil {
		cfg := m.client.ConfigSnapshot()
		if dl <= 0 {
			dl = cfg.DefaultRateLimit
		}
		if dl <= 0 {
			dl = cfg.GlobalRateLimit
		}
		if ul <= 0 {
			ul = cfg.GlobalUploadLimit
		}
		sess.SetMaxDownloadSpeed(dl)
		sess.SetMaxUploadSpeed(ul)
		if seq != nil {
			sess.SetSequential(*seq)
		} else {
			sess.SetSequential(cfg.BTSequential)
		}
		if pri != "" {
			sess.SetPrioritizePiece(pri)
		}
	}
	m.persistTask(task)
	return nil
}

// SyncGlobalRateLimits propagates updated global download/upload speed caps
// to active BitTorrent sessions whose per-task limits are unlimited (0).
func (m *Manager) SyncGlobalRateLimits() {
	cfg := m.client.ConfigSnapshot()
	m.mu.RLock()
	tasks := make([]*Task, 0, len(m.order))
	for _, gid := range m.order {
		if t, ok := m.tasks[gid]; ok {
			tasks = append(tasks, t)
		}
	}
	m.mu.RUnlock()
	for _, t := range tasks {
		t.mu.RLock()
		sess := t.btSession
		dl := t.Request.RateLimit
		ul := t.Request.UploadLimit
		t.mu.RUnlock()
		if sess == nil {
			continue
		}
		if dl <= 0 {
			dl = cfg.GlobalRateLimit
		}
		if ul <= 0 {
			ul = cfg.GlobalUploadLimit
		}
		sess.SetMaxDownloadSpeed(dl)
		sess.SetMaxUploadSpeed(ul)
	}
}

// EditTask updates editable parameters on a paused, waiting, errored, or removed download.
// Active and completed downloads cannot be edited, and output filename (Out) is immutable.
func (m *Manager) EditTask(gid string, edit TaskEdit) error {
	m.mu.RLock()
	task, ok := m.tasks[gid]
	m.mu.RUnlock()
	if !ok {
		return fmt.Errorf("GID %s not found", gid)
	}
	task.mu.Lock()
	switch task.Status {
	case StatusActive:
		task.mu.Unlock()
		return fmt.Errorf("cannot edit active download; pause it first")
	case StatusComplete:
		task.mu.Unlock()
		return fmt.Errorf("cannot edit completed download")
	}
	if edit.URIs != nil {
		cleaned := make([]string, 0, len(edit.URIs))
		for _, u := range edit.URIs {
			if u = strings.TrimSpace(u); u != "" {
				cleaned = append(cleaned, u)
			}
		}
		if len(cleaned) == 0 && len(task.Request.TorrentData) == 0 {
			task.mu.Unlock()
			return fmt.Errorf("at least one URI is required")
		}
		if len(cleaned) > 0 || len(task.Request.TorrentData) == 0 {
			task.Request.URIs = cleaned
		}
	}
	if edit.Category != nil {
		task.Request.Category = strings.TrimSpace(*edit.Category)
	}
	if edit.Split != nil {
		task.Request.Split = *edit.Split
	}
	if edit.MaxConnPerServer != nil {
		task.Request.MaxConnPerServer = *edit.MaxConnPerServer
	}
	if edit.MinSplitSize != nil {
		task.Request.MinSplitSize = *edit.MinSplitSize
	}
	if edit.RateLimit != nil {
		task.Request.RateLimit = *edit.RateLimit
	}
	if edit.UploadLimit != nil {
		task.Request.UploadLimit = *edit.UploadLimit
	}
	if edit.LowestSpeedLimit != nil {
		task.Request.LowestSpeedLimit = *edit.LowestSpeedLimit
	}
	if edit.UserAgent != nil {
		task.Request.UserAgent = *edit.UserAgent
	}
	if edit.Referer != nil {
		task.Request.Referer = *edit.Referer
	}
	if edit.SeedRatio != nil {
		v := *edit.SeedRatio
		task.Request.SeedRatio = &v
	}
	if edit.SeedTime != nil {
		v := *edit.SeedTime
		task.Request.SeedTime = &v
	}
	if edit.BTSequential != nil {
		v := *edit.BTSequential
		task.Request.BTSequential = &v
	}
	task.mu.Unlock()
	m.persistTask(task)
	return nil
}

// ListCategories returns all configured download categories sorted by name.
func (m *Manager) ListCategories() []Category {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]Category, 0, len(m.categories))
	for _, c := range m.categories {
		out = append(out, c)
	}
	sort.Slice(out, func(i, j int) bool {
		return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name)
	})
	return out
}

// matchCategory auto-detects a category from req.Out or the first URI's filename extension.
func (m *Manager) matchCategory(req Request) string {
	filename := strings.TrimSpace(req.Out)
	if filename == "" && len(req.URIs) > 0 {
		if u, err := url.Parse(req.URIs[0]); err == nil && u.Path != "" {
			filename = path.Base(u.Path)
		}
	}
	return m.matchCategoryFilename(filename)
}

// matchCategoryFilename auto-detects a category from a resolved filename's extension.
func (m *Manager) matchCategoryFilename(filename string) string {
	filename = strings.TrimSpace(filename)
	if filename == "" {
		return ""
	}
	ext := strings.ToLower(strings.TrimPrefix(filepath.Ext(filename), "."))
	if ext == "" {
		return ""
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	names := make([]string, 0, len(m.categories))
	for name := range m.categories {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		cat := m.categories[name]
		for _, ce := range cat.Extensions {
			if ce == ext {
				return cat.Name
			}
		}
	}
	return ""
}

// SaveCategory creates or updates a download category in memory and in the attached Store.
func (m *Manager) SaveCategory(cat Category) error {
	cat.Name = strings.TrimSpace(cat.Name)
	cat.Dir = engine.ExpandPath(strings.TrimSpace(cat.Dir))
	cat.Color = strings.TrimSpace(cat.Color)
	cat.Extensions = normalizeExtensions(cat.Extensions)
	if cat.Name == "" {
		return fmt.Errorf("category name is required")
	}
	m.mu.Lock()
	m.categories[cat.Name] = cat
	st := m.store
	m.mu.Unlock()
	if st != nil {
		return st.SaveCategory(cat)
	}
	return nil
}

// DeleteCategory removes a download category by name from memory and the attached Store.
func (m *Manager) DeleteCategory(name string) error {
	name = strings.TrimSpace(name)
	if name == "" {
		return fmt.Errorf("category name is required")
	}
	m.mu.Lock()
	delete(m.categories, name)
	st := m.store
	m.mu.Unlock()
	if st != nil {
		return st.DeleteCategory(name)
	}
	return nil
}

// GlobalStat returns aggregate speed and task counts.
func (m *Manager) GlobalStat() GlobalStat {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var gs GlobalStat
	for _, gid := range m.order {
		snap := m.tasks[gid].Snapshot()
		switch snap.Status {
		case StatusActive:
			gs.NumActive++
			gs.DownloadSpeed += snap.Progress.Speed
			gs.UploadSpeed += snap.Progress.UploadSpeed
		case StatusWaiting, StatusPaused:
			gs.NumWaiting++
		default:
			gs.NumStopped++
		}
	}
	return gs
}

// WaitAll blocks until all currently enqueued tasks finish.
func (m *Manager) WaitAll() {
	m.wg.Wait()
}

func (m *Manager) trimStoppedResults() {
	cfg := m.client.ConfigSnapshot()
	if cfg.KeepUnfinishedDownloadResult && cfg.MaxDownloadResult < 0 {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if !cfg.KeepUnfinishedDownloadResult {
		kept := m.order[:0]
		for _, gid := range m.order {
			t := m.tasks[gid]
			t.mu.RLock()
			st := t.Status
			t.mu.RUnlock()
			if st == StatusError || st == StatusRemoved {
				delete(m.tasks, gid)
				continue
			}
			kept = append(kept, gid)
		}
		m.order = kept
	}
	if cfg.MaxDownloadResult >= 0 {
		var stopped []string
		for _, gid := range m.order {
			t := m.tasks[gid]
			t.mu.RLock()
			st := t.Status
			t.mu.RUnlock()
			if st == StatusComplete || st == StatusError || st == StatusRemoved {
				stopped = append(stopped, gid)
			}
		}
		if excess := len(stopped) - cfg.MaxDownloadResult; excess > 0 {
			drop := make(map[string]struct{}, excess)
			for i := 0; i < excess; i++ {
				drop[stopped[i]] = struct{}{}
				delete(m.tasks, stopped[i])
			}
			kept := m.order[:0]
			for _, gid := range m.order {
				if _, ok := drop[gid]; !ok {
					kept = append(kept, gid)
				}
			}
			m.order = kept
		}
	}
}

// SaveSession writes unfinished (waiting/active/paused/error) downloads in aria2c -i input format.
func (m *Manager) SaveSession(path string) error {
	if path == "" {
		return nil
	}
	cfg := m.client.ConfigSnapshot()
	statuses := []Status{StatusWaiting, StatusActive, StatusPaused, StatusError}
	if cfg.ForceSave {
		statuses = append(statuses, StatusComplete, StatusRemoved)
	}
	snaps := m.ListByStatus(statuses...)
	var sb strings.Builder
	for _, s := range snaps {
		if !cfg.SaveNotFound && s.Err != nil {
			errLow := strings.ToLower(s.Err.Error())
			if strings.Contains(errLow, "404") || strings.Contains(errLow, "not found") {
				continue
			}
		}
		sb.WriteString(strings.Join(s.URIs, "\t"))
		sb.WriteByte('\n')
		if s.Dir != "" {
			fmt.Fprintf(&sb, "  dir=%s\n", s.Dir)
		}
		if s.Out != "" {
			fmt.Fprintf(&sb, "  out=%s\n", s.Out)
		}
	}
	return os.WriteFile(path, []byte(sb.String()), 0o644)
}

// Shutdown cancels all active tasks and waits for workers to checkpoint and exit.
// It is safe to call more than once.
func (m *Manager) Shutdown() {
	m.shutdownOnce.Do(func() {
		m.cancel()
		m.wg.Wait()
		m.client.Close()
	})
}
