package hoster

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
)

// DebridEndpoints allows overriding API base URLs (primarily for unit tests).
type DebridEndpoints struct {
	RealDebrid string
	AllDebrid  string
	TorBox     string
	Premiumize string
}

func (e DebridEndpoints) realDebrid() string {
	if e.RealDebrid != "" {
		return strings.TrimRight(e.RealDebrid, "/")
	}
	return "https://api.real-debrid.com/rest/1.0"
}

func (e DebridEndpoints) allDebrid() string {
	if e.AllDebrid != "" {
		return strings.TrimRight(e.AllDebrid, "/")
	}
	return "https://api.alldebrid.com/v4"
}

func (e DebridEndpoints) torBox() string {
	if e.TorBox != "" {
		return strings.TrimRight(e.TorBox, "/")
	}
	return "https://api.torbox.app/v1/api"
}

func (e DebridEndpoints) premiumize() string {
	if e.Premiumize != "" {
		return strings.TrimRight(e.Premiumize, "/")
	}
	return "https://www.premiumize.me/api"
}

// VerifyDebridAccount checks an account's API key against the Debrid provider and returns a human-readable quota/status summary.
func VerifyDebridAccount(ctx context.Context, client *http.Client, acct Account, ep DebridEndpoints) (string, error) {
	if strings.TrimSpace(acct.APIKey) == "" {
		return "", fmt.Errorf("apiKey is required for %s", acct.Provider)
	}
	switch strings.ToLower(strings.TrimSpace(acct.Provider)) {
	case "realdebrid":
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, ep.realDebrid()+"/user", nil)
		req.Header.Set("Authorization", "Bearer "+acct.APIKey)
		resp, err := client.Do(req)
		if err != nil {
			return "", err
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			return "", fmt.Errorf("Real-Debrid HTTP %d", resp.StatusCode)
		}
		var u struct {
			Username   string `json:"username"`
			Type       string `json:"type"`
			Expiration string `json:"expiration"`
		}
		if err := json.NewDecoder(resp.Body).Decode(&u); err != nil {
			return "", err
		}
		return fmt.Sprintf("%s (%s, exp %s)", u.Username, u.Type, u.Expiration), nil

	case "alldebrid":
		uStr := fmt.Sprintf("%s/user?agent=gdl&apikey=%s", ep.allDebrid(), url.QueryEscape(acct.APIKey))
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, uStr, nil)
		resp, err := client.Do(req)
		if err != nil {
			return "", err
		}
		defer resp.Body.Close()
		var out struct {
			Status string `json:"status"`
			Data   struct {
				User struct {
					Username  string `json:"username"`
					IsPremium bool   `json:"isPremium"`
				} `json:"user"`
			} `json:"data"`
		}
		if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
			return "", err
		}
		if out.Status != "success" {
			return "", fmt.Errorf("AllDebrid verification failed (status=%s)", out.Status)
		}
		tier := "free"
		if out.Data.User.IsPremium {
			tier = "premium"
		}
		return fmt.Sprintf("%s (%s)", out.Data.User.Username, tier), nil

	case "torbox":
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, ep.torBox()+"/user/me", nil)
		req.Header.Set("Authorization", "Bearer "+acct.APIKey)
		resp, err := client.Do(req)
		if err != nil {
			return "", err
		}
		defer resp.Body.Close()
		var out struct {
			Success bool `json:"success"`
			Data    struct {
				Email string `json:"email"`
				Plan  int    `json:"plan"`
			} `json:"data"`
		}
		if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
			return "", err
		}
		if !out.Success {
			return "", fmt.Errorf("TorBox verification failed")
		}
		return fmt.Sprintf("%s (plan %d)", out.Data.Email, out.Data.Plan), nil

	case "premiumize":
		uStr := fmt.Sprintf("%s/account/info?apikey=%s", ep.premiumize(), url.QueryEscape(acct.APIKey))
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, uStr, nil)
		resp, err := client.Do(req)
		if err != nil {
			return "", err
		}
		defer resp.Body.Close()
		var out struct {
			Status     string  `json:"status"`
			CustomerID string  `json:"customer_id"`
			LimitUsed  float64 `json:"limit_used"`
		}
		if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
			return "", err
		}
		if out.Status != "success" {
			return "", fmt.Errorf("Premiumize verification failed")
		}
		return fmt.Sprintf("customer %s (%.0f%% fair-use)", out.CustomerID, out.LimitUsed*100), nil
	}
	return "saved (no remote verifier for provider)", nil
}

// UnrestrictViaDebrid unrestricts a filehoster URL using the given Debrid account.
func UnrestrictViaDebrid(ctx context.Context, client *http.Client, acct Account, rawURL string, ep DebridEndpoints) (*ResolvedResult, error) {
	switch strings.ToLower(strings.TrimSpace(acct.Provider)) {
	case "realdebrid":
		form := url.Values{"link": {rawURL}}
		req, _ := http.NewRequestWithContext(ctx, http.MethodPost, ep.realDebrid()+"/unrestrict/link", strings.NewReader(form.Encode()))
		req.Header.Set("Authorization", "Bearer "+acct.APIKey)
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		resp, err := client.Do(req)
		if err != nil {
			return nil, err
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			return nil, fmt.Errorf("Real-Debrid unrestrict HTTP %d", resp.StatusCode)
		}
		var out struct {
			Filename string `json:"filename"`
			Filesize int64  `json:"filesize"`
			Download string `json:"download"`
		}
		if err := json.NewDecoder(resp.Body).Decode(&out); err != nil || out.Download == "" {
			return nil, fmt.Errorf("Real-Debrid returned empty download link")
		}
		return &ResolvedResult{
			Provider:    "realdebrid",
			PackageName: out.Filename,
			ViaDebrid:   true,
			Files: []ResolvedFile{
				{URL: out.Download, Filename: out.Filename, Size: out.Filesize},
			},
		}, nil

	case "alldebrid":
		uStr := fmt.Sprintf("%s/link/unlock?agent=gdl&apikey=%s&link=%s", ep.allDebrid(), url.QueryEscape(acct.APIKey), url.QueryEscape(rawURL))
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, uStr, nil)
		resp, err := client.Do(req)
		if err != nil {
			return nil, err
		}
		defer resp.Body.Close()
		var out struct {
			Status string `json:"status"`
			Data   struct {
				Link     string `json:"link"`
				Filename string `json:"filename"`
				Filesize int64  `json:"filesize"`
			} `json:"data"`
		}
		if err := json.NewDecoder(resp.Body).Decode(&out); err != nil || out.Status != "success" || out.Data.Link == "" {
			return nil, fmt.Errorf("AllDebrid unlock failed")
		}
		return &ResolvedResult{
			Provider:    "alldebrid",
			PackageName: out.Data.Filename,
			ViaDebrid:   true,
			Files: []ResolvedFile{
				{URL: out.Data.Link, Filename: out.Data.Filename, Size: out.Data.Filesize},
			},
		}, nil

	case "torbox":
		uStr := fmt.Sprintf("%s/webdl/requestdl?token=%s&link=%s", ep.torBox(), url.QueryEscape(acct.APIKey), url.QueryEscape(rawURL))
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, uStr, nil)
		req.Header.Set("Authorization", "Bearer "+acct.APIKey)
		resp, err := client.Do(req)
		if err != nil {
			return nil, err
		}
		defer resp.Body.Close()
		var out struct {
			Success bool   `json:"success"`
			Data    string `json:"data"`
		}
		if err := json.NewDecoder(resp.Body).Decode(&out); err != nil || !out.Success || out.Data == "" {
			return nil, fmt.Errorf("TorBox requestdl failed")
		}
		return &ResolvedResult{
			Provider:  "torbox",
			ViaDebrid: true,
			Files: []ResolvedFile{
				{URL: out.Data, Filename: filenameFromPath(out.Data)},
			},
		}, nil

	case "premiumize":
		form := url.Values{"apikey": {acct.APIKey}, "src": {rawURL}}
		req, _ := http.NewRequestWithContext(ctx, http.MethodPost, ep.premiumize()+"/transfer/directdl", strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		resp, err := client.Do(req)
		if err != nil {
			return nil, err
		}
		defer resp.Body.Close()
		var out struct {
			Status   string `json:"status"`
			Filename string `json:"filename"`
			Content  []struct {
				Path string `json:"path"`
				Size int64  `json:"size"`
				Link string `json:"link"`
			} `json:"content"`
		}
		if err := json.NewDecoder(resp.Body).Decode(&out); err != nil || out.Status != "success" || len(out.Content) == 0 {
			return nil, fmt.Errorf("Premiumize directdl failed")
		}
		files := make([]ResolvedFile, 0, len(out.Content))
		for _, c := range out.Content {
			files = append(files, ResolvedFile{URL: c.Link, Filename: c.Path, Size: c.Size})
		}
		return &ResolvedResult{
			Provider:    "premiumize",
			PackageName: out.Filename,
			ViaDebrid:   true,
			Files:       files,
		}, nil
	}
	return nil, fmt.Errorf("unsupported debrid provider %q", acct.Provider)
}
