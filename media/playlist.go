package media

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// PlaylistEntry represents a single item discovered inside a playlist or channel.
type PlaylistEntry struct {
	Index     int     `json:"index"`
	ID        string  `json:"id"`
	Title     string  `json:"title"`
	URL       string  `json:"url"`
	Duration  float64 `json:"duration,omitempty"`
	Thumbnail string  `json:"thumbnail,omitempty"`
	Uploader  string  `json:"uploader,omitempty"`
	Channel   string  `json:"channel,omitempty"`
}

// PlaylistInfo represents a flat playlist or channel listing returned by yt-dlp.
type PlaylistInfo struct {
	ID         string          `json:"id"`
	Title      string          `json:"title"`
	Uploader   string          `json:"uploader,omitempty"`
	Channel    string          `json:"channel,omitempty"`
	WebpageURL string          `json:"webpageUrl"`
	Extractor  string          `json:"extractor,omitempty"`
	IsPlaylist bool            `json:"isPlaylist"`
	Entries    []PlaylistEntry `json:"entries"`
}

type rawPlaylistJSON struct {
	Type       string             `json:"_type"`
	ID         string             `json:"id"`
	Title      string             `json:"title"`
	Uploader   string             `json:"uploader"`
	Channel    string             `json:"channel"`
	WebpageURL string             `json:"webpage_url"`
	Extractor  string             `json:"extractor"`
	Duration   float64            `json:"duration"`
	Thumbnail  string             `json:"thumbnail"`
	Entries    []rawPlaylistEntry `json:"entries"`
}

type rawPlaylistEntry struct {
	ID         string  `json:"id"`
	Title      string  `json:"title"`
	URL        string  `json:"url"`
	WebpageURL string  `json:"webpage_url"`
	IEKey      string  `json:"ie_key"`
	Duration   float64 `json:"duration"`
	Thumbnail  string  `json:"thumbnail"`
	Thumbnails []struct {
		URL string `json:"url"`
	} `json:"thumbnails"`
	Uploader string `json:"uploader"`
	Channel  string `json:"channel"`
}

// InspectPlaylist inspects a playlist, channel, or single URL using `yt-dlp --flat-playlist --dump-single-json`.
func (s *Service) InspectPlaylist(ctx context.Context, req InspectRequest) (*PlaylistInfo, error) {
	cfg := s.Config()
	if !cfg.Enabled {
		return nil, errors.New("media extractor is disabled; enable it in Settings → Media Extractor")
	}
	rawURL := strings.TrimSpace(req.URL)
	if rawURL == "" {
		return nil, errors.New("url is required")
	}
	parsedURL, err := url.Parse(rawURL)
	if err != nil || (parsedURL.Scheme != "http" && parsedURL.Scheme != "https") {
		return nil, errors.New("url must be an http or https URL")
	}
	binPath, _, err := s.ResolveYtdlp()
	if err != nil {
		return nil, err
	}

	args := []string{
		"--dump-single-json",
		"--flat-playlist",
		"--no-warnings",
		"--skip-download",
	}
	if strings.TrimSpace(req.Cookies) != "" {
		if cf, cerr := writeTempCookiesFile(parsedURL.Hostname(), req.Cookies); cerr == nil && cf != "" {
			defer os.Remove(cf)
			args = append(args, "--cookies", cf)
		}
	}
	if ua := strings.TrimSpace(req.UserAgent); ua != "" {
		args = append(args, "--user-agent", ua)
	}
	for k, v := range req.Headers {
		k = strings.TrimSpace(k)
		v = strings.TrimSpace(v)
		if k == "" || v == "" || strings.EqualFold(k, "cookie") {
			continue
		}
		args = append(args, "--add-header", k+":"+v)
	}
	args = append(args, detectJSRuntimeArgs()...)
	args = append(args, "--", rawURL)

	cctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()

	cmd := exec.CommandContext(cctx, binPath, args...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		errText := strings.TrimSpace(stderr.String())
		if idx := strings.LastIndex(errText, "ERROR:"); idx >= 0 {
			errText = strings.TrimSpace(errText[idx:])
		}
		if errText == "" {
			errText = err.Error()
		}
		return nil, fmt.Errorf("yt-dlp playlist inspect failed: %s", errText)
	}

	return ParsePlaylistJSON(stdout.Bytes(), rawURL)
}

// ParsePlaylistJSON normalizes yt-dlp --flat-playlist JSON output into PlaylistInfo.
func ParsePlaylistJSON(data []byte, fallbackURL string) (*PlaylistInfo, error) {
	var raw rawPlaylistJSON
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, fmt.Errorf("parse yt-dlp playlist json: %w", err)
	}
	webURL := strings.TrimSpace(raw.WebpageURL)
	if webURL == "" {
		webURL = fallbackURL
	}
	title := strings.TrimSpace(raw.Title)
	if title == "" {
		title = raw.ID
	}
	if title == "" {
		title = "Playlist"
	}

	isPlaylist := raw.Type == "playlist" || len(raw.Entries) > 0
	entries := make([]PlaylistEntry, 0, len(raw.Entries))
	for i, e := range raw.Entries {
		entryURL := normalizeEntryURL(e, raw.Extractor, webURL)
		if entryURL == "" {
			continue
		}
		entryTitle := strings.TrimSpace(e.Title)
		if entryTitle == "" {
			entryTitle = e.ID
		}
		thumb := strings.TrimSpace(e.Thumbnail)
		if thumb == "" && len(e.Thumbnails) > 0 {
			thumb = strings.TrimSpace(e.Thumbnails[len(e.Thumbnails)-1].URL)
		}
		entries = append(entries, PlaylistEntry{
			Index:     i + 1,
			ID:        e.ID,
			Title:     entryTitle,
			URL:       entryURL,
			Duration:  e.Duration,
			Thumbnail: thumb,
			Uploader:  firstNonEmpty(e.Uploader, raw.Uploader),
			Channel:   firstNonEmpty(e.Channel, raw.Channel),
		})
	}

	// If single video was passed to InspectPlaylist, wrap it as a 1-item list.
	if len(entries) == 0 && webURL != "" {
		entries = append(entries, PlaylistEntry{
			Index:     1,
			ID:        raw.ID,
			Title:     title,
			URL:       webURL,
			Duration:  raw.Duration,
			Thumbnail: raw.Thumbnail,
			Uploader:  raw.Uploader,
			Channel:   raw.Channel,
		})
	}

	return &PlaylistInfo{
		ID:         raw.ID,
		Title:      title,
		Uploader:   raw.Uploader,
		Channel:    raw.Channel,
		WebpageURL: webURL,
		Extractor:  raw.Extractor,
		IsPlaylist: isPlaylist,
		Entries:    entries,
	}, nil
}

func normalizeEntryURL(e rawPlaylistEntry, extractor, parentURL string) string {
	for _, cand := range []string{strings.TrimSpace(e.WebpageURL), strings.TrimSpace(e.URL)} {
		if strings.HasPrefix(cand, "http://") || strings.HasPrefix(cand, "https://") {
			return cand
		}
	}
	id := strings.TrimSpace(e.ID)
	if id == "" {
		id = strings.TrimSpace(e.URL)
	}
	if id == "" {
		return ""
	}
	ext := strings.ToLower(strings.TrimSpace(firstNonEmpty(e.IEKey, extractor)))
	if strings.Contains(ext, "youtube") || strings.Contains(strings.ToLower(parentURL), "youtube.com") {
		return "https://www.youtube.com/watch?v=" + url.QueryEscape(id)
	}
	if u, err := url.Parse(parentURL); err == nil && u.Scheme != "" && u.Host != "" {
		if ref, rerr := url.Parse(id); rerr == nil {
			return u.ResolveReference(ref).String()
		}
	}
	return id
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	return ""
}

// DownloadSubtitle fetches a subtitle track to destPath (e.g. "<dir>/<base>.<lang>.<ext>").
func DownloadSubtitle(ctx context.Context, track SubtitleTrack, destPath string, headers map[string]string) error {
	if strings.TrimSpace(track.URL) == "" {
		return errors.New("subtitle URL is empty")
	}
	return downloadSidecarFile(ctx, track.URL, destPath, headers)
}

// DownloadThumbnail fetches a media thumbnail image to destPath.
func DownloadThumbnail(ctx context.Context, thumbURL, destPath string, headers map[string]string) error {
	if strings.TrimSpace(thumbURL) == "" {
		return errors.New("thumbnail URL is empty")
	}
	return downloadSidecarFile(ctx, thumbURL, destPath, headers)
}

// ThumbnailExt guesses a file extension from a thumbnail URL (defaults to "jpg").
func ThumbnailExt(thumbURL string) string {
	u, err := url.Parse(strings.TrimSpace(thumbURL))
	if err == nil {
		ext := strings.TrimPrefix(strings.ToLower(filepath.Ext(u.Path)), ".")
		switch ext {
		case "jpg", "jpeg", "png", "webp":
			return ext
		}
	}
	return "jpg"
}

func downloadSidecarFile(ctx context.Context, rawURL, destPath string, headers map[string]string) error {
	if err := os.MkdirAll(filepath.Dir(destPath), 0o755); err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return err
	}
	for k, v := range headers {
		if strings.TrimSpace(k) != "" && strings.TrimSpace(v) != "" {
			req.Header.Set(k, v)
		}
	}
	if req.Header.Get("User-Agent") == "" {
		req.Header.Set("User-Agent", "gdl")
	}
	client := &http.Client{Timeout: 30 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("HTTP %d fetching %s", resp.StatusCode, rawURL)
	}
	f, err := os.Create(destPath)
	if err != nil {
		return err
	}
	_, err = io.Copy(f, io.LimitReader(resp.Body, 25<<20))
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		_ = os.Remove(destPath)
		return err
	}
	return nil
}
