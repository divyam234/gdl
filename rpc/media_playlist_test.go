package rpc

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/divyam234/gdl"
	"github.com/divyam234/gdl/media"
)

func TestMediaRPC_AddMediaWithSidecars(t *testing.T) {
	mediaSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/video.mp4":
			_, _ = w.Write([]byte("fake-mp4-bytes"))
		case "/en.srt":
			_, _ = w.Write([]byte("1\n00:00:00,000 --> 00:00:02,000\nHello subtitle\n"))
		case "/thumb.jpg":
			_, _ = w.Write([]byte("fake-jpg"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer mediaSrv.Close()

	dir := t.TempDir()
	client, err := gdl.NewClient(gdl.Config{Dir: dir})
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	mgr := gdl.NewManager(client)

	srv := NewServer(mgr, Options{})
	srv.MediaService().SetConfig(media.Config{Enabled: true, DefaultSplit: 2})

	reqBody := map[string]any{
		"url":               mediaSrv.URL + "/watch?v=1",
		"title":             "Clip Demo",
		"dir":               dir,
		"downloadThumbnail": true,
		"thumbnailUrl":      mediaSrv.URL + "/thumb.jpg",
		"subtitles": []map[string]any{
			{"lang": "en", "ext": "srt", "url": mediaSrv.URL + "/en.srt"},
		},
		"format": map[string]any{
			"id":         "22",
			"label":      "720p MP4",
			"kind":       "video+audio",
			"ext":        "mp4",
			"needsMerge": false,
			"videoTrack": map[string]any{
				"formatId": "22",
				"url":      mediaSrv.URL + "/video.mp4",
				"ext":      "mp4",
			},
		},
	}
	raw, _ := json.Marshal(reqBody)
	res, err := srv.methodAddMedia([]json.RawMessage{raw})
	if err != nil {
		t.Fatalf("methodAddMedia: %v", err)
	}
	subs, ok := res["subtitles"].([]string)
	if !ok || len(subs) != 1 {
		t.Fatalf("expected 1 downloaded subtitle, got %+v", res["subtitles"])
	}
	if _, err := os.Stat(subs[0]); err != nil {
		t.Fatalf("subtitle file missing: %v", err)
	}
	thumb, _ := res["thumbnail"].(string)
	if thumb == "" {
		t.Fatalf("expected thumbnail path in response")
	}
	if _, err := os.Stat(filepath.Join(dir, "Clip Demo.jpg")); err != nil {
		t.Fatalf("thumbnail file missing: %v", err)
	}
}
