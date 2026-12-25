package rpc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/divyam234/gdl"
	"github.com/divyam234/gdl/events"
	"github.com/divyam234/gdl/proxy"
	"github.com/divyam234/gdl/scheduler"
)

// SchedulerService returns the server's bandwidth/queue scheduler service.
func (s *Server) SchedulerService() *scheduler.Service { return s.scheduler }

// EventsService returns the server's lifecycle event hooks service.
func (s *Server) EventsService() *events.Service { return s.events }

// ProxyPool returns the server's proxy pool.
func (s *Server) ProxyPool() *proxy.Pool { return s.proxies }

// ApplyScheduleRule enforces the currently active scheduler rule on the download manager.
func (s *Server) ApplyScheduleRule(active *scheduler.Rule) {
	if active == nil {
		return
	}
	switch active.Action {
	case "pause":
		s.mgr.PauseAll()
	case "resume":
		s.mgr.UnpauseAll()
	case "limit":
		s.mgr.Client().UpdateConfig(func(cfg *gdl.Config) {
			cfg.GlobalRateLimit = active.DownloadLimit
			if active.UploadLimit >= 0 {
				cfg.GlobalUploadLimit = active.UploadLimit
			}
		})
		s.mgr.SyncGlobalRateLimits()
	}
}

func (s *Server) onAutomationTaskEvent(method, gid string) {
	if s.proxies != nil {
		switch method {
		case "aria2.onDownloadComplete":
			if proxyID, ok := s.takeTaskProxy(gid); ok {
				s.proxies.ReportSuccess(proxyID)
			}
		case "aria2.onDownloadError":
			if proxyID, ok := s.takeTaskProxy(gid); ok {
				s.proxies.ReportFailure(proxyID)
			}
		}
	}
	if s.events == nil {
		return
	}
	switch method {
	case "aria2.onDownloadComplete":
		snap, ok := s.mgr.Get(gid)
		if !ok {
			return
		}
		outPath := s.mgr.ResolveOutPath(snap)
		payload := events.Payload{
			GID:         gid,
			PackageID:   snap.PackageID,
			PackageName: snap.PackageName,
			Filename:    filepath.Base(outPath),
			Path:        outPath,
		}
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			s.events.Trigger(ctx, events.EventTaskComplete, payload)

			if snap.PackageID != "" {
				allDone := true
				for _, t := range s.mgr.ListByStatus() {
					if t.PackageID == snap.PackageID && t.Status != gdl.StatusComplete {
						allDone = false
						break
					}
				}
				if allDone {
					s.events.Trigger(ctx, events.EventPackageComplete, payload)
				}
			}

			gs := s.mgr.GlobalStat()
			if gs.NumActive == 0 && gs.NumWaiting == 0 {
				s.events.Trigger(ctx, events.EventQueueEmpty, payload)
			}
		}()

	case "aria2.onDownloadError":
		snap, ok := s.mgr.Get(gid)
		if !ok {
			return
		}
		errMsg := ""
		if snap.Err != nil {
			errMsg = snap.Err.Error()
		}
		payload := events.Payload{
			GID:         gid,
			PackageID:   snap.PackageID,
			PackageName: snap.PackageName,
			Error:       errMsg,
		}
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			s.events.Trigger(ctx, events.EventError, payload)
		}()
	}
}

// --- Scheduler RPC ---

func (s *Server) methodListScheduleRules() []scheduler.Rule {
	return s.scheduler.List()
}

func (s *Server) methodSaveScheduleRule(params []json.RawMessage) (scheduler.Rule, error) {
	if len(params) < 1 {
		return scheduler.Rule{}, errors.New("missing schedule rule parameter")
	}
	var rule scheduler.Rule
	if err := json.Unmarshal(params[0], &rule); err != nil {
		return scheduler.Rule{}, fmt.Errorf("invalid schedule rule: %w", err)
	}
	saved, err := s.scheduler.Save(rule)
	if err != nil {
		return scheduler.Rule{}, err
	}
	if st := s.mgr.Store(); st != nil {
		_ = st.SetOptions(s.scheduler.SaveToOptions())
	}
	return saved, nil
}

func (s *Server) methodDeleteScheduleRule(params []json.RawMessage) (map[string]any, error) {
	if len(params) < 1 {
		return nil, errors.New("missing schedule rule id")
	}
	var id string
	if err := json.Unmarshal(params[0], &id); err != nil {
		return nil, fmt.Errorf("invalid schedule rule id: %w", err)
	}
	deleted := s.scheduler.Delete(strings.TrimSpace(id))
	if deleted {
		if st := s.mgr.Store(); st != nil {
			_ = st.SetOptions(s.scheduler.SaveToOptions())
		}
	}
	return map[string]any{"deleted": deleted}, nil
}

// --- Event Hooks RPC ---

func (s *Server) methodListEventHooks() []events.Hook {
	return s.events.List()
}

func (s *Server) methodSaveEventHook(params []json.RawMessage) (events.Hook, error) {
	if len(params) < 1 {
		return events.Hook{}, errors.New("missing event hook parameter")
	}
	var h events.Hook
	if err := json.Unmarshal(params[0], &h); err != nil {
		return events.Hook{}, fmt.Errorf("invalid event hook: %w", err)
	}
	saved, err := s.events.Save(h)
	if err != nil {
		return events.Hook{}, err
	}
	if st := s.mgr.Store(); st != nil {
		_ = st.SetOptions(s.events.SaveToOptions())
	}
	return saved, nil
}

func (s *Server) methodDeleteEventHook(params []json.RawMessage) (map[string]any, error) {
	if len(params) < 1 {
		return nil, errors.New("missing event hook id")
	}
	var id string
	if err := json.Unmarshal(params[0], &id); err != nil {
		return nil, fmt.Errorf("invalid event hook id: %w", err)
	}
	deleted := s.events.Delete(strings.TrimSpace(id))
	if deleted {
		if st := s.mgr.Store(); st != nil {
			_ = st.SetOptions(s.events.SaveToOptions())
		}
	}
	return map[string]any{"deleted": deleted}, nil
}

func (s *Server) methodTestEventHook(params []json.RawMessage) (map[string]any, error) {
	if len(params) < 1 {
		return nil, errors.New("missing event hook id")
	}
	var id string
	if err := json.Unmarshal(params[0], &id); err != nil {
		return nil, fmt.Errorf("invalid event hook id: %w", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if err := s.events.TestHook(ctx, strings.TrimSpace(id)); err != nil {
		return nil, err
	}
	return map[string]any{"ok": true}, nil
}

// --- Proxy Pool RPC ---

func (s *Server) methodListProxies() []proxy.Entry {
	return s.proxies.ListMasked()
}

func (s *Server) methodSaveProxy(params []json.RawMessage) (proxy.Entry, error) {
	if len(params) < 1 {
		return proxy.Entry{}, errors.New("missing proxy parameter")
	}
	var entry proxy.Entry
	if err := json.Unmarshal(params[0], &entry); err != nil {
		return proxy.Entry{}, fmt.Errorf("invalid proxy entry: %w", err)
	}
	saved, err := s.proxies.Save(entry)
	if err != nil {
		return proxy.Entry{}, err
	}
	if st := s.mgr.Store(); st != nil {
		_ = st.SetOptions(s.proxies.SaveToOptions())
	}
	if saved.Password != "" {
		saved.Password = proxy.MaskedPassword
	}
	return saved, nil
}

func (s *Server) methodDeleteProxy(params []json.RawMessage) (map[string]any, error) {
	if len(params) < 1 {
		return nil, errors.New("missing proxy id")
	}
	var id string
	if err := json.Unmarshal(params[0], &id); err != nil {
		return nil, fmt.Errorf("invalid proxy id: %w", err)
	}
	deleted := s.proxies.Delete(strings.TrimSpace(id))
	if deleted {
		if st := s.mgr.Store(); st != nil {
			_ = st.SetOptions(s.proxies.SaveToOptions())
		}
	}
	return map[string]any{"deleted": deleted}, nil
}
