package hoster

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"strings"
	"time"
)

// ResolvedFile represents a single direct-downloadable file produced by a hoster or Debrid resolver.
type ResolvedFile struct {
	URL          string            `json:"url"`
	Filename     string            `json:"filename"`
	Size         int64             `json:"size,omitempty"`
	Headers      map[string]string `json:"headers,omitempty"`
	Referer      string            `json:"referer,omitempty"`
	MegaKeyHex   string            `json:"megaKeyHex,omitempty"`
	MegaNonceHex string            `json:"megaNonceHex,omitempty"`
}

// ResolvedResult holds the output of resolving a filehoster or Debrid link.
type ResolvedResult struct {
	Provider    string         `json:"provider"`
	PackageName string         `json:"packageName,omitempty"`
	ViaDebrid   bool           `json:"viaDebrid,omitempty"`
	Files       []ResolvedFile `json:"files"`
}

// HosterInfo describes a registered hoster plugin for discovery over RPC.
type HosterInfo struct {
	Name    string   `json:"name"`
	Domains []string `json:"domains"`
}

// Resolver is implemented by each pure-Go filehoster plugin.
type Resolver interface {
	Name() string
	Domains() []string
	Match(u *url.URL) bool
	Resolve(ctx context.Context, client *http.Client, rawURL string, acct *Account) (*ResolvedResult, error)
}

// Service coordinates all registered hoster resolvers, Debrid unrestricting, and AccountManager.
type Service struct {
	Accounts   *AccountManager
	Endpoints  DebridEndpoints
	httpClient *http.Client
	resolvers  []Resolver
}

// NewService creates a hoster Service preloaded with all built-in pure-Go hoster plugins.
func NewService() *Service {
	return &Service{
		Accounts: NewAccountManager(),
		httpClient: &http.Client{
			Timeout: 20 * time.Second,
		},
		resolvers: []Resolver{
			&MegaResolver{},
			&MediaFireResolver{},
			&GofileResolver{},
			&PixeldrainResolver{},
			&BuzzheavierResolver{},
			&OneFichierResolver{},
			&GoogleDriveResolver{},
			&DropboxResolver{},
			&GitHubReleasesResolver{},
		},
	}
}

// SetHTTPClient overrides the underlying HTTP client.
func (s *Service) SetHTTPClient(c *http.Client) {
	if c != nil {
		s.httpClient = c
	}
}

// AddResolver prepends a custom or test resolver so it takes precedence over built-ins.
func (s *Service) AddResolver(r Resolver) {
	if r != nil {
		s.resolvers = append([]Resolver{r}, s.resolvers...)
	}
}

// MatchHoster reports whether rawURL matches any registered built-in hoster plugin.
func (s *Service) MatchHoster(rawURL string) bool {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return false
	}
	for _, r := range s.resolvers {
		if r.Match(u) {
			return true
		}
	}
	return false
}

// ShouldAutoResolve reports whether rawURL should be passed through Resolve before downloading
// (either because a built-in hoster plugin matches or at least one Debrid account is enabled).
func (s *Service) ShouldAutoResolve(rawURL string) bool {
	if s.MatchHoster(rawURL) {
		return true
	}
	return s.Accounts != nil && len(s.Accounts.EnabledDebridAccounts()) > 0
}

// ListHosters returns metadata for all registered built-in hoster plugins.
func (s *Service) ListHosters() []HosterInfo {
	out := make([]HosterInfo, 0, len(s.resolvers))
	for _, r := range s.resolvers {
		out = append(out, HosterInfo{Name: r.Name(), Domains: r.Domains()})
	}
	return out
}

// Resolve resolves rawURL via a matching built-in hoster plugin, falling back to (or preferring)
// an enabled Debrid account when preferDebrid is true or no direct hoster succeeds.
func (s *Service) Resolve(ctx context.Context, rawURL string, preferDebrid bool) (*ResolvedResult, error) {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return nil, fmt.Errorf("invalid URL %q", rawURL)
	}

	if preferDebrid {
		for _, acct := range s.Accounts.EnabledDebridAccounts() {
			if res, derr := UnrestrictViaDebrid(ctx, s.httpClient, acct, rawURL, s.Endpoints); derr == nil && len(res.Files) > 0 {
				return res, nil
			}
		}
	}

	for _, r := range s.resolvers {
		if r.Match(u) {
			var acctPtr *Account
			if acct, ok := s.Accounts.FindEnabledByProvider(r.Name()); ok {
				acctPtr = &acct
			}
			res, rerr := r.Resolve(ctx, s.httpClient, rawURL, acctPtr)
			if rerr == nil && len(res.Files) > 0 {
				return res, nil
			}
			// Fallback to Debrid if direct hoster failed
			for _, acct := range s.Accounts.EnabledDebridAccounts() {
				if dres, derr := UnrestrictViaDebrid(ctx, s.httpClient, acct, rawURL, s.Endpoints); derr == nil && len(dres.Files) > 0 {
					return dres, nil
				}
			}
			return nil, rerr
		}
	}

	// No built-in hoster matched; try Debrid accounts if configured.
	for _, acct := range s.Accounts.EnabledDebridAccounts() {
		if dres, derr := UnrestrictViaDebrid(ctx, s.httpClient, acct, rawURL, s.Endpoints); derr == nil && len(dres.Files) > 0 {
			return dres, nil
		}
	}
	return nil, fmt.Errorf("no hoster plugin or debrid provider matched %q", u.Hostname())
}

// VerifyAccount verifies a stored account by ID and updates its persisted status/quota.
func (s *Service) VerifyAccount(ctx context.Context, id string) (Account, error) {
	acct, ok := s.Accounts.GetRaw(id)
	if !ok {
		return Account{}, fmt.Errorf("account %q not found", id)
	}
	info, err := VerifyDebridAccount(ctx, s.httpClient, acct, s.Endpoints)
	now := time.Now().Unix()
	if err != nil {
		updated, _ := s.Accounts.UpdateStatus(id, "invalid", err.Error(), now)
		return updated, err
	}
	updated, _ := s.Accounts.UpdateStatus(id, "valid", info, now)
	return updated, nil
}

// --- Built-in Hoster Plugins ---

func filenameFromPath(rawURL string) string {
	u, err := url.Parse(rawURL)
	if err != nil {
		return "download"
	}
	base := path.Base(u.Path)
	if base == "" || base == "." || base == "/" {
		return "download"
	}
	if unesc, err := url.PathUnescape(base); err == nil && unesc != "" {
		base = unesc
	}
	return base
}

// MediaFireResolver scrapes the direct download button href from a MediaFire file page.
type MediaFireResolver struct{}

var mediaFireDirectRE = regexp.MustCompile(`https?://download\d*\.mediafire\.com/[^"'<> \t\r\n]+`)

func (r *MediaFireResolver) Name() string      { return "mediafire" }
func (r *MediaFireResolver) Domains() []string { return []string{"mediafire.com"} }
func (r *MediaFireResolver) Match(u *url.URL) bool {
	return strings.Contains(strings.ToLower(u.Hostname()), "mediafire.com")
}
func (r *MediaFireResolver) Resolve(ctx context.Context, client *http.Client, rawURL string, _ *Account) (*ResolvedResult, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	direct := mediaFireDirectRE.FindString(string(body))
	if direct == "" {
		return nil, fmt.Errorf("mediafire direct link not found on page")
	}
	fn := filenameFromPath(direct)
	return &ResolvedResult{
		Provider:    "mediafire",
		PackageName: fn,
		Files:       []ResolvedFile{{URL: direct, Filename: fn, Referer: rawURL}},
	}, nil
}

// GofileResolver resolves gofile.io/d/<id> folders via the Gofile API.
type GofileResolver struct {
	APIBase string
}

var gofileIDRE = regexp.MustCompile(`gofile\.io/d/([A-Za-z0-9]+)`)

func (r *GofileResolver) Name() string      { return "gofile" }
func (r *GofileResolver) Domains() []string { return []string{"gofile.io"} }
func (r *GofileResolver) Match(u *url.URL) bool {
	return strings.Contains(strings.ToLower(u.Hostname()), "gofile.io")
}
func (r *GofileResolver) Resolve(ctx context.Context, client *http.Client, rawURL string, acct *Account) (*ResolvedResult, error) {
	m := gofileIDRE.FindStringSubmatch(rawURL)
	if len(m) != 2 {
		return nil, fmt.Errorf("invalid gofile URL (expected gofile.io/d/<id>)")
	}
	contentID := m[1]
	base := r.APIBase
	if base == "" {
		base = "https://api.gofile.io"
	}
	token := ""
	if acct != nil && acct.APIKey != "" {
		token = acct.APIKey
	} else {
		tReq, _ := http.NewRequestWithContext(ctx, http.MethodPost, base+"/accounts", nil)
		tResp, err := client.Do(tReq)
		if err != nil {
			return nil, err
		}
		var tOut struct {
			Data struct {
				Token string `json:"token"`
			} `json:"data"`
		}
		_ = json.NewDecoder(tResp.Body).Decode(&tOut)
		_ = tResp.Body.Close()
		token = tOut.Data.Token
	}

	cReq, _ := http.NewRequestWithContext(ctx, http.MethodGet, base+"/contents/"+contentID+"?wt=4fd6sg89d7s6", nil)
	if token != "" {
		cReq.Header.Set("Authorization", "Bearer "+token)
	}
	cResp, err := client.Do(cReq)
	if err != nil {
		return nil, err
	}
	defer cResp.Body.Close()
	var cOut struct {
		Status string `json:"status"`
		Data   struct {
			Name     string `json:"name"`
			Children map[string]struct {
				Type string `json:"type"`
				Name string `json:"name"`
				Size int64  `json:"size"`
				Link string `json:"link"`
			} `json:"children"`
		} `json:"data"`
	}
	if err := json.NewDecoder(cResp.Body).Decode(&cOut); err != nil || cOut.Status != "ok" {
		return nil, fmt.Errorf("gofile contents lookup failed")
	}
	var files []ResolvedFile
	for _, ch := range cOut.Data.Children {
		if ch.Link == "" {
			continue
		}
		hdrs := map[string]string{}
		if token != "" {
			hdrs["Cookie"] = "accountToken=" + token
		}
		files = append(files, ResolvedFile{
			URL:      ch.Link,
			Filename: ch.Name,
			Size:     ch.Size,
			Headers:  hdrs,
		})
	}
	if len(files) == 0 {
		return nil, fmt.Errorf("gofile folder contained no downloadable files")
	}
	return &ResolvedResult{Provider: "gofile", PackageName: cOut.Data.Name, Files: files}, nil
}

// PixeldrainResolver converts pixeldrain.com/u/<id> to /api/file/<id>?download and fetches metadata.
type PixeldrainResolver struct {
	APIBase string
}

var pixeldrainIDRE = regexp.MustCompile(`pixeldrain\.com/(?:u|file)/([A-Za-z0-9_-]+)`)

func (r *PixeldrainResolver) Name() string      { return "pixeldrain" }
func (r *PixeldrainResolver) Domains() []string { return []string{"pixeldrain.com"} }
func (r *PixeldrainResolver) Match(u *url.URL) bool {
	return strings.Contains(strings.ToLower(u.Hostname()), "pixeldrain.com")
}
func (r *PixeldrainResolver) Resolve(ctx context.Context, client *http.Client, rawURL string, _ *Account) (*ResolvedResult, error) {
	m := pixeldrainIDRE.FindStringSubmatch(rawURL)
	if len(m) != 2 {
		return nil, fmt.Errorf("invalid pixeldrain URL")
	}
	id := m[1]
	base := r.APIBase
	if base == "" {
		base = "https://pixeldrain.com"
	}
	fn := id
	var size int64
	if req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/api/file/"+id+"/info", nil); err == nil {
		if resp, err := client.Do(req); err == nil {
			var info struct {
				Name string `json:"name"`
				Size int64  `json:"size"`
			}
			if json.NewDecoder(resp.Body).Decode(&info) == nil && info.Name != "" {
				fn = info.Name
				size = info.Size
			}
			_ = resp.Body.Close()
		}
	}
	return &ResolvedResult{
		Provider:    "pixeldrain",
		PackageName: fn,
		Files: []ResolvedFile{
			{URL: base + "/api/file/" + id + "?download", Filename: fn, Size: size},
		},
	}, nil
}

// BuzzheavierResolver resolves buzzheavier.com / bzzhr.co links via the HX-Redirect header.
type BuzzheavierResolver struct{}

func (r *BuzzheavierResolver) Name() string      { return "buzzheavier" }
func (r *BuzzheavierResolver) Domains() []string { return []string{"buzzheavier.com", "bzzhr.co"} }
func (r *BuzzheavierResolver) Match(u *url.URL) bool {
	h := strings.ToLower(u.Hostname())
	return strings.Contains(h, "buzzheavier.com") || strings.Contains(h, "bzzhr.co")
}
func (r *BuzzheavierResolver) Resolve(ctx context.Context, client *http.Client, rawURL string, _ *Account) (*ResolvedResult, error) {
	dlEndpoint := strings.TrimRight(rawURL, "/") + "/download"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, dlEndpoint, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("HX-Current-URL", rawURL)
	req.Header.Set("HX-Request", "true")
	req.Header.Set("Referer", rawURL)
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	hx := strings.TrimSpace(resp.Header.Get("HX-Redirect"))
	if hx == "" {
		return nil, fmt.Errorf("buzzheavier did not return HX-Redirect header")
	}
	if strings.HasPrefix(hx, "/") {
		if u, err := url.Parse(rawURL); err == nil {
			hx = u.Scheme + "://" + u.Host + hx
		}
	}
	fn := filenameFromPath(hx)
	return &ResolvedResult{
		Provider:    "buzzheavier",
		PackageName: fn,
		Files:       []ResolvedFile{{URL: hx, Filename: fn, Referer: rawURL}},
	}, nil
}

// OneFichierResolver uses 1Fichier's official download token API when an API key is configured.
type OneFichierResolver struct {
	APIBase string
}

func (r *OneFichierResolver) Name() string      { return "1fichier" }
func (r *OneFichierResolver) Domains() []string { return []string{"1fichier.com"} }
func (r *OneFichierResolver) Match(u *url.URL) bool {
	return strings.Contains(strings.ToLower(u.Hostname()), "1fichier.com")
}
func (r *OneFichierResolver) Resolve(ctx context.Context, client *http.Client, rawURL string, acct *Account) (*ResolvedResult, error) {
	if acct == nil || strings.TrimSpace(acct.APIKey) == "" {
		return nil, fmt.Errorf("1fichier requires an API key in Accounts or an active Debrid account")
	}
	base := r.APIBase
	if base == "" {
		base = "https://api.1fichier.com"
	}
	body, _ := json.Marshal(map[string]any{"url": rawURL})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/v1/download/get_token.cgi", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+acct.APIKey)
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	var out struct {
		Status string `json:"status"`
		URL    string `json:"url"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil || out.Status != "OK" || out.URL == "" {
		return nil, fmt.Errorf("1fichier token API failed")
	}
	fn := filenameFromPath(out.URL)
	return &ResolvedResult{
		Provider:    "1fichier",
		PackageName: fn,
		Files:       []ResolvedFile{{URL: out.URL, Filename: fn}},
	}, nil
}

// GoogleDriveResolver converts Google Drive share URLs into direct confirm=t download links
// (bypassing the large-file virus-scan warning page).
type GoogleDriveResolver struct{}

var gdriveFileIDRE = regexp.MustCompile(`(?:/file/d/|/d/|[?&]id=)([A-Za-z0-9_-]{10,})`)

func (r *GoogleDriveResolver) Name() string      { return "gdrive" }
func (r *GoogleDriveResolver) Domains() []string { return []string{"drive.google.com", "drive.usercontent.google.com"} }
func (r *GoogleDriveResolver) Match(u *url.URL) bool {
	h := strings.ToLower(u.Hostname())
	return h == "drive.google.com" || h == "drive.usercontent.google.com"
}
func (r *GoogleDriveResolver) Resolve(_ context.Context, _ *http.Client, rawURL string, _ *Account) (*ResolvedResult, error) {
	m := gdriveFileIDRE.FindStringSubmatch(rawURL)
	if len(m) != 2 {
		return nil, fmt.Errorf("could not extract Google Drive file ID from %q", rawURL)
	}
	id := m[1]
	direct := "https://drive.usercontent.google.com/download?id=" + url.QueryEscape(id) + "&export=download&confirm=t"
	return &ResolvedResult{
		Provider:    "gdrive",
		PackageName: "gdrive-" + id,
		Files:       []ResolvedFile{{URL: direct, Filename: "gdrive-" + id}},
	}, nil
}

// DropboxResolver transforms Dropbox share URLs into direct dl=1 download URLs.
type DropboxResolver struct{}

func (r *DropboxResolver) Name() string      { return "dropbox" }
func (r *DropboxResolver) Domains() []string { return []string{"dropbox.com"} }
func (r *DropboxResolver) Match(u *url.URL) bool {
	return strings.Contains(strings.ToLower(u.Hostname()), "dropbox.com")
}
func (r *DropboxResolver) Resolve(_ context.Context, _ *http.Client, rawURL string, _ *Account) (*ResolvedResult, error) {
	u, err := url.Parse(rawURL)
	if err != nil {
		return nil, err
	}
	q := u.Query()
	q.Set("dl", "1")
	u.RawQuery = q.Encode()
	fn := filenameFromPath(u.String())
	return &ResolvedResult{
		Provider:    "dropbox",
		PackageName: fn,
		Files:       []ResolvedFile{{URL: u.String(), Filename: fn}},
	}, nil
}

// GitHubReleasesResolver resolves github.com/<owner>/<repo>/releases[/tag/<tag>] to all release assets.
type GitHubReleasesResolver struct {
	APIBase string
}

var ghReleaseRE = regexp.MustCompile(`github\.com/([^/]+)/([^/]+)/releases(?:/tag/([^/?#]+)|/latest)?`)

func (r *GitHubReleasesResolver) Name() string      { return "github" }
func (r *GitHubReleasesResolver) Domains() []string { return []string{"github.com"} }
func (r *GitHubReleasesResolver) Match(u *url.URL) bool {
	return strings.EqualFold(u.Hostname(), "github.com") && strings.Contains(u.Path, "/releases")
}
func (r *GitHubReleasesResolver) Resolve(ctx context.Context, client *http.Client, rawURL string, acct *Account) (*ResolvedResult, error) {
	m := ghReleaseRE.FindStringSubmatch(rawURL)
	if len(m) < 3 {
		return nil, fmt.Errorf("invalid GitHub release URL")
	}
	owner, repo, tag := m[1], m[2], m[3]
	base := r.APIBase
	if base == "" {
		base = "https://api.github.com"
	}
	endpoint := fmt.Sprintf("%s/repos/%s/%s/releases/latest", base, owner, repo)
	if tag != "" {
		endpoint = fmt.Sprintf("%s/repos/%s/%s/releases/tags/%s", base, owner, repo, url.PathEscape(tag))
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	if acct != nil && acct.APIKey != "" {
		req.Header.Set("Authorization", "Bearer "+acct.APIKey)
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("GitHub API HTTP %d", resp.StatusCode)
	}
	var rel struct {
		TagName string `json:"tag_name"`
		Name    string `json:"name"`
		Assets  []struct {
			Name               string `json:"name"`
			Size               int64  `json:"size"`
			BrowserDownloadURL string `json:"browser_download_url"`
		} `json:"assets"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&rel); err != nil {
		return nil, err
	}
	var files []ResolvedFile
	for _, a := range rel.Assets {
		if a.BrowserDownloadURL != "" {
			files = append(files, ResolvedFile{URL: a.BrowserDownloadURL, Filename: a.Name, Size: a.Size})
		}
	}
	if len(files) == 0 {
		return nil, fmt.Errorf("GitHub release %s has no assets", rel.TagName)
	}
	pkgName := fmt.Sprintf("%s-%s", repo, rel.TagName)
	return &ResolvedResult{Provider: "github", PackageName: pkgName, Files: files}, nil
}
