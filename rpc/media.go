package rpc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/divyam234/gdl"
	"github.com/divyam234/gdl/engine"
	"github.com/divyam234/gdl/media"
)


// MediaService returns the server's media extractor service (useful for tests or CLI wiring).
func (s *Server) MediaService() *media.Service {
	return s.media
}

func (s *Server) methodGetMediaStatus() media.Status {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	return s.media.Status(ctx)
}

func (s *Server) methodSetMediaConfig(params []json.RawMessage) (media.Status, error) {
	if len(params) < 1 {
		return media.Status{}, errors.New("missing config parameter")
	}
	var patch struct {
		Enabled      *bool   `json:"enabled"`
		YtdlpPath    *string `json:"ytdlpPath"`
		QuickJSPath  *string `json:"quickjsPath"`
		DefaultSplit *int    `json:"defaultSplit"`
	}
	if err := json.Unmarshal(params[0], &patch); err != nil {
		return media.Status{}, fmt.Errorf("invalid media config: %w", err)
	}

	cfg := s.media.Config()
	if patch.Enabled != nil {
		cfg.Enabled = *patch.Enabled
	}
	if patch.YtdlpPath != nil {
		cfg.YtdlpPath = strings.TrimSpace(*patch.YtdlpPath)
	}
	if patch.QuickJSPath != nil {
		cfg.QuickJSPath = strings.TrimSpace(*patch.QuickJSPath)
	}
	if patch.DefaultSplit != nil {
		cfg.DefaultSplit = *patch.DefaultSplit
	}
	s.media.SetConfig(cfg)

	if st := s.mgr.Store(); st != nil {
		_ = st.SetOptions(s.media.ToOptionsMap())
	}

	return s.methodGetMediaStatus(), nil
}

func (s *Server) mediaInstallerDownloadFunc() media.DownloadFunc {
	return func(dctx context.Context, rawURL, destPath string) error {
		allow := true
		noRename := false
		_, err := s.mgr.Client().Do(dctx, gdl.Request{
			URIs:           []string{rawURL},
			Dir:            filepath.Dir(destPath),
			Out:            filepath.Base(destPath),
			Split:          4,
			AllowOverwrite: &allow,
			AutoFileRename: &noRename,
		})
		return err
	}
}

func (s *Server) methodInstallYtdlp() (map[string]any, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()

	res, err := s.media.InstallOrUpdateYtdlp(ctx, s.mediaInstallerDownloadFunc())
	if err != nil {
		return nil, err
	}
	status := s.media.Status(ctx)
	return map[string]any{
		"install": res,
		"status":  status,
	}, nil
}

func (s *Server) methodInstallQuickJS() (map[string]any, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()

	res, err := s.media.InstallOrUpdateQuickJS(ctx, s.mediaInstallerDownloadFunc())
	if err != nil {
		return nil, err
	}
	status := s.media.Status(ctx)
	return map[string]any{
		"install": res,
		"status":  status,
	}, nil
}

func (s *Server) methodListMediaExtractors(params []json.RawMessage) (media.ExtractorListResult, error) {
	var req struct {
		Query  string `json:"query"`
		Limit  int    `json:"limit"`
		Offset int    `json:"offset"`
	}
	if len(params) >= 1 && len(params[0]) > 0 {
		if err := json.Unmarshal(params[0], &req); err != nil {
			return media.ExtractorListResult{}, fmt.Errorf("invalid extractor query: %w", err)
		}
	}
	if req.Limit <= 0 {
		req.Limit = 200
	}
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	return s.media.ListExtractors(ctx, req.Query, req.Limit, req.Offset)
}

func (s *Server) methodInspectMedia(params []json.RawMessage) (*media.MediaInfo, error) {
	if len(params) < 1 {
		return nil, errors.New("missing inspect request")
	}
	var req media.InspectRequest
	// Accept either a raw URL string or an InspectRequest object.
	var rawURL string
	if err := json.Unmarshal(params[0], &rawURL); err == nil && strings.TrimSpace(rawURL) != "" {
		req.URL = rawURL
	} else if err := json.Unmarshal(params[0], &req); err != nil {
		return nil, fmt.Errorf("invalid inspect request: %w", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Second)
	defer cancel()
	return s.media.Inspect(ctx, req)
}

func (s *Server) methodInspectPlaylist(params []json.RawMessage) (*media.PlaylistInfo, error) {
	if len(params) < 1 {
		return nil, errors.New("missing inspectPlaylist request")
	}
	var req media.InspectRequest
	var rawURL string
	if err := json.Unmarshal(params[0], &rawURL); err == nil && strings.TrimSpace(rawURL) != "" {
		req.URL = rawURL
	} else if err := json.Unmarshal(params[0], &req); err != nil {
		return nil, fmt.Errorf("invalid inspectPlaylist request: %w", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 65*time.Second)
	defer cancel()
	return s.media.InspectPlaylist(ctx, req)
}

type addMediaRequest struct {
	URL               string                `json:"url"`
	Title             string                `json:"title,omitempty"`
	Filename          string                `json:"filename,omitempty"`
	Dir               string                `json:"dir,omitempty"`
	Category          string                `json:"category,omitempty"`
	FormatID          string                `json:"formatId,omitempty"`
	Format            *media.FormatOption   `json:"format,omitempty"`
	Subtitles         []media.SubtitleTrack `json:"subtitles,omitempty"`
	SubtitleLangs     []string              `json:"subtitleLangs,omitempty"`
	DownloadThumbnail bool                  `json:"downloadThumbnail,omitempty"`
	ThumbnailURL      string                `json:"thumbnailUrl,omitempty"`
	Cookies           string                `json:"cookies,omitempty"`
	UserAgent         string                `json:"userAgent,omitempty"`
	Headers           map[string]string     `json:"headers,omitempty"`
	Split             int                   `json:"split,omitempty"`
	Paused            bool                  `json:"paused,omitempty"`
}

type addPlaylistRequest struct {
	PlaylistTitle     string `json:"playlistTitle,omitempty"`
	Entries           []struct {
		URL   string `json:"url"`
		Title string `json:"title,omitempty"`
	} `json:"entries"`
	Dir               string            `json:"dir,omitempty"`
	CreateSubdir      bool              `json:"createSubdir,omitempty"`
	Category          string            `json:"category,omitempty"`
	FormatID          string            `json:"formatId,omitempty"`
	SubtitleLangs     []string          `json:"subtitleLangs,omitempty"`
	DownloadThumbnail bool              `json:"downloadThumbnail,omitempty"`
	Cookies           string            `json:"cookies,omitempty"`
	UserAgent         string            `json:"userAgent,omitempty"`
	Headers           map[string]string `json:"headers,omitempty"`
	Split             int               `json:"split,omitempty"`
	Paused            bool              `json:"paused,omitempty"`
}

func (s *Server) methodAddPlaylist(params []json.RawMessage) (map[string]any, error) {
	if len(params) < 1 {
		return nil, errors.New("missing addPlaylist request")
	}
	var req addPlaylistRequest
	if err := json.Unmarshal(params[0], &req); err != nil {
		return nil, fmt.Errorf("invalid addPlaylist request: %w", err)
	}
	if len(req.Entries) == 0 {
		return nil, errors.New("entries must contain at least one item")
	}
	baseDir := engine.ExpandPath(strings.TrimSpace(req.Dir))
	if baseDir == "" {
		baseDir = s.mgr.Client().ConfigSnapshot().Dir
	}
	if req.CreateSubdir && strings.TrimSpace(req.PlaylistTitle) != "" {
		baseDir = filepath.Join(baseDir, media.SanitizeFilename(req.PlaylistTitle))
	}
	queued := make([]map[string]any, 0, len(req.Entries))
	failed := make([]map[string]any, 0)
	for _, entry := range req.Entries {
		u := strings.TrimSpace(entry.URL)
		if u == "" {
			continue
		}
		res, err := s.addMediaItem(addMediaRequest{
			URL:               u,
			Title:             entry.Title,
			Dir:               baseDir,
			Category:          req.Category,
			FormatID:          req.FormatID,
			SubtitleLangs:     req.SubtitleLangs,
			DownloadThumbnail: req.DownloadThumbnail,
			Cookies:           req.Cookies,
			UserAgent:         req.UserAgent,
			Headers:           req.Headers,
			Split:             req.Split,
			Paused:            req.Paused,
		})
		if err != nil {
			failed = append(failed, map[string]any{
				"url":   u,
				"title": entry.Title,
				"error": err.Error(),
			})
			continue
		}
		queued = append(queued, res)
	}
	return map[string]any{
		"queued": queued,
		"failed": failed,
		"dir":    baseDir,
	}, nil
}

func (s *Server) methodAddMedia(params []json.RawMessage) (map[string]any, error) {
	if len(params) < 1 {
		return nil, errors.New("missing addMedia request")
	}
	var req addMediaRequest
	if err := json.Unmarshal(params[0], &req); err != nil {
		return nil, fmt.Errorf("invalid addMedia request: %w", err)
	}

	return s.addMediaItem(req)
}

func (s *Server) addMediaItem(req addMediaRequest) (map[string]any, error) {
	cfg := s.media.Config()
	if !cfg.Enabled {
		return nil, errors.New("media extractor is disabled; enable it in Settings → Media Extractor")
	}
	var inspectedInfo *media.MediaInfo

	var chosen *media.FormatOption
	filenameBase := strings.TrimSpace(req.Filename)
	if filenameBase == "" && strings.TrimSpace(req.Title) != "" {
		filenameBase = media.SanitizeFilename(req.Title)
	}

	if req.Format != nil && (req.Format.VideoTrack != nil || req.Format.AudioTrack != nil) {
		chosen = req.Format
	} else {
		if strings.TrimSpace(req.URL) == "" {
			return nil, errors.New("url or format is required")
		}
		ctx, cancel := context.WithTimeout(context.Background(), 50*time.Second)
		defer cancel()
		info, err := s.media.Inspect(ctx, media.InspectRequest{
			URL:       req.URL,
			Cookies:   req.Cookies,
			UserAgent: req.UserAgent,
			Headers:   req.Headers,
		})
		if err != nil {
			return nil, err
		}
		inspectedInfo = info
		if len(info.Formats) == 0 {
			return nil, errors.New("no downloadable formats with audio found for this URL")
		}
		if filenameBase == "" {
			filenameBase = info.FilenameBase
		}
		if req.FormatID != "" {
			for i := range info.Formats {
				if info.Formats[i].ID == req.FormatID {
					cp := info.Formats[i]
					chosen = &cp
					break
				}
			}
		}
		if chosen == nil {
			cp := info.Formats[0]
			chosen = &cp
		}
	}

	if filenameBase == "" {
		filenameBase = "media"
	}

	ext := strings.ToLower(strings.TrimSpace(chosen.Ext))
	if ext == "" {
		ext = "mp4"
	}
	// Strip duplicate extension if user already supplied it.
	if strings.HasSuffix(strings.ToLower(filenameBase), "."+ext) {
		filenameBase = filenameBase[:len(filenameBase)-len(ext)-1]
	}
	finalFilename := filenameBase + "." + ext

	outDir := engine.ExpandPath(strings.TrimSpace(req.Dir))
	if outDir == "" {
		outDir = s.mgr.Client().ConfigSnapshot().Dir
	}
	if outDir == "" {
		outDir = "."
	}

	split := req.Split
	if split <= 0 {
		split = cfg.DefaultSplit
	}
	if split <= 0 {
		split = media.DefaultMediaSplit
	}

	buildTrackReq := func(track *media.TrackSpec, outName string) gdl.Request {
		hdrs := http.Header{}
		for k, v := range track.Headers {
			if strings.TrimSpace(k) != "" && strings.TrimSpace(v) != "" {
				hdrs.Set(k, v)
			}
		}
		for k, v := range req.Headers {
			if strings.TrimSpace(k) != "" && strings.TrimSpace(v) != "" {
				hdrs.Set(k, v)
			}
		}
		if strings.TrimSpace(req.Cookies) != "" && hdrs.Get("Cookie") == "" {
			hdrs.Set("Cookie", req.Cookies)
		}
		ua := strings.TrimSpace(req.UserAgent)
		if ua == "" {
			ua = hdrs.Get("User-Agent")
		}
		referer := hdrs.Get("Referer")
		hdrs.Del("User-Agent")
		hdrs.Del("Referer")

		return gdl.Request{
			URIs:             []string{track.URL},
			Dir:              outDir,
			Out:              outName,
			Category:         strings.TrimSpace(req.Category),
			Split:            split,
			MaxConnPerServer: split,
			UserAgent:        ua,
			Referer:          referer,
			Headers:          hdrs,
			Paused:           req.Paused,
		}
	}

	// Single-track download (pre-muxed video+audio or audio-only).
	if !chosen.NeedsMerge || chosen.VideoTrack == nil || chosen.AudioTrack == nil {
		track := chosen.VideoTrack
		if track == nil {
			track = chosen.AudioTrack
		}
		if track == nil || strings.TrimSpace(track.URL) == "" {
			return nil, errors.New("selected format has no downloadable stream URL")
		}
		task, err := s.mgr.Add(buildTrackReq(track, finalFilename))
		if err != nil {
			return nil, err
		}
		subsDone, thumbDone := downloadMediaSidecars(outDir, filenameBase, req, inspectedInfo)
		out := map[string]any{
			"gid":      task.GID,
			"merged":   false,
			"filename": finalFilename,
		}
		if len(subsDone) > 0 {
			out["subtitles"] = subsDone
		}
		if thumbDone != "" {
			out["thumbnail"] = thumbDone
		}
		return out, nil
	}

	// Dual-track download (video + audio) presented as a single unified task
	// that downloads both streams concurrently to hidden temp files and remuxes
	// them into the final container before completing.
	vExt := strings.TrimSpace(chosen.VideoTrack.Ext)
	if vExt == "" {
		vExt = ext
	}
	aExt := strings.TrimSpace(chosen.AudioTrack.Ext)
	if aExt == "" {
		aExt = "m4a"
	}

	finalPath := uniqueOutputPath(filepath.Join(outDir, finalFilename))
	finalOut := filepath.Base(finalPath)

	nonce := time.Now().UnixNano()
	vOut := fmt.Sprintf(".%s.%d.video.%s", filenameBase, nonce, vExt)
	aOut := fmt.Sprintf(".%s.%d.audio.%s", filenameBase, nonce, aExt)

	allowOverwrite := true
	noAutoRename := false

	vReq := buildTrackReq(chosen.VideoTrack, vOut)
	vReq.Paused = false
	vReq.AllowOverwrite = &allowOverwrite
	vReq.AutoFileRename = &noAutoRename

	aReq := buildTrackReq(chosen.AudioTrack, aOut)
	aReq.Paused = false
	aReq.AllowOverwrite = &allowOverwrite
	aReq.AutoFileRename = &noAutoRename

	vTotalHint := chosen.VideoTrack.Filesize
	aTotalHint := chosen.AudioTrack.Filesize

	outerReq := buildTrackReq(chosen.VideoTrack, finalOut)
	outerReq.CustomRunner = func(ctx context.Context, onProgress func(gdl.Progress)) (*gdl.Result, error) {
		startedAt := time.Now()
		gctx, cancel := context.WithCancel(ctx)
		defer cancel()

		var (
			mu    sync.Mutex
			vProg gdl.Progress
			aProg gdl.Progress
		)
		emitProgress := func() {
			if onProgress == nil {
				return
			}
			vTotal := vProg.TotalBytes
			if vTotal <= 0 {
				vTotal = vTotalHint
			}
			aTotal := aProg.TotalBytes
			if aTotal <= 0 {
				aTotal = aTotalHint
			}
			total := vTotal + aTotal
			completed := vProg.CompletedBytes + aProg.CompletedBytes
			if total > 0 && completed > total {
				completed = total
			}
			speed := vProg.Speed + aProg.Speed
			var eta time.Duration
			if speed > 0 && total > completed {
				eta = time.Duration(float64(total-completed) / speed * float64(time.Second))
			}
			onProgress(gdl.Progress{
				TotalBytes:     total,
				CompletedBytes: completed,
				Speed:          speed,
				ETA:            eta,
				ActiveConns:    vProg.ActiveConns + aProg.ActiveConns,
				Elapsed:        time.Since(startedAt),
			})
		}

		vRun := vReq
		vRun.OnProgress = func(p gdl.Progress) {
			mu.Lock()
			vProg = p
			emitProgress()
			mu.Unlock()
		}
		aRun := aReq
		aRun.OnProgress = func(p gdl.Progress) {
			mu.Lock()
			aProg = p
			emitProgress()
			mu.Unlock()
		}

		var (
			vRes, aRes *gdl.Result
			vErr, aErr error
			wg         sync.WaitGroup
		)
		wg.Add(2)
		go func() {
			defer wg.Done()
			vRes, vErr = s.mgr.Client().Do(gctx, vRun)
			if vErr != nil {
				cancel()
			}
		}()
		go func() {
			defer wg.Done()
			aRes, aErr = s.mgr.Client().Do(gctx, aRun)
			if aErr != nil {
				cancel()
			}
		}()
		wg.Wait()

		if vErr != nil {
			return nil, fmt.Errorf("download video track: %w", vErr)
		}
		if aErr != nil {
			return nil, fmt.Errorf("download audio track: %w", aErr)
		}

		vPath := filepath.Join(outDir, vOut)
		if vRes != nil && vRes.OutPath != "" {
			vPath = vRes.OutPath
		}
		aPath := filepath.Join(outDir, aOut)
		if aRes != nil && aRes.OutPath != "" {
			aPath = aRes.OutPath
		}

		if err := media.Remux(ctx, vPath, aPath, finalPath); err != nil {
			s.broadcastCustomEvent("gdl.onMediaMergeError", map[string]any{
				"filename": finalOut,
				"error":    err.Error(),
			})
			return nil, fmt.Errorf("remux media: %w", err)
		}

		// Clean up temporary track files and any sidecar state files.
		_ = os.Remove(vPath)
		_ = os.Remove(aPath)
		_ = os.Remove(vPath + ".gdl")
		_ = os.Remove(aPath + ".gdl")

		var finalSize int64
		if fi, err := os.Stat(finalPath); err == nil {
			finalSize = fi.Size()
		} else {
			if vRes != nil {
				finalSize += vRes.TotalBytes
			}
			if aRes != nil {
				finalSize += aRes.TotalBytes
			}
		}

		var downloaded int64
		if vRes != nil {
			downloaded += vRes.Downloaded
		}
		if aRes != nil {
			downloaded += aRes.Downloaded
		}
		elapsed := time.Since(startedAt)
		var avgSpeed float64
		if elapsed > 0 && downloaded > 0 {
			avgSpeed = float64(downloaded) / elapsed.Seconds()
		}

		s.broadcastCustomEvent("gdl.onMediaMerged", map[string]any{
			"outputPath": finalPath,
			"filename":   finalOut,
			"engine":     "pure-go",
		})

		return &gdl.Result{
			OutPath:      finalPath,
			TotalBytes:   finalSize,
			Downloaded:   downloaded,
			Duration:     elapsed,
			AverageSpeed: avgSpeed,
		}, nil
	}

	task, err := s.mgr.Add(outerReq)
	if err != nil {
		return nil, fmt.Errorf("queue media download: %w", err)
	}

	subsDone, thumbDone := downloadMediaSidecars(outDir, filenameBase, req, inspectedInfo)
	out := map[string]any{
		"gid":         task.GID,
		"merged":      true,
		"remuxEngine": chosen.RemuxEngine,
		"filename":    finalOut,
	}
	if len(subsDone) > 0 {
		out["subtitles"] = subsDone
	}
	if thumbDone != "" {
		out["thumbnail"] = thumbDone
	}
	return out, nil
}

func downloadMediaSidecars(outDir, filenameBase string, req addMediaRequest, info *media.MediaInfo) ([]string, string) {
	tracks := append([]media.SubtitleTrack(nil), req.Subtitles...)
	if len(tracks) == 0 && len(req.SubtitleLangs) > 0 && info != nil {
		want := make(map[string]struct{}, len(req.SubtitleLangs))
		for _, l := range req.SubtitleLangs {
			want[strings.ToLower(strings.TrimSpace(l))] = struct{}{}
		}
		for _, st := range info.Subtitles {
			if _, ok := want[strings.ToLower(st.Lang)]; ok {
				tracks = append(tracks, st)
			}
		}
	}
	thumbURL := strings.TrimSpace(req.ThumbnailURL)
	if thumbURL == "" && req.DownloadThumbnail && info != nil {
		thumbURL = strings.TrimSpace(info.Thumbnail)
	}
	if len(tracks) == 0 && (!req.DownloadThumbnail || thumbURL == "") {
		return nil, ""
	}

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	var subs []string
	for _, tr := range tracks {
		ext := strings.TrimSpace(tr.Ext)
		if ext == "" {
			ext = "vtt"
		}
		lang := media.SanitizeFilename(tr.Lang)
		dest := filepath.Join(outDir, fmt.Sprintf("%s.%s.%s", filenameBase, lang, ext))
		if err := media.DownloadSubtitle(ctx, tr, dest, req.Headers); err == nil {
			subs = append(subs, dest)
		}
	}

	var thumbPath string
	if req.DownloadThumbnail && thumbURL != "" {
		ext := media.ThumbnailExt(thumbURL)
		dest := filepath.Join(outDir, fmt.Sprintf("%s.%s", filenameBase, ext))
		if err := media.DownloadThumbnail(ctx, thumbURL, dest, req.Headers); err == nil {
			thumbPath = dest
		}
	}
	return subs, thumbPath
}

func (s *Server) broadcastCustomEvent(method string, payload map[string]any) {
	msg, err := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"method":  method,
		"params":  []any{payload},
	})
	if err != nil {
		return
	}
	s.wsMu.Lock()
	clients := make([]*wsClient, 0, len(s.wsClients))
	for c := range s.wsClients {
		clients = append(clients, c)
	}
	s.wsMu.Unlock()

	for _, c := range clients {
		c.mu.Lock()
		_ = writeWSFrame(c.w, 0x1, msg)
		_ = c.w.Flush()
		c.mu.Unlock()
	}
}

func uniqueOutputPath(path string) string {
	if _, err := os.Stat(path); os.IsNotExist(err) {
		return path
	}
	ext := filepath.Ext(path)
	base := strings.TrimSuffix(path, ext)
	for i := 1; i < 1000; i++ {
		cand := fmt.Sprintf("%s (%d)%s", base, i, ext)
		if _, err := os.Stat(cand); os.IsNotExist(err) {
			return cand
		}
	}
	return path
}
