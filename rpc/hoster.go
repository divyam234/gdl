package rpc

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/divyam234/gdl/hoster"
)

func (s *Server) methodListHosters() any {
	return s.hoster.ListHosters()
}

type resolveHosterParams struct {
	URL          string `json:"url"`
	PreferDebrid bool   `json:"preferDebrid"`
}

func (s *Server) methodResolveHoster(params []json.RawMessage) (any, error) {
	if len(params) < 1 {
		return nil, fmt.Errorf("missing resolveHoster params")
	}
	var p resolveHosterParams
	if err := json.Unmarshal(params[0], &p); err != nil {
		// Also accept plain string URL
		var rawURL string
		if serr := json.Unmarshal(params[0], &rawURL); serr == nil {
			p.URL = rawURL
		} else {
			return nil, fmt.Errorf("invalid resolveHoster params: %w", err)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	return s.hoster.Resolve(ctx, p.URL, p.PreferDebrid)
}

func (s *Server) methodListAccounts() any {
	return s.hoster.Accounts.List()
}

func (s *Server) methodSaveAccount(params []json.RawMessage) (any, error) {
	if len(params) < 1 {
		return nil, fmt.Errorf("missing account parameter")
	}
	var acct hoster.Account
	if err := json.Unmarshal(params[0], &acct); err != nil {
		return nil, fmt.Errorf("invalid account parameter: %w", err)
	}
	saved, err := s.hoster.Accounts.Save(acct)
	if err != nil {
		return nil, err
	}
	if st := s.mgr.Store(); st != nil {
		_ = st.SetOptions(s.hoster.Accounts.SaveToOptions())
	}
	return saved, nil
}

func (s *Server) methodDeleteAccount(params []json.RawMessage) (any, error) {
	if len(params) < 1 {
		return nil, fmt.Errorf("missing account id")
	}
	var id string
	if err := json.Unmarshal(params[0], &id); err != nil {
		return nil, fmt.Errorf("invalid account id: %w", err)
	}
	deleted := s.hoster.Accounts.Delete(id)
	if deleted {
		if st := s.mgr.Store(); st != nil {
			_ = st.SetOptions(s.hoster.Accounts.SaveToOptions())
		}
	}
	return map[string]any{"deleted": deleted}, nil
}

func (s *Server) methodVerifyAccount(params []json.RawMessage) (any, error) {
	if len(params) < 1 {
		return nil, fmt.Errorf("missing account id")
	}
	var id string
	if err := json.Unmarshal(params[0], &id); err != nil {
		return nil, fmt.Errorf("invalid account id: %w", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	updated, err := s.hoster.VerifyAccount(ctx, id)
	if st := s.mgr.Store(); st != nil {
		_ = st.SetOptions(s.hoster.Accounts.SaveToOptions())
	}
	if err != nil {
		return nil, err
	}
	return updated, nil
}
