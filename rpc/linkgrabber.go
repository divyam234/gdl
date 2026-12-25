package rpc

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/divyam234/gdl"
	"github.com/divyam234/gdl/linkgrabber"
	"github.com/divyam234/gdl/packagizer"
)

type grabLinksParams struct {
	URLs              []string `json:"urls"`
	Text              string   `json:"text"`
	SourceURL         string   `json:"sourceUrl"`
	PackageName       string   `json:"packageName"`
	Dir               string   `json:"dir"`
	Category          string   `json:"category"`
	SkipProbe         bool     `json:"skipProbe"`
	ExcludeRegex      string   `json:"excludeRegex"`
	IncludeRegex      string   `json:"includeRegex"`
	ExcludeExtensions []string `json:"excludeExtensions"`
	MinSize           int64    `json:"minSize"`
	MaxSize           int64    `json:"maxSize"`
}

func (s *Server) methodGrabLinks(params []json.RawMessage) (any, error) {
	if len(params) < 1 {
		return nil, fmt.Errorf("missing grabLinks params")
	}
	var p grabLinksParams
	if err := json.Unmarshal(params[0], &p); err != nil {
		return nil, fmt.Errorf("invalid grabLinks params: %w", err)
	}
	inputs := append([]string(nil), p.URLs...)
	if strings.TrimSpace(p.Text) != "" {
		inputs = append(inputs, p.Text)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	items, err := s.grabber.Grab(ctx, inputs, linkgrabber.GrabOptions{
		SourceURL:         p.SourceURL,
		PackageName:       p.PackageName,
		Dir:               p.Dir,
		Category:          p.Category,
		SkipProbe:         p.SkipProbe,
		ExcludeRegex:      p.ExcludeRegex,
		IncludeRegex:      p.IncludeRegex,
		ExcludeExtensions: p.ExcludeExtensions,
		MinSize:           p.MinSize,
		MaxSize:           p.MaxSize,
	})
	if err != nil {
		return nil, err
	}
	if len(items) > 0 {
		s.broadcastCustomEvent("gdl.onLinksGrabbed", map[string]any{"count": len(items)})
	}
	return map[string]any{
		"added": items,
		"total": len(s.grabber.List()),
	}, nil
}

func (s *Server) methodListGrabbed() any {
	return s.grabber.List()
}

func (s *Server) methodUpdateGrabbed(params []json.RawMessage) (any, error) {
	if len(params) < 2 {
		return nil, fmt.Errorf("missing id or patch parameter")
	}
	var id string
	if err := json.Unmarshal(params[0], &id); err != nil {
		return nil, fmt.Errorf("invalid id: %w", err)
	}
	var patch linkgrabber.ItemPatch
	if err := json.Unmarshal(params[1], &patch); err != nil {
		return nil, fmt.Errorf("invalid patch: %w", err)
	}
	return s.grabber.Update(id, patch)
}

func (s *Server) methodRemoveGrabbed(params []json.RawMessage) (any, error) {
	if len(params) < 1 {
		return nil, fmt.Errorf("missing ids parameter")
	}
	var ids []string
	if err := json.Unmarshal(params[0], &ids); err != nil {
		return nil, fmt.Errorf("invalid ids: %w", err)
	}
	return map[string]any{"removed": s.grabber.Remove(ids)}, nil
}

func (s *Server) methodClearGrabbed() any {
	return map[string]any{"removed": s.grabber.Clear()}
}

type confirmGrabbedParams struct {
	IDs    []string `json:"ids"`
	Paused bool     `json:"paused"`
}

func (s *Server) methodConfirmGrabbed(params []json.RawMessage) (any, error) {
	var p confirmGrabbedParams
	if len(params) >= 1 && len(params[0]) > 0 {
		_ = json.Unmarshal(params[0], &p)
	}
	items := s.grabber.TakeForConfirm(p.IDs)
	if len(items) == 0 {
		return map[string]any{"gids": []string{}, "count": 0}, nil
	}

	// Assign consistent packageId per packageName in this batch.
	pkgIDs := make(map[string]string)
	gids := make([]string, 0, len(items))
	for _, it := range items {
		pkgName := strings.TrimSpace(it.PackageName)
		pkgID := ""
		if pkgName != "" {
			if existing, ok := pkgIDs[pkgName]; ok {
				pkgID = existing
			} else {
				var b [6]byte
				_, _ = rand.Read(b[:])
				pkgID = "pkg-" + hex.EncodeToString(b[:])
				pkgIDs[pkgName] = pkgID
			}
		}
		targetURL := it.FinalURL
		if targetURL == "" {
			targetURL = it.URL
		}
		baseReq := gdl.Request{
			URIs:        []string{targetURL},
			Dir:         it.Dir,
			Out:         it.Filename,
			Category:    it.Category,
			PackageID:   pkgID,
			PackageName: pkgName,
			Split:       it.Split,
			Paused:      p.Paused,
		}
		if resolved := s.resolveHosterFiles(targetURL); resolved != nil {
			if len(resolved.Files) > 1 {
				subPkgName := pkgName
				if subPkgName == "" {
					subPkgName = resolved.PackageName
				}
				subPkgID := pkgID
				if subPkgID == "" && subPkgName != "" {
					if existing, ok := pkgIDs[subPkgName]; ok {
						subPkgID = existing
					} else {
						subPkgID = newPackageID()
						pkgIDs[subPkgName] = subPkgID
					}
				}
				for _, rf := range resolved.Files {
					sub := baseReq
					sub.Out = ""
					sub.PackageID = subPkgID
					sub.PackageName = subPkgName
					mergeResolvedFileIntoRequest(&sub, rf)
					proxyID := s.selectProxyForRequest(&sub)
					task, err := s.mgr.Add(sub)
					if err != nil {
						continue
					}
					s.trackTaskProxy(task.GID, proxyID)
					s.trackMegaDecrypt(task.GID, rf.MegaKeyHex, rf.MegaNonceHex)
					gids = append(gids, task.GID)
				}
				continue
			} else if len(resolved.Files) == 1 {
				rf := resolved.Files[0]
				mergeResolvedFileIntoRequest(&baseReq, rf)
				proxyID := s.selectProxyForRequest(&baseReq)
				task, err := s.mgr.Add(baseReq)
				if err != nil {
					continue
				}
				s.trackTaskProxy(task.GID, proxyID)
				s.trackMegaDecrypt(task.GID, rf.MegaKeyHex, rf.MegaNonceHex)
				gids = append(gids, task.GID)
				continue
			}
		}
		proxyID := s.selectProxyForRequest(&baseReq)
		task, err := s.mgr.Add(baseReq)
		if err != nil {
			continue
		}
		s.trackTaskProxy(task.GID, proxyID)
		gids = append(gids, task.GID)
	}
	return map[string]any{
		"gids":  gids,
		"count": len(gids),
	}, nil
}

type importContainerParams struct {
	DataBase64 string `json:"dataBase64"`
	Data       string `json:"data"`
	Format     string `json:"format"`
	SkipProbe  bool   `json:"skipProbe"`
}

func (s *Server) methodImportContainer(params []json.RawMessage) (any, error) {
	if len(params) < 1 {
		return nil, fmt.Errorf("missing container params")
	}
	var p importContainerParams
	if err := json.Unmarshal(params[0], &p); err != nil {
		return nil, fmt.Errorf("invalid container params: %w", err)
	}
	var raw []byte
	if p.DataBase64 != "" {
		dec, err := base64.StdEncoding.DecodeString(strings.TrimSpace(p.DataBase64))
		if err != nil {
			return nil, fmt.Errorf("decode dataBase64: %w", err)
		}
		raw = dec
	} else {
		raw = []byte(p.Data)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	res, err := linkgrabber.DecodeContainerContext(ctx, raw, p.Format, nil)
	if err != nil {
		return nil, err
	}
	added, err := s.grabber.Grab(ctx, res.URLs, linkgrabber.GrabOptions{
		PackageName: res.PackageName,
		SkipProbe:   p.SkipProbe,
	})
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"format":      res.Format,
		"packageName": res.PackageName,
		"added":       added,
		"total":       len(s.grabber.List()),
	}, nil
}

// Packagizer RPC methods

func (s *Server) methodListPackagizerRules() any {
	return s.packagizer.List()
}

func (s *Server) methodSavePackagizerRule(params []json.RawMessage) (any, error) {
	if len(params) < 1 {
		return nil, fmt.Errorf("missing rule parameter")
	}
	var rule packagizer.Rule
	if err := json.Unmarshal(params[0], &rule); err != nil {
		return nil, fmt.Errorf("invalid rule: %w", err)
	}
	saved, err := s.packagizer.Save(rule)
	if err != nil {
		return nil, err
	}
	if st := s.mgr.Store(); st != nil {
		_ = st.SetOptions(s.packagizer.SaveToOptions())
	}
	return saved, nil
}

func (s *Server) methodDeletePackagizerRule(params []json.RawMessage) (any, error) {
	if len(params) < 1 {
		return nil, fmt.Errorf("missing rule id")
	}
	var id string
	if err := json.Unmarshal(params[0], &id); err != nil {
		return nil, fmt.Errorf("invalid rule id: %w", err)
	}
	deleted := s.packagizer.Delete(id)
	if deleted {
		if st := s.mgr.Store(); st != nil {
			_ = st.SetOptions(s.packagizer.SaveToOptions())
		}
	}
	return map[string]any{"deleted": deleted}, nil
}

// Package batch control RPC methods

func (s *Server) tasksByPackage(pkgKey string) []gdl.TaskSnapshot {
	pkgKey = strings.TrimSpace(pkgKey)
	if pkgKey == "" {
		return nil
	}
	all := s.mgr.ListByStatus()
	var out []gdl.TaskSnapshot
	for _, snap := range all {
		if snap.PackageID == pkgKey || (snap.PackageName != "" && snap.PackageName == pkgKey) {
			out = append(out, snap)
		}
	}
	return out
}

func (s *Server) methodPausePackage(params []json.RawMessage) (any, error) {
	if len(params) < 1 {
		return nil, fmt.Errorf("missing packageId")
	}
	var pkgID string
	if err := json.Unmarshal(params[0], &pkgID); err != nil {
		return nil, err
	}
	count := 0
	for _, snap := range s.tasksByPackage(pkgID) {
		if err := s.mgr.Pause(snap.GID); err == nil {
			count++
		}
	}
	return map[string]any{"affected": count}, nil
}

func (s *Server) methodResumePackage(params []json.RawMessage) (any, error) {
	if len(params) < 1 {
		return nil, fmt.Errorf("missing packageId")
	}
	var pkgID string
	if err := json.Unmarshal(params[0], &pkgID); err != nil {
		return nil, err
	}
	count := 0
	for _, snap := range s.tasksByPackage(pkgID) {
		if err := s.mgr.Unpause(snap.GID); err == nil {
			count++
		}
	}
	return map[string]any{"affected": count}, nil
}

func (s *Server) methodRemovePackage(params []json.RawMessage) (any, error) {
	if len(params) < 1 {
		return nil, fmt.Errorf("missing packageId")
	}
	var pkgID string
	if err := json.Unmarshal(params[0], &pkgID); err != nil {
		return nil, err
	}
	count := 0
	for _, snap := range s.tasksByPackage(pkgID) {
		if err := s.mgr.Remove(snap.GID); err == nil {
			count++
		}
	}
	return map[string]any{"affected": count}, nil
}

// ClickNLoadHandler returns an http.Handler implementing JDownloader's Click'n'Load v2 protocol:
//   - GET  /jdcheck.js         -> jdownloader=true; var version='gdl';
//   - POST /flash/add          -> plaintext urls + source + package -> LinkGrabber
//   - POST /flash/addcrypted2  -> AES-128-CBC crypted + jk -> LinkGrabber
func (s *Server) ClickNLoadHandler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/jdcheck.js", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/javascript")
		w.Header().Set("Access-Control-Allow-Origin", "*")
		_, _ = fmt.Fprintf(w, "jdownloader=true;\nvar version='%s';\n", s.version)
	})
	mux.HandleFunc("/flash/add", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Access-Control-Allow-Origin", "*")
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusOK)
			return
		}
		if err := r.ParseForm(); err != nil {
			http.Error(w, "bad form", http.StatusBadRequest)
			return
		}
		urls := linkgrabber.ExtractURLs(r.FormValue("urls"))
		if len(urls) == 0 {
			http.Error(w, "no urls", http.StatusBadRequest)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
		defer cancel()
		added, _ := s.grabber.Grab(ctx, urls, linkgrabber.GrabOptions{
			SourceURL:   r.FormValue("source"),
			PackageName: r.FormValue("package"),
		})
		if len(added) > 0 {
			s.broadcastCustomEvent("gdl.onLinksGrabbed", map[string]any{"count": len(added), "source": "clicknload"})
		}
		_, _ = w.Write([]byte("success\r\n"))
	})
	mux.HandleFunc("/flash/addcrypted2", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Access-Control-Allow-Origin", "*")
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusOK)
			return
		}
		if err := r.ParseForm(); err != nil {
			http.Error(w, "bad form", http.StatusBadRequest)
			return
		}
		urls, err := linkgrabber.ParseClickNLoad(r.FormValue("crypted"), r.FormValue("jk"))
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
		defer cancel()
		added, _ := s.grabber.Grab(ctx, urls, linkgrabber.GrabOptions{
			SourceURL:   r.FormValue("source"),
			PackageName: r.FormValue("package"),
		})
		if len(added) > 0 {
			s.broadcastCustomEvent("gdl.onLinksGrabbed", map[string]any{"count": len(added), "source": "clicknload"})
		}
		_, _ = w.Write([]byte("success\r\n"))
	})
	return mux
}

// Grabber returns the server's LinkGrabber service (used by clipboard watcher and tests).
func (s *Server) Grabber() *linkgrabber.Service {
	return s.grabber
}
