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
	"time"

	"github.com/divyam234/gdl"
	"github.com/divyam234/gdl/engine"
	"github.com/divyam234/gdl/media"
)

type pendingMediaMerge struct {
	videoGID   string
	audioGID   string
	videoPath  string
	audioPath  string
	outputPath string
	videoDone  bool
	audioDone  bool
	started    bool
}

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
	if patch.DefaultSplit != nil {
		cfg.DefaultSplit = *patch.DefaultSplit
	}
	s.media.SetConfig(cfg)

	if st := s.mgr.Store(); st != nil {
		_ = st.SetOptions(s.media.ToOptionsMap())
	}

	return s.methodGetMediaStatus(), nil
}

func (s *Server) methodInstallYtdlp() (map[string]any, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()

	dl := func(dctx context.Context, rawURL, destPath string) error {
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

	res, err := s.media.InstallOrUpdateYtdlp(ctx, dl)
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

type addMediaRequest struct {
	URL       string              `json:"url"`
	Title     string              `json:"title,omitempty"`
	Filename  string              `json:"filename,omitempty"`
	Dir       string              `json:"dir,omitempty"`
	Category  string              `json:"category,omitempty"`
	FormatID  string              `json:"formatId,omitempty"`
	Format    *media.FormatOption `json:"format,omitempty"`
	Cookies   string              `json:"cookies,omitempty"`
	UserAgent string              `json:"userAgent,omitempty"`
	Headers   map[string]string   `json:"headers,omitempty"`
	Split     int                 `json:"split,omitempty"`
	Paused    bool                `json:"paused,omitempty"`
}

func (s *Server) methodAddMedia(params []json.RawMessage) (map[string]any, error) {
	if len(params) < 1 {
		return nil, errors.New("missing addMedia request")
	}
	var req addMediaRequest
	if err := json.Unmarshal(params[0], &req); err != nil {
		return nil, fmt.Errorf("invalid addMedia request: %w", err)
	}

	cfg := s.media.Config()
	if !cfg.Enabled {
		return nil, errors.New("media extractor is disabled; enable it in Settings → Media Extractor")
	}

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
		return map[string]any{
			"gid":      task.GID,
			"merged":   false,
			"filename": finalFilename,
		}, nil
	}

	// Dual-track download (video + audio) with automatic remux on completion.
	vExt := strings.TrimSpace(chosen.VideoTrack.Ext)
	if vExt == "" {
		vExt = ext
	}
	aExt := strings.TrimSpace(chosen.AudioTrack.Ext)
	if aExt == "" {
		aExt = "m4a"
	}

	vOut := fmt.Sprintf(".%s.video.%s", filenameBase, vExt)
	aOut := fmt.Sprintf(".%s.audio.%s", filenameBase, aExt)

	vTask, err := s.mgr.Add(buildTrackReq(chosen.VideoTrack, vOut))
	if err != nil {
		return nil, fmt.Errorf("queue video track: %w", err)
	}
	aTask, err := s.mgr.Add(buildTrackReq(chosen.AudioTrack, aOut))
	if err != nil {
		_ = s.mgr.Remove(vTask.GID)
		return nil, fmt.Errorf("queue audio track: %w", err)
	}

	finalPath := uniqueOutputPath(filepath.Join(outDir, finalFilename))
	job := &pendingMediaMerge{
		videoGID:   vTask.GID,
		audioGID:   aTask.GID,
		videoPath:  filepath.Join(outDir, vOut),
		audioPath:  filepath.Join(outDir, aOut),
		outputPath: finalPath,
	}

	s.mediaMu.Lock()
	s.mediaMerges[vTask.GID] = job
	s.mediaMerges[aTask.GID] = job
	s.mediaMu.Unlock()

	// Handle fast-completing local/tiny streams that may finish before registration.
	if snap, ok := s.mgr.Get(vTask.GID); ok && snap.Status == gdl.StatusComplete {
		s.onMediaTrackEvent("aria2.onDownloadComplete", vTask.GID)
	}
	if snap, ok := s.mgr.Get(aTask.GID); ok && snap.Status == gdl.StatusComplete {
		s.onMediaTrackEvent("aria2.onDownloadComplete", aTask.GID)
	}

	return map[string]any{
		"gid":         vTask.GID,
		"videoGid":    vTask.GID,
		"audioGid":    aTask.GID,
		"merged":      true,
		"remuxEngine": chosen.RemuxEngine,
		"filename":    filepath.Base(finalPath),
	}, nil
}

func (s *Server) onMediaTrackEvent(event, gid string) {
	s.mediaMu.Lock()
	job, ok := s.mediaMerges[gid]
	if !ok {
		s.mediaMu.Unlock()
		return
	}

	switch event {
	case "aria2.onDownloadError", "aria2.onDownloadStop":
		delete(s.mediaMerges, job.videoGID)
		delete(s.mediaMerges, job.audioGID)
		s.mediaMu.Unlock()
		return
	case "aria2.onDownloadComplete":
		if gid == job.videoGID {
			job.videoDone = true
		}
		if gid == job.audioGID {
			job.audioDone = true
		}
		if !job.videoDone || !job.audioDone || job.started {
			s.mediaMu.Unlock()
			return
		}
		job.started = true
		delete(s.mediaMerges, job.videoGID)
		delete(s.mediaMerges, job.audioGID)
		s.mediaMu.Unlock()

		go s.finishMediaMerge(job)
	default:
		s.mediaMu.Unlock()
	}
}

func (s *Server) finishMediaMerge(job *pendingMediaMerge) {
	vPath := job.videoPath
	aPath := job.audioPath
	if vSnap, vok := s.mgr.Get(job.videoGID); vok {
		if p := s.mgr.ResolveOutPath(vSnap); p != "" {
			vPath = p
		}
	}
	if aSnap, aok := s.mgr.Get(job.audioGID); aok {
		if p := s.mgr.ResolveOutPath(aSnap); p != "" {
			aPath = p
		}
	}
	if vPath == "" || aPath == "" {
		return
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()

	if err := media.Remux(ctx, vPath, aPath, job.outputPath); err != nil {
		s.broadcastCustomEvent("gdl.onMediaMergeError", map[string]any{
			"videoGid": job.videoGID,
			"audioGid": job.audioGID,
			"error":    err.Error(),
		})
		return
	}

	// Clean up temporary track files after successful remux.
	_ = os.Remove(vPath)
	_ = os.Remove(aPath)

	s.broadcastCustomEvent("gdl.onMediaMerged", map[string]any{
		"videoGid":   job.videoGID,
		"audioGid":   job.audioGID,
		"outputPath": job.outputPath,
		"filename":   filepath.Base(job.outputPath),
		"engine":     "pure-go",
	})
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
