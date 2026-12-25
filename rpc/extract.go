package rpc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/divyam234/gdl/extract"
	"github.com/divyam234/gdl/events"
	"github.com/divyam234/gdl"
	"github.com/divyam234/gdl/hoster"
)

// ExtractService returns the server's archive extraction service (useful for tests or CLI wiring).
func (s *Server) ExtractService() *extract.Service {
	return s.extract
}

func (s *Server) methodGetExtractConfig() extract.Config {
	return s.extract.Config()
}

func (s *Server) methodSetExtractConfig(params []json.RawMessage) (extract.Config, error) {
	if len(params) < 1 {
		return extract.Config{}, errors.New("missing config parameter")
	}
	var patch struct {
		Enabled       *bool     `json:"enabled"`
		CreateSubdir  *bool     `json:"createSubdir"`
		DeleteArchive *bool     `json:"deleteArchive"`
		Overwrite     *bool     `json:"overwrite"`
		Passwords     *[]string `json:"passwords"`
	}
	if err := json.Unmarshal(params[0], &patch); err != nil {
		return extract.Config{}, fmt.Errorf("invalid extract config: %w", err)
	}

	cfg := s.extract.Config()
	if patch.Enabled != nil {
		cfg.Enabled = *patch.Enabled
	}
	if patch.CreateSubdir != nil {
		cfg.CreateSubdir = *patch.CreateSubdir
	}
	if patch.DeleteArchive != nil {
		cfg.DeleteArchive = *patch.DeleteArchive
	}
	if patch.Overwrite != nil {
		cfg.Overwrite = *patch.Overwrite
	}
	if patch.Passwords != nil {
		cfg.Passwords = *patch.Passwords
	}
	s.extract.SetConfig(cfg)

	if st := s.mgr.Store(); st != nil {
		_ = st.SetOptions(s.extract.ToOptionsMap())
	}

	return s.extract.Config(), nil
}

type extractTaskRequest struct {
	GID           string `json:"gid,omitempty"`
	Path          string `json:"path,omitempty"`
	DestDir       string `json:"destDir,omitempty"`
	CreateSubdir  *bool  `json:"createSubdir,omitempty"`
	DeleteArchive *bool  `json:"deleteArchive,omitempty"`
	Overwrite     *bool  `json:"overwrite,omitempty"`
	Password      string `json:"password,omitempty"`
}

func (s *Server) methodExtractTask(params []json.RawMessage) (*extract.Result, error) {
	if len(params) < 1 {
		return nil, errors.New("missing gid or extract request")
	}

	var req extractTaskRequest
	var gidStr string
	if err := json.Unmarshal(params[0], &gidStr); err == nil && strings.TrimSpace(gidStr) != "" {
		req.GID = strings.TrimSpace(gidStr)
		if len(params) >= 2 && len(params[1]) > 0 {
			if err := json.Unmarshal(params[1], &req); err != nil {
				return nil, fmt.Errorf("invalid extract options: %w", err)
			}
			req.GID = strings.TrimSpace(gidStr)
		}
	} else if err := json.Unmarshal(params[0], &req); err != nil {
		return nil, fmt.Errorf("invalid extract request: %w", err)
	}

	archivePath := strings.TrimSpace(req.Path)
	if archivePath == "" {
		if strings.TrimSpace(req.GID) == "" {
			return nil, errors.New("gid or path is required")
		}
		snap, ok := s.mgr.Get(req.GID)
		if !ok {
			return nil, fmt.Errorf("GID %s is not found", req.GID)
		}
		archivePath = s.mgr.ResolveOutPath(snap)
		if !extract.IsSupported(archivePath) && snap.BTSnapshot != nil {
			for _, f := range snap.BTSnapshot.Files {
				if f.Selected && extract.IsSupported(f.Path) && !extract.IsSecondaryPart(f.Path) {
					archivePath = f.Path
					break
				}
			}
		}
	}

	if archivePath == "" {
		return nil, errors.New("could not resolve archive file path")
	}
	if _, err := os.Stat(archivePath); err != nil {
		return nil, fmt.Errorf("archive not found: %w", err)
	}

	format := extract.DetectFormat(archivePath)
	s.broadcastCustomEvent("gdl.onExtractStart", map[string]any{
		"gid":         req.GID,
		"archivePath": archivePath,
		"format":      string(format),
	})

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
	defer cancel()

	res, err := s.extract.Extract(ctx, archivePath, extract.Options{
		DestDir:       strings.TrimSpace(req.DestDir),
		CreateSubdir:  req.CreateSubdir,
		DeleteArchive: req.DeleteArchive,
		Overwrite:     req.Overwrite,
		Password:      req.Password,
	})
	if err != nil {
		s.broadcastCustomEvent("gdl.onExtractError", map[string]any{
			"gid":         req.GID,
			"archivePath": archivePath,
			"error":       err.Error(),
		})
		return nil, err
	}

	s.broadcastCustomEvent("gdl.onExtractComplete", map[string]any{
		"gid":            req.GID,
		"archivePath":    res.ArchivePath,
		"destDir":        res.DestDir,
		"format":         res.Format,
		"filesExtracted": res.FilesExtracted,
		"totalBytes":     res.TotalBytes,
		"deletedArchive": res.DeletedArchive,
		"durationMs":     res.DurationMs,
	})
	if s.events != nil {
		go s.events.Trigger(context.Background(), events.EventExtractComplete, events.Payload{
			GID:      req.GID,
			Filename: filepath.Base(res.ArchivePath),
			Path:     res.DestDir,
		})
	}
	return &res, nil
}

// onExtractTaskEvent runs post-download Mega.nz decryption (if applicable) followed by
// automatic archive extraction (including waiting for all sibling parts of a package).
func (s *Server) onExtractTaskEvent(method, gid string) {
	if method != "aria2.onDownloadComplete" {
		return
	}
	megaSpec, hasMega := s.takeMegaDecrypt(gid)
	autoExtract := s.extract.Config().Enabled
	if !hasMega && !autoExtract {
		return
	}
	snap, ok := s.mgr.Get(gid)
	if !ok {
		return
	}

	go func() {
		outPath := s.mgr.ResolveOutPath(snap)

		// Step 1: Decrypt Mega.nz AES-128-CTR payload in place BEFORE any archive extraction.
		if hasMega && outPath != "" {
			if err := hoster.DecryptMegaFile(outPath, megaSpec.KeyHex, megaSpec.NonceHex); err != nil {
				s.broadcastCustomEvent("gdl.onExtractError", map[string]any{
					"gid":         gid,
					"archivePath": outPath,
					"error":       "mega decrypt: " + err.Error(),
				})
				return
			}
		}

		if !autoExtract {
			return
		}

		// Step 2: Determine extraction targets, waiting for all sibling parts in a package.
		var targets []string
		if snap.PackageID != "" && (extract.IsSupported(outPath) || extract.IsSecondaryPart(outPath)) {
			siblings := s.tasksByPackage(snap.PackageID)
			for _, sib := range siblings {
				if sib.Status != gdl.StatusComplete {
					// Still waiting for remaining archive parts in this package.
					return
				}
			}
			for _, sib := range siblings {
				sibPath := s.mgr.ResolveOutPath(sib)
				if extract.IsSupported(sibPath) && !extract.IsSecondaryPart(sibPath) {
					targets = append(targets, sibPath)
				}
			}
		} else if extract.IsSupported(outPath) && !extract.IsSecondaryPart(outPath) {
			targets = append(targets, outPath)
		} else if snap.BTSnapshot != nil {
			for _, f := range snap.BTSnapshot.Files {
				if f.Selected && extract.IsSupported(f.Path) && !extract.IsSecondaryPart(f.Path) {
					targets = append(targets, f.Path)
				}
			}
		}
		if len(targets) == 0 {
			return
		}

		for _, archivePath := range targets {
			if !s.markArchiveExtracted(archivePath) {
				continue
			}
			format := extract.DetectFormat(archivePath)
			s.broadcastCustomEvent("gdl.onExtractStart", map[string]any{
				"gid":         gid,
				"archivePath": archivePath,
				"format":      string(format),
			})
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
			res, err := s.extract.Extract(ctx, archivePath, extract.Options{})
			cancel()
			if err != nil {
				s.broadcastCustomEvent("gdl.onExtractError", map[string]any{
					"gid":         gid,
					"archivePath": archivePath,
					"error":       err.Error(),
				})
				continue
			}
			s.broadcastCustomEvent("gdl.onExtractComplete", map[string]any{
				"gid":            gid,
				"archivePath":    res.ArchivePath,
				"destDir":        res.DestDir,
				"format":         res.Format,
				"filesExtracted": res.FilesExtracted,
				"totalBytes":     res.TotalBytes,
				"deletedArchive": res.DeletedArchive,
				"durationMs":     res.DurationMs,
			})
			if s.events != nil {
				s.events.Trigger(context.Background(), events.EventExtractComplete, events.Payload{
					GID:      gid,
					Filename: filepath.Base(res.ArchivePath),
					Path:     res.DestDir,
				})
			}
		}
	}()
}
