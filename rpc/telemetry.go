package rpc

import (
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/divyam234/gdl"
	"github.com/divyam234/gdl/bt"
	"github.com/divyam234/gdl/state"
)

var serverStartTime = time.Now()

type telemetryResponse struct {
	DownloadSpeed   int64          `json:"downloadSpeed"`
	UploadSpeed     int64          `json:"uploadSpeed"`
	NumActive       int            `json:"numActive"`
	NumWaiting      int            `json:"numWaiting"`
	NumStopped      int            `json:"numStopped"`
	MemAllocBytes   uint64         `json:"memAllocBytes"`
	MemSysBytes     uint64         `json:"memSysBytes"`
	RSSBytes        uint64         `json:"rssBytes"`
	Goroutines      int            `json:"goroutines"`
	GOMAXPROCS      int            `json:"gomaxprocs"`
	NumCPU          int            `json:"numCPU"`
	UptimeSec       int64          `json:"uptimeSec"`
	HostConnections map[string]int `json:"hostConnections"`
	TotalConns      int            `json:"totalConns"`
	PersistenceMode string         `json:"persistenceMode"`
}

type segmentBlock struct {
	Index  int    `json:"index"`
	Start  int64  `json:"start"`
	End    int64  `json:"end"`
	Status string `json:"status"` // "completed" | "active" | "pending"
}

type taskDetailResponse struct {
	GID              string            `json:"gid"`
	Status           string            `json:"status"`
	URIs             []string          `json:"uris"`
	Dir              string            `json:"dir"`
	EffectiveDir     string            `json:"effectiveDir,omitempty"`
	Out              string            `json:"out"`
	OutPath          string            `json:"outPath"`
	Category         string            `json:"category,omitempty"`
	TotalLength      int64             `json:"totalLength"`
	CompletedLength  int64             `json:"completedLength"`
	DownloadSpeed    int64             `json:"downloadSpeed"`
	Connections      int               `json:"connections"`
	Split            int               `json:"split"`
	MaxConnPerServer int               `json:"maxConnPerServer"`
	MinSplitSize     int64             `json:"minSplitSize"`
	RateLimit        int64             `json:"rateLimit"`
	UploadLimit      int64             `json:"uploadLimit,omitempty"`
	LowestSpeedLimit int64             `json:"lowestSpeedLimit"`
	UserAgent        string            `json:"userAgent,omitempty"`
	Referer          string            `json:"referer,omitempty"`
	Checksum         string            `json:"checksum"`
	ErrorMessage     string            `json:"errorMessage,omitempty"`
	Resumed          bool              `json:"resumed"`
	FileMissing      bool              `json:"fileMissing,omitempty"`
	Segments         []segmentBlock    `json:"segments"`
	Mirrors          []gdl.MirrorStats `json:"mirrors"`
	IsTorrent        bool               `json:"isTorrent,omitempty"`
	InfoHash         string             `json:"infoHash,omitempty"`
	UploadLength     int64              `json:"uploadLength,omitempty"`
	UploadSpeed      int64              `json:"uploadSpeed,omitempty"`
	NumSeeders       int                `json:"numSeeders,omitempty"`
	Seeder           bool               `json:"seeder,omitempty"`
	Bitfield         string             `json:"bitfield,omitempty"`
	NumPieces        int                `json:"numPieces,omitempty"`
	PieceLength      int64              `json:"pieceLength,omitempty"`
	SelectFile       string             `json:"selectFile,omitempty"`
	SeedRatio        *float64           `json:"seedRatio,omitempty"`
	SeedTime         *float64           `json:"seedTime,omitempty"`
	BTSequential     *bool              `json:"btSequential,omitempty"`
	TorrentFiles     []bt.FileProgress  `json:"torrentFiles,omitempty"`
	Peers            []bt.PeerInfo      `json:"peers,omitempty"`
	Trackers         []bt.TrackerStatus `json:"trackers,omitempty"`
}

func (s *Server) methodGetTelemetry() telemetryResponse {
	gs := s.mgr.GlobalStat()
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)

	hostConns := make(map[string]int)
	totalConns := 0
	for _, snap := range s.mgr.ListByStatus(gdl.StatusActive) {
		conns := snap.Progress.ActiveConns
		if conns <= 0 {
			conns = 1
		}
		totalConns += conns
		if len(snap.URIs) > 0 {
			if u, err := url.Parse(snap.URIs[0]); err == nil && u.Host != "" {
				hostConns[u.Host] += conns
			}
		}
	}

	rss := readProcessRSSBytes()
	if rss == 0 {
		rss = ms.Sys
	}
	persistenceMode := "memory"
	if s.mgr.Store() != nil {
		persistenceMode = "sqlite"
	}

	return telemetryResponse{
		DownloadSpeed:   int64(gs.DownloadSpeed),
		UploadSpeed:     int64(gs.UploadSpeed),
		NumActive:       gs.NumActive,
		NumWaiting:      gs.NumWaiting,
		NumStopped:      gs.NumStopped,
		MemAllocBytes:   ms.Alloc,
		MemSysBytes:     ms.Sys,
		RSSBytes:        rss,
		Goroutines:      runtime.NumGoroutine(),
		GOMAXPROCS:      runtime.GOMAXPROCS(0),
		NumCPU:          runtime.NumCPU(),
		UptimeSec:       int64(time.Since(serverStartTime).Seconds()),
		HostConnections: hostConns,
		TotalConns:      totalConns,
		PersistenceMode: persistenceMode,
	}
}

func (s *Server) methodTellTaskDetail(params []json.RawMessage) (*taskDetailResponse, error) {
	if len(params) < 1 {
		return nil, fmt.Errorf("missing gid")
	}
	var gid string
	if err := json.Unmarshal(params[0], &gid); err != nil {
		return nil, err
	}
	snap, ok := s.mgr.Get(gid)
	if !ok {
		return nil, fmt.Errorf("GID %s not found", gid)
	}

	outPath := s.mgr.ResolveOutPath(snap)
	total := snap.Progress.TotalBytes
	completed := snap.Progress.CompletedBytes
	if snap.Result != nil {
		if snap.Result.TotalBytes > 0 {
			total = snap.Result.TotalBytes
		}
		if snap.Status == gdl.StatusComplete && total > 0 {
			completed = total
		}
	}

	errMsg := ""
	if snap.Err != nil {
		errMsg = snap.Err.Error()
	}

	gOpts := s.methodGetGlobalOption(true)
	split := snap.Split
	if split <= 0 {
		split, _ = strconv.Atoi(gOpts["split"])
	}
	if split <= 0 {
		split = 8
	}
	maxConn := snap.MaxConnPerServer
	if maxConn <= 0 {
		maxConn, _ = strconv.Atoi(gOpts["max-connection-per-server"])
	}
	if maxConn <= 0 {
		maxConn = 8
	}

	segments := buildSegmentBlocks(outPath, total, completed, split, snap.Status)

	var mirrors []gdl.MirrorStats
	if snap.Result != nil && len(snap.Result.MirrorSnapshot) > 0 {
		mirrors = snap.Result.MirrorSnapshot
	} else {
		for _, raw := range snap.URIs {
			mirrors = append(mirrors, gdl.MirrorStats{
				URI:         raw,
				ActiveConns: snap.Progress.ActiveConns,
				EWMA:        snap.Progress.Speed,
			})
		}
	}

	effectiveDir := snap.Dir
	if effectiveDir == "" {
		effectiveDir = gOpts["dir"]
	}
	var seedTimeMin *float64
	if snap.SeedTime != nil {
		v := snap.SeedTime.Minutes()
		seedTimeMin = &v
	}

	resp := &taskDetailResponse{
		GID:              snap.GID,
		Status:           string(snap.Status),
		URIs:             snap.URIs,
		Dir:              snap.Dir,
		EffectiveDir:     effectiveDir,
		Out:              snap.Out,
		OutPath:          outPath,
		Category:         snap.Category,
		TotalLength:      total,
		CompletedLength:  completed,
		DownloadSpeed:    int64(snap.Progress.Speed),
		UploadLength:     snap.Progress.UploadBytes,
		UploadSpeed:      int64(snap.Progress.UploadSpeed),
		Connections:      snap.Progress.ActiveConns,
		Split:            split,
		MaxConnPerServer: maxConn,
		MinSplitSize:     snap.MinSplitSize,
		RateLimit:        snap.RateLimit,
		UploadLimit:      snap.UploadLimit,
		LowestSpeedLimit: snap.LowestSpeedLimit,
		UserAgent:        snap.UserAgent,
		Referer:          snap.Referer,
		Checksum:         snap.Checksum,
		ErrorMessage:     errMsg,
		Resumed:          snap.Result != nil && snap.Result.Resumed,
		FileMissing:      snap.FileMissing,
		Segments:         segments,
		Mirrors:          mirrors,
		IsTorrent:        snap.IsTorrent,
		InfoHash:         snap.InfoHash,
		SelectFile:       snap.SelectFile,
		SeedRatio:        snap.SeedRatio,
		SeedTime:         seedTimeMin,
		BTSequential:     snap.BTSequential,
		NumSeeders:       snap.Progress.NumSeeders,
		Seeder:           snap.Progress.Seeder,
		Bitfield:         snap.Progress.Bitfield,
		NumPieces:        snap.Progress.NumPieces,
		PieceLength:      snap.Progress.PieceLength,
	}
	if snap.BTSnapshot != nil {
		resp.IsTorrent = true
		if snap.BTSnapshot.InfoHash != "" {
			resp.InfoHash = snap.BTSnapshot.InfoHash
		}
		resp.UploadLength = snap.BTSnapshot.Uploaded
		resp.UploadSpeed = int64(snap.BTSnapshot.UploadSpeed)
		resp.NumSeeders = snap.BTSnapshot.NumSeeders
		resp.Seeder = snap.BTSnapshot.Seeder
		resp.Bitfield = snap.BTSnapshot.Bitfield
		resp.NumPieces = snap.BTSnapshot.NumPieces
		resp.PieceLength = snap.BTSnapshot.PieceLength
		resp.TorrentFiles = snap.BTSnapshot.Files
		resp.Peers = snap.BTSnapshot.Peers
		resp.Trackers = snap.BTSnapshot.Trackers
	}
	return resp, nil
}

func (s *Server) methodExportConfig() string {
	opts := s.methodGetGlobalOption(true)
	keys := make([]string, 0, len(opts))
	for k := range opts {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var sb strings.Builder
	sb.WriteString("# Exported by gdl Web UI\n")
	for _, k := range keys {
		if opts[k] != "" {
			fmt.Fprintf(&sb, "%s=%s\n", k, opts[k])
		}
	}
	return sb.String()
}

func buildSegmentBlocks(outPath string, total, completed int64, split int, status gdl.Status) []segmentBlock {
	count := split
	if count < 8 {
		count = 8
	}
	if count > 32 {
		count = 32
	}
	blocks := make([]segmentBlock, count)
	var cf *state.ControlFile
	if status != gdl.StatusComplete && outPath != "" {
		if loaded, _, err := state.LoadFor(outPath); err == nil && loaded != nil && len(loaded.Completed) > 0 {
			cf = loaded
			if total <= 0 && loaded.TotalSize > 0 {
				total = loaded.TotalSize
			}
		}
	}
	if total <= 0 {
		for i := 0; i < count; i++ {
			st := "pending"
			if status == gdl.StatusComplete {
				st = "completed"
			} else if status == gdl.StatusActive && i == 0 {
				st = "active"
			}
			blocks[i] = segmentBlock{Index: i, Status: st}
		}
		return blocks
	}

	blockSize := (total + int64(count) - 1) / int64(count)
	for i := 0; i < count; i++ {
		start := int64(i) * blockSize
		end := start + blockSize
		if end > total {
			end = total
		}
		st := "pending"
		if status == gdl.StatusComplete {
			st = "completed"
		} else if cf != nil {
			covered := int64(0)
			for _, r := range cf.Completed {
				lo := max64(start, r.Start)
				hi := min64(end, r.End)
				if hi > lo {
					covered += hi - lo
				}
			}
			if covered >= (end-start) && end > start {
				st = "completed"
			} else if covered > 0 || status == gdl.StatusActive {
				st = "active"
			}
		} else {
			ratio := float64(completed) / float64(total)
			filled := int(ratio * float64(count))
			if i < filled {
				st = "completed"
			} else if status == gdl.StatusActive && i < filled+2 {
				st = "active"
			}
		}
		blocks[i] = segmentBlock{Index: i, Start: start, End: end, Status: st}
	}
	return blocks
}

func readProcessRSSBytes() uint64 {
	b, err := os.ReadFile("/proc/self/statm")
	if err != nil {
		return 0
	}
	fields := strings.Fields(string(b))
	if len(fields) < 2 {
		return 0
	}
	pages, err := strconv.ParseUint(fields[1], 10, 64)
	if err != nil {
		return 0
	}
	return pages * uint64(os.Getpagesize())
}

func max64(a, b int64) int64 {
	if a > b {
		return a
	}
	return b
}

func min64(a, b int64) int64 {
	if a < b {
		return a
	}
	return b
}
