package rpc

import (
	"bufio"
	"context"
	"crypto/sha1"
	"crypto/rand"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/divyam234/gdl"
	"github.com/divyam234/gdl/bt"
	"github.com/divyam234/gdl/checksum"
	"github.com/divyam234/gdl/compat"
	"github.com/divyam234/gdl/engine"
	"github.com/divyam234/gdl/extract"
	"github.com/divyam234/gdl/events"
	"github.com/divyam234/gdl/proxy"
	"github.com/divyam234/gdl/scheduler"
	"github.com/divyam234/gdl/hoster"
	"github.com/divyam234/gdl/linkgrabber"
	"github.com/divyam234/gdl/packagizer"
	"github.com/divyam234/gdl/media"
	"github.com/divyam234/gdl/protocol"
)

// Server implements an embeddable aria2c-compatible JSON-RPC 2.0 server over HTTP and WebSocket.
type Server struct {
	mgr             *gdl.Manager
	secret          string
	user            string
	password        string
	allowOriginAll  bool
	maxReqSize      int64
	saveSessionPath string
	sessionID       string
	onShutdown      func()
	uiHandler       http.Handler
	version         string

	wsMu      sync.Mutex
	wsClients map[*wsClient]struct{}
	media *media.Service
	extract *extract.Service
	packagizer *packagizer.Service
	grabber    *linkgrabber.Service
	hoster     *hoster.Service
	scheduler  *scheduler.Service
	events     *events.Service
	proxies    *proxy.Pool

	taskMetaMu        sync.Mutex
	megaDecrypt       map[string]megaDecryptSpec
	taskProxy         map[string]string
	extractedArchives map[string]struct{}
}

type megaDecryptSpec struct {
	KeyHex   string
	NonceHex string
}

type wsClient struct {
	conn net.Conn
	w    *bufio.Writer
	mu   sync.Mutex
}

// Options configures the RPC Server.
type Options struct {
	Secret          string
	User            string
	Password        string
	AllowOriginAll  bool
	MaxRequestSize  int64
	SaveSessionPath string
	OnShutdown      func()
	UIHandler       http.Handler
	Version         string
}

// NewServer creates a new aria2c-compatible JSON-RPC 2.0 server backed by mgr.
func NewServer(mgr *gdl.Manager, opts Options) *Server {
	maxReq := opts.MaxRequestSize
	if maxReq <= 0 {
		maxReq = 2 << 20
	}
	ver := strings.TrimSpace(opts.Version)
	if ver == "" {
		ver = "dev"
	}
	s := &Server{
		mgr:             mgr,
		secret:          opts.Secret,
		user:            opts.User,
		password:        opts.Password,
		allowOriginAll:  opts.AllowOriginAll,
		maxReqSize:      maxReq,
		saveSessionPath: opts.SaveSessionPath,
		sessionID:       "gdl-session-1",
		onShutdown:      opts.OnShutdown,
		uiHandler:       opts.UIHandler,
		version:         ver,
		wsClients:       make(map[*wsClient]struct{}),
		media:           media.NewService(""),
		extract:         extract.NewService(),
		packagizer:      packagizer.NewService(),
		hoster:          hoster.NewService(),
		scheduler:       scheduler.NewService(),
		events:          events.NewService(),
		proxies:         proxy.NewPool(),
		megaDecrypt:       make(map[string]megaDecryptSpec),
		taskProxy:         make(map[string]string),
		extractedArchives: make(map[string]struct{}),
	}
	s.grabber = linkgrabber.NewService(s.packagizer)
	mgr.AddEventListener(s.BroadcastNotification)
	mgr.AddEventListener(s.onExtractTaskEvent)
	mgr.AddEventListener(s.onAutomationTaskEvent)
	if st := mgr.Store(); st != nil {
		if opts, err := st.GetOptions(); err == nil {
			s.media.LoadFromOptions(opts)
			s.extract.LoadFromOptions(opts)
			s.packagizer.LoadFromOptions(opts)
			s.hoster.Accounts.LoadFromOptions(opts)
			s.scheduler.LoadFromOptions(opts)
			s.events.LoadFromOptions(opts)
			s.proxies.LoadFromOptions(opts)
		}
	}
	return s
}

type rpcRequest struct {
	JSONRPC string            `json:"jsonrpc"`
	ID      any               `json:"id"`
	Method  string            `json:"method"`
	Params  []json.RawMessage `json:"params"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type rpcResponse struct {
	JSONRPC string    `json:"jsonrpc"`
	ID      any       `json:"id"`
	Result  any       `json:"result,omitempty"`
	Error   *rpcError `json:"error,omitempty"`
}

// ServeHTTP handles both HTTP POST /jsonrpc and WebSocket Upgrade /jsonrpc.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	origin := r.Header.Get("Origin")
	isExtOrigin := strings.HasPrefix(origin, "chrome-extension://") || strings.HasPrefix(origin, "moz-extension://")
	if s.allowOriginAll {
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Header().Set("Access-Control-Allow-Headers", "Content-Type, Authorization")
		w.Header().Set("Access-Control-Allow-Methods", "POST, GET, OPTIONS")
	} else if isExtOrigin {
		w.Header().Set("Access-Control-Allow-Origin", origin)
		w.Header().Add("Vary", "Origin")
		w.Header().Set("Access-Control-Allow-Headers", "Content-Type, Authorization")
		w.Header().Set("Access-Control-Allow-Methods", "POST, GET, OPTIONS")
	}
	if r.Method == http.MethodOptions {
		w.WriteHeader(http.StatusOK)
		return
	}

	if s.secret == "" && s.user != "" {
		u, p, ok := r.BasicAuth()
		if !ok || u != s.user || p != s.password {
			w.Header().Set("WWW-Authenticate", `Basic realm="gdl-rpc"`)
			http.Error(w, "Unauthorized", http.StatusUnauthorized)
			return
		}
	}

	if strings.EqualFold(r.Header.Get("Upgrade"), "websocket") {
		s.handleWebSocket(w, r)
		return
	}

	var body []byte
	var err error
	if r.Method == http.MethodGet {
		// aria2c supports GET /jsonrpc?method=...&params=<base64>&id=...
		q := r.URL.Query()
		method := q.Get("method")
		id := q.Get("id")
		var params []json.RawMessage
		if rawP := q.Get("params"); rawP != "" {
			if decoded, derr := base64.StdEncoding.DecodeString(rawP); derr == nil {
				_ = json.Unmarshal(decoded, &params)
			}
		}
		resp := s.dispatch(rpcRequest{JSONRPC: "2.0", ID: id, Method: method, Params: params})
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(resp)
		return
	}

	body, err = io.ReadAll(io.LimitReader(r.Body, s.maxReqSize))
	if err != nil {
		http.Error(w, "failed to read body", http.StatusBadRequest)
		return
	}
	respBytes := s.processPayload(body)
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(respBytes)
}

func (s *Server) processPayload(body []byte) []byte {
	trimmed := strings.TrimSpace(string(body))
	if strings.HasPrefix(trimmed, "[") {
		var batch []rpcRequest
		if err := json.Unmarshal(body, &batch); err != nil {
			b, _ := json.Marshal(rpcResponse{JSONRPC: "2.0", Error: &rpcError{Code: -32700, Message: "Parse error"}})
			return b
		}
		resps := make([]rpcResponse, len(batch))
		for i, req := range batch {
			resps[i] = s.dispatch(req)
		}
		b, _ := json.Marshal(resps)
		return b
	}

	var req rpcRequest
	if err := json.Unmarshal(body, &req); err != nil {
		b, _ := json.Marshal(rpcResponse{JSONRPC: "2.0", Error: &rpcError{Code: -32700, Message: "Parse error"}})
		return b
	}
	resp := s.dispatch(req)
	b, _ := json.Marshal(resp)
	return b
}

func (s *Server) dispatch(req rpcRequest) rpcResponse {
	params := req.Params
	if s.secret != "" && req.Method != "system.multicall" && req.Method != "system.listMethods" && req.Method != "system.listNotifications" {
		if len(params) == 0 {
			return rpcResponse{JSONRPC: "2.0", ID: req.ID, Error: &rpcError{Code: 1, Message: "Unauthorized"}}
		}
		var tok string
		if err := json.Unmarshal(params[0], &tok); err != nil || tok != "token:"+s.secret {
			return rpcResponse{JSONRPC: "2.0", ID: req.ID, Error: &rpcError{Code: 1, Message: "Unauthorized"}}
		}
		params = params[1:]
	}

	var result any
	var err error

	isGDL := strings.HasPrefix(req.Method, "gdl.")

	switch req.Method {
	case "gdl.addUri", "aria2.addUri":
		result, err = s.methodAddURI(params, isGDL)
	case "gdl.addTorrent", "aria2.addTorrent":
		result, err = s.methodAddTorrent(params, isGDL)
	case "gdl.remove", "gdl.forceRemove", "aria2.remove", "aria2.forceRemove":
		result, err = s.methodSingleGID(params, s.mgr.Remove)
	case "gdl.pause", "gdl.forcePause", "aria2.pause", "aria2.forcePause":
		result, err = s.methodSingleGID(params, s.mgr.Pause)
	case "gdl.unpause", "aria2.unpause":
		result, err = s.methodSingleGID(params, s.mgr.Unpause)
	case "gdl.tellStatus", "aria2.tellStatus":
		result, err = s.methodTellStatus(params)
	case "gdl.tellActive", "aria2.tellActive":
		result = s.formatTasks(s.mgr.ListByStatus(gdl.StatusActive))
	case "gdl.tellWaiting", "aria2.tellWaiting":
		result = s.formatTasks(sliceTasks(s.mgr.ListByStatus(gdl.StatusWaiting, gdl.StatusPaused), params))
	case "gdl.tellStopped", "aria2.tellStopped":
		result = s.formatTasks(sliceTasks(s.mgr.ListByStatus(gdl.StatusComplete, gdl.StatusError, gdl.StatusRemoved), params))
	case "gdl.getGlobalStat", "aria2.getGlobalStat":
		gs := s.mgr.GlobalStat()
		result = map[string]string{
			"downloadSpeed":   strconv.FormatInt(int64(gs.DownloadSpeed), 10),
			"uploadSpeed":     strconv.FormatInt(int64(gs.UploadSpeed), 10),
			"numActive":       strconv.Itoa(gs.NumActive),
			"numWaiting":      strconv.Itoa(gs.NumWaiting),
			"numStopped":      strconv.Itoa(gs.NumStopped),
			"numStoppedTotal": strconv.Itoa(gs.NumStopped),
		}
	case "gdl.changeGlobalOption", "aria2.changeGlobalOption":
		result, err = s.methodChangeGlobalOption(params, isGDL)
	case "gdl.purgeDownloadResult", "aria2.purgeDownloadResult":
		s.mgr.PurgeStopped()
		result = "OK"
	case "gdl.getVersion", "aria2.getVersion":
		result = map[string]any{
			"version":         s.version,
			"enabledFeatures": []string{"Async DNS", "BitTorrent", "GZip", "HTTPS", "Message Digest", "Metalink", "SFTP", "JSON-RPC"},
		}
	case "gdl.shutdown", "gdl.forceShutdown", "aria2.shutdown", "aria2.forceShutdown":
		result = "OK"
		if s.onShutdown != nil {
			go s.onShutdown()
		}
	case "gdl.addMetalink", "aria2.addMetalink":
		result, err = s.methodAddMetalink(params, isGDL)
	case "gdl.pauseAll", "gdl.forcePauseAll", "aria2.pauseAll", "aria2.forcePauseAll":
		s.mgr.PauseAll()
		result = "OK"
	case "gdl.unpauseAll", "aria2.unpauseAll":
		s.mgr.UnpauseAll()
		result = "OK"
	case "gdl.getUris", "aria2.getUris":
		result, err = s.methodGetUris(params)
	case "gdl.getFiles", "aria2.getFiles":
		result, err = s.methodGetFiles(params)
	case "gdl.getPeers", "aria2.getPeers":
		result, err = s.methodGetPeers(params)
	case "gdl.getOption", "aria2.getOption":
		result, err = s.methodGetOption(params, isGDL)
	case "gdl.changeOption", "aria2.changeOption":
		result, err = s.methodChangeOption(params, isGDL)
	case "gdl.getGlobalOption", "aria2.getGlobalOption":
		result = s.methodGetGlobalOption(isGDL)
	case "gdl.removeDownloadResult", "aria2.removeDownloadResult":
		result, err = s.methodRemoveDownloadResult(params)
	case "gdl.getSessionInfo", "aria2.getSessionInfo":
		result = map[string]string{"sessionId": s.sessionID}
	case "gdl.saveSession", "aria2.saveSession":
		if s.mgr.Store() == nil && s.saveSessionPath != "" {
			err = s.mgr.SaveSession(s.saveSessionPath)
		}
		result = "OK"
	case "system.listMethods":
		result = []string{
			// Primary gdl.* namespace (core + extended)
			"gdl.addUri", "gdl.addTorrent", "gdl.addMetalink",
			"gdl.remove", "gdl.forceRemove",
			"gdl.pause", "gdl.forcePause", "gdl.pauseAll", "gdl.forcePauseAll",
			"gdl.unpause", "gdl.unpauseAll",
			"gdl.tellStatus", "gdl.getUris", "gdl.getFiles", "gdl.getPeers",
			"gdl.tellActive", "gdl.tellWaiting", "gdl.tellStopped",
			"gdl.getOption", "gdl.changeOption",
			"gdl.getGlobalOption", "gdl.changeGlobalOption",
			"gdl.getGlobalStat",
			"gdl.purgeDownloadResult", "gdl.removeDownloadResult",
			"gdl.getVersion", "gdl.getSessionInfo", "gdl.saveSession",
			"gdl.shutdown", "gdl.forceShutdown",
			"gdl.getTelemetry", "gdl.tellTaskDetail", "gdl.exportConfig",
			"gdl.listCategories", "gdl.saveCategory", "gdl.deleteCategory", "gdl.editTask", "gdl.deleteTask", "gdl.pruneMissing", "gdl.selectFiles", "gdl.inspectTorrent", "gdl.retryTask",
			"gdl.getMediaStatus", "gdl.setMediaConfig", "gdl.installYtdlp", "gdl.installQuickJS", "gdl.listMediaExtractors", "gdl.inspectMedia", "gdl.inspectPlaylist", "gdl.addMedia", "gdl.addPlaylist",
			"gdl.getExtractConfig", "gdl.setExtractConfig", "gdl.extractTask",
			"gdl.grabLinks", "gdl.listGrabbed", "gdl.updateGrabbed", "gdl.removeGrabbed", "gdl.confirmGrabbed", "gdl.clearGrabbed", "gdl.importContainer",
			"gdl.listPackagizerRules", "gdl.savePackagizerRule", "gdl.deletePackagizerRule",
			"gdl.pausePackage", "gdl.resumePackage", "gdl.removePackage",
			"gdl.listHosters", "gdl.resolveHoster", "gdl.listAccounts", "gdl.saveAccount", "gdl.deleteAccount", "gdl.verifyAccount",
			"gdl.listScheduleRules", "gdl.saveScheduleRule", "gdl.deleteScheduleRule",
			"gdl.listEventHooks", "gdl.saveEventHook", "gdl.deleteEventHook", "gdl.testEventHook",
			"gdl.listProxies", "gdl.saveProxy", "gdl.deleteProxy",
			// System introspection
			"system.multicall", "system.listMethods", "system.listNotifications",
			// aria2c compatibility aliases (valid aria2c methods & options only)
			"aria2.addUri", "aria2.addTorrent", "aria2.addMetalink",
			"aria2.remove", "aria2.forceRemove",
			"aria2.pause", "aria2.forcePause", "aria2.pauseAll", "aria2.forcePauseAll",
			"aria2.unpause", "aria2.unpauseAll",
			"aria2.tellStatus", "aria2.getUris", "aria2.getFiles", "aria2.getPeers",
			"aria2.tellActive", "aria2.tellWaiting", "aria2.tellStopped",
			"aria2.getOption", "aria2.changeOption",
			"aria2.getGlobalOption", "aria2.changeGlobalOption",
			"aria2.getGlobalStat",
			"aria2.purgeDownloadResult", "aria2.removeDownloadResult",
			"aria2.getVersion", "aria2.getSessionInfo", "aria2.saveSession",
			"aria2.shutdown", "aria2.forceShutdown",
		}
	case "system.listNotifications":
		result = []string{
			"gdl.onDownloadStart", "gdl.onDownloadPause", "gdl.onDownloadStop",
			"gdl.onDownloadComplete", "gdl.onDownloadError",
			"gdl.onExtractStart", "gdl.onExtractComplete", "gdl.onExtractError",
			"gdl.onLinksGrabbed",
			"aria2.onDownloadStart", "aria2.onDownloadPause", "aria2.onDownloadStop",
			"aria2.onDownloadComplete", "aria2.onDownloadError",
		}
	case "system.multicall":
		result, err = s.methodMulticall(params)
	case "gdl.getTelemetry":
		result = s.methodGetTelemetry()
	case "gdl.tellTaskDetail":
		result, err = s.methodTellTaskDetail(params)
	case "gdl.exportConfig":
		result = s.methodExportConfig()
	case "gdl.listCategories":
		result = s.mgr.ListCategories()
	case "gdl.saveCategory":
		result, err = s.methodSaveCategory(params)
	case "gdl.deleteCategory":
		result, err = s.methodDeleteCategory(params)
	case "gdl.editTask":
		result, err = s.methodEditTask(params)
	case "gdl.deleteTask":
		result, err = s.methodDeleteTask(params)
	case "gdl.pruneMissing":
		result = map[string]any{"removed": s.mgr.PruneMissing()}
	case "gdl.selectFiles":
		result, err = s.methodSelectFiles(params)
	case "gdl.inspectTorrent":
		result, err = s.methodInspectTorrent(params)
	case "gdl.retryTask":
		result, err = s.methodRetryTask(params)
	case "gdl.getMediaStatus":
		result = s.methodGetMediaStatus()
	case "gdl.setMediaConfig":
		result, err = s.methodSetMediaConfig(params)
	case "gdl.installYtdlp":
		result, err = s.methodInstallYtdlp()
	case "gdl.installQuickJS":
		result, err = s.methodInstallQuickJS()
	case "gdl.listMediaExtractors":
		result, err = s.methodListMediaExtractors(params)
	case "gdl.inspectMedia":
		result, err = s.methodInspectMedia(params)
	case "gdl.inspectPlaylist":
		result, err = s.methodInspectPlaylist(params)
	case "gdl.addMedia":
		result, err = s.methodAddMedia(params)
	case "gdl.addPlaylist":
		result, err = s.methodAddPlaylist(params)
	case "gdl.getExtractConfig":
		result = s.methodGetExtractConfig()
	case "gdl.setExtractConfig":
		result, err = s.methodSetExtractConfig(params)
	case "gdl.extractTask":
		result, err = s.methodExtractTask(params)
	case "gdl.grabLinks":
		result, err = s.methodGrabLinks(params)
	case "gdl.listGrabbed":
		result = s.methodListGrabbed()
	case "gdl.updateGrabbed":
		result, err = s.methodUpdateGrabbed(params)
	case "gdl.removeGrabbed":
		result, err = s.methodRemoveGrabbed(params)
	case "gdl.confirmGrabbed":
		result, err = s.methodConfirmGrabbed(params)
	case "gdl.clearGrabbed":
		result = s.methodClearGrabbed()
	case "gdl.importContainer":
		result, err = s.methodImportContainer(params)
	case "gdl.listPackagizerRules":
		result = s.methodListPackagizerRules()
	case "gdl.savePackagizerRule":
		result, err = s.methodSavePackagizerRule(params)
	case "gdl.deletePackagizerRule":
		result, err = s.methodDeletePackagizerRule(params)
	case "gdl.pausePackage":
		result, err = s.methodPausePackage(params)
	case "gdl.resumePackage":
		result, err = s.methodResumePackage(params)
	case "gdl.removePackage":
		result, err = s.methodRemovePackage(params)
	case "gdl.listHosters":
		result = s.methodListHosters()
	case "gdl.resolveHoster":
		result, err = s.methodResolveHoster(params)
	case "gdl.listAccounts":
		result = s.methodListAccounts()
	case "gdl.saveAccount":
		result, err = s.methodSaveAccount(params)
	case "gdl.deleteAccount":
		result, err = s.methodDeleteAccount(params)
	case "gdl.verifyAccount":
		result, err = s.methodVerifyAccount(params)
	case "gdl.listScheduleRules":
		result = s.methodListScheduleRules()
	case "gdl.saveScheduleRule":
		result, err = s.methodSaveScheduleRule(params)
	case "gdl.deleteScheduleRule":
		result, err = s.methodDeleteScheduleRule(params)
	case "gdl.listEventHooks":
		result = s.methodListEventHooks()
	case "gdl.saveEventHook":
		result, err = s.methodSaveEventHook(params)
	case "gdl.deleteEventHook":
		result, err = s.methodDeleteEventHook(params)
	case "gdl.testEventHook":
		result, err = s.methodTestEventHook(params)
	case "gdl.listProxies":
		result = s.methodListProxies()
	case "gdl.saveProxy":
		result, err = s.methodSaveProxy(params)
	case "gdl.deleteProxy":
		result, err = s.methodDeleteProxy(params)
	default:
		return rpcResponse{JSONRPC: "2.0", ID: req.ID, Error: &rpcError{Code: -32601, Message: "Method not found: " + req.Method}}
	}

	if err != nil {
		return rpcResponse{JSONRPC: "2.0", ID: req.ID, Error: &rpcError{Code: 1, Message: err.Error()}}
	}
	return rpcResponse{JSONRPC: "2.0", ID: req.ID, Result: result}
}

func newPackageID() string {
	var b [6]byte
	_, _ = rand.Read(b[:])
	return "pkg-" + hex.EncodeToString(b[:])
}

func (s *Server) trackMegaDecrypt(gid, keyHex, nonceHex string) {
	if gid == "" || keyHex == "" || nonceHex == "" {
		return
	}
	s.taskMetaMu.Lock()
	s.megaDecrypt[gid] = megaDecryptSpec{KeyHex: keyHex, NonceHex: nonceHex}
	s.taskMetaMu.Unlock()
}

func (s *Server) takeMegaDecrypt(gid string) (megaDecryptSpec, bool) {
	s.taskMetaMu.Lock()
	defer s.taskMetaMu.Unlock()
	spec, ok := s.megaDecrypt[gid]
	if ok {
		delete(s.megaDecrypt, gid)
	}
	return spec, ok
}

func (s *Server) trackTaskProxy(gid, proxyID string) {
	if gid == "" || proxyID == "" {
		return
	}
	s.taskMetaMu.Lock()
	s.taskProxy[gid] = proxyID
	s.taskMetaMu.Unlock()
}

func (s *Server) takeTaskProxy(gid string) (string, bool) {
	s.taskMetaMu.Lock()
	defer s.taskMetaMu.Unlock()
	id, ok := s.taskProxy[gid]
	if ok {
		delete(s.taskProxy, gid)
	}
	return id, ok
}

func (s *Server) markArchiveExtracted(archivePath string) bool {
	s.taskMetaMu.Lock()
	defer s.taskMetaMu.Unlock()
	if _, exists := s.extractedArchives[archivePath]; exists {
		return false
	}
	s.extractedArchives[archivePath] = struct{}{}
	return true
}

func (s *Server) resolveHosterFiles(rawURL string) *hoster.ResolvedResult {
	if s.hoster == nil || !s.hoster.ShouldAutoResolve(rawURL) {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	res, err := s.hoster.Resolve(ctx, rawURL, false)
	if err != nil || res == nil || len(res.Files) == 0 {
		return nil
	}
	return res
}

func (s *Server) applyPackagizerToRequest(req *gdl.Request, sourceURL string) {
	if s.packagizer == nil || len(req.URIs) == 0 {
		return
	}
	out := s.packagizer.Apply(packagizer.Input{
		URL:         req.URIs[0],
		SourceURL:   sourceURL,
		Filename:    req.Out,
		Dir:         req.Dir,
		PackageName: req.PackageName,
		Category:    req.Category,
		Split:       req.Split,
	})
	if len(out.MatchedRules) > 0 {
		if out.Dir != "" {
			req.Dir = out.Dir
		}
		if out.PackageName != "" {
			req.PackageName = out.PackageName
		}
		if out.Category != "" {
			req.Category = out.Category
		}
		if out.Filename != "" {
			req.Out = out.Filename
		}
		if out.Split > 0 {
			req.Split = out.Split
		}
	}
	if req.PackageName != "" && req.PackageID == "" {
		req.PackageID = newPackageID()
	}
}

func (s *Server) selectProxyForRequest(req *gdl.Request) string {
	if req.AllProxy == "" && len(req.URIs) > 0 && s.proxies != nil {
		if px, ok := s.proxies.Select(req.URIs[0]); ok {
			req.AllProxy = proxy.EffectiveURL(*px)
			return px.ID
		}
	}
	return ""
}

func mergeResolvedFileIntoRequest(req *gdl.Request, f hoster.ResolvedFile) {
	req.URIs = []string{f.URL}
	if req.Out == "" && f.Filename != "" {
		req.Out = f.Filename
	}
	if req.Referer == "" && f.Referer != "" {
		req.Referer = f.Referer
	}
	if len(f.Headers) > 0 {
		if req.Headers == nil {
			req.Headers = make(http.Header)
		}
		for k, v := range f.Headers {
			if req.Headers.Get(k) == "" {
				req.Headers.Set(k, v)
			}
		}
	}
}

func (s *Server) methodAddURI(params []json.RawMessage, extended bool) (string, error) {
	if len(params) == 0 {
		return "", fmt.Errorf("missing uris parameter")
	}
	var uris []string
	if err := json.Unmarshal(params[0], &uris); err != nil {
		return "", fmt.Errorf("invalid uris parameter: %w", err)
	}
	req := gdl.Request{URIs: uris}
	if len(params) >= 2 {
		applyRPCOptions(&req, params[1], extended)
	}

	var megaSpec megaDecryptSpec
	if extended && len(req.URIs) == 1 {
		if resolved := s.resolveHosterFiles(req.URIs[0]); resolved != nil {
			if len(resolved.Files) > 1 {
				pkgName := req.PackageName
				if pkgName == "" {
					pkgName = resolved.PackageName
				}
				pkgID := req.PackageID
				if pkgID == "" && pkgName != "" {
					pkgID = newPackageID()
				}
				var firstGID string
				for _, rf := range resolved.Files {
					sub := req
					sub.Headers = req.Headers.Clone()
					sub.Out = ""
					sub.PackageID = pkgID
					sub.PackageName = pkgName
					mergeResolvedFileIntoRequest(&sub, rf)
					s.applyPackagizerToRequest(&sub, req.Referer)
					proxyID := s.selectProxyForRequest(&sub)
					task, err := s.mgr.Add(sub)
					if err != nil {
						continue
					}
					s.trackTaskProxy(task.GID, proxyID)
					s.trackMegaDecrypt(task.GID, rf.MegaKeyHex, rf.MegaNonceHex)
					if firstGID == "" {
						firstGID = task.GID
					}
				}
				if firstGID != "" {
					return firstGID, nil
				}
			} else if len(resolved.Files) == 1 {
				rf := resolved.Files[0]
				mergeResolvedFileIntoRequest(&req, rf)
				if req.PackageName == "" && resolved.PackageName != "" && rf.Filename != resolved.PackageName {
					req.PackageName = resolved.PackageName
				}
				megaSpec = megaDecryptSpec{KeyHex: rf.MegaKeyHex, NonceHex: rf.MegaNonceHex}
			}
		}
	}

	if extended {
		s.applyPackagizerToRequest(&req, req.Referer)
	}

	proxyID := s.selectProxyForRequest(&req)
	task, err := s.mgr.Add(req)
	if err != nil {
		return "", err
	}
	s.trackTaskProxy(task.GID, proxyID)
	s.trackMegaDecrypt(task.GID, megaSpec.KeyHex, megaSpec.NonceHex)
	return task.GID, nil
}

func (s *Server) methodAddTorrent(params []json.RawMessage, extended bool) (string, error) {
	if len(params) == 0 {
		return "", fmt.Errorf("missing torrent parameter")
	}
	var b64 string
	if err := json.Unmarshal(params[0], &b64); err != nil {
		return "", fmt.Errorf("invalid torrent parameter: %w", err)
	}
	torrentBytes, err := base64.StdEncoding.DecodeString(b64)
	if err != nil {
		return "", fmt.Errorf("decode torrent base64: %w", err)
	}
	req := gdl.Request{TorrentData: torrentBytes}
	if len(params) >= 2 {
		var uris []string
		if err := json.Unmarshal(params[1], &uris); err == nil && len(uris) > 0 {
			req.URIs = uris
		}
	}
	if len(params) >= 3 {
		applyRPCOptions(&req, params[2], extended)
	}
	cfg := s.mgr.Client().ConfigSnapshot()
	if cfg.RPCSaveUploadMetadata {
		dir := req.Dir
		if dir == "" {
			dir = cfg.Dir
		}
		if dir == "" {
			dir = "."
		}
		name := ""
		if meta, perr := bt.ParseMetainfo(torrentBytes); perr == nil && meta.InfoHash.Hex() != "" {
			name = meta.InfoHash.Hex() + ".torrent"
		} else {
			sum := sha1.Sum(torrentBytes)
			name = hex.EncodeToString(sum[:]) + ".torrent"
		}
		_ = os.MkdirAll(dir, 0o755)
		_ = os.WriteFile(filepath.Join(dir, name), torrentBytes, 0o644)
	}
	task, err := s.mgr.Add(req)
	if err != nil {
		return "", err
	}
	return task.GID, nil
}

// isGDLOnlyOption reports whether key is an extended gdl option that is not part
// of the standard aria2c RPC option set.
func isGDLOnlyOption(key string) bool {
	switch key {
	case "category", "package-id", "package-name", "bt-sequential":
		return true
	default:
		return false
	}
}

func applyRPCOptions(req *gdl.Request, raw json.RawMessage, extended bool) {
	var opts map[string]any
	if err := json.Unmarshal(raw, &opts); err != nil {
		return
	}
	for k, rawVal := range opts {
		if !extended && isGDLOnlyOption(k) {
			continue
		}
		v := fmt.Sprint(rawVal)
		switch k {
		case "dir":
			req.Dir = engine.ExpandPath(v)
		case "out":
			req.Out = engine.ExpandPath(v)
		case "split":
			req.Split, _ = strconv.Atoi(v)
		case "max-connection-per-server":
			req.MaxConnPerServer, _ = strconv.Atoi(v)
		case "min-split-size":
			req.MinSplitSize, _ = compat.ParseSize(v)
		case "checksum":
			if cs, err := checksum.Parse(v); err == nil {
				req.Checksum = cs
			}
		case "max-download-limit":
			req.RateLimit, _ = compat.ParseSize(v)
		case "max-upload-limit":
			req.UploadLimit, _ = compat.ParseSize(v)
		case "user-agent":
			req.UserAgent = v
		case "referer":
			req.Referer = v
		case "category":
			req.Category = strings.TrimSpace(v)
		case "package-id":
			req.PackageID = strings.TrimSpace(v)
		case "package-name":
			req.PackageName = strings.TrimSpace(v)
		case "lowest-speed-limit":
			req.LowestSpeedLimit, _ = compat.ParseSize(v)
		case "pause":
			if b, err := strconv.ParseBool(v); err == nil {
				req.Paused = b
			}
		case "continue":
			if b, err := strconv.ParseBool(v); err == nil {
				req.Continue = &b
			}
		case "allow-overwrite":
			if b, err := strconv.ParseBool(v); err == nil {
				req.AllowOverwrite = &b
			}
		case "auto-file-renaming":
			if b, err := strconv.ParseBool(v); err == nil {
				req.AutoFileRename = &b
			}
		case "file-allocation":
			if v != "" {
				req.FileAllocation = v
			}
		case "header":
			addRPCHeaders(req, rawVal)
		case "all-proxy":
			req.AllProxy = strings.TrimSpace(v)
		case "select-file":
			req.SelectFile = strings.TrimSpace(v)
		case "seed-ratio":
			if f, err := strconv.ParseFloat(v, 64); err == nil && f >= 0 {
				req.SeedRatio = &f
			}
		case "seed-time":
			if f, err := strconv.ParseFloat(v, 64); err == nil && f >= 0 {
				d := time.Duration(f * float64(time.Minute))
				req.SeedTime = &d
			}
		case "bt-max-peers":
			req.BTMaxPeers, _ = strconv.Atoi(v)
		case "listen-port":
			req.ListenPort = strings.TrimSpace(v)
		case "enable-dht":
			if b, err := strconv.ParseBool(v); err == nil {
				req.EnableDHT = &b
			}
		case "enable-peer-exchange":
			if b, err := strconv.ParseBool(v); err == nil {
				req.EnablePEX = &b
			}
		case "bt-enable-lpd":
			if b, err := strconv.ParseBool(v); err == nil {
				req.EnableLPD = &b
			}
		case "bt-sequential":
			if b, err := strconv.ParseBool(v); err == nil {
				req.BTSequential = &b
			}
		case "bt-tracker":
			for _, u := range strings.Split(v, ",") {
				if u = strings.TrimSpace(u); u != "" {
					req.BTTracker = append(req.BTTracker, u)
				}
			}
		case "bt-exclude-tracker":
			for _, u := range strings.Split(v, ",") {
				if u = strings.TrimSpace(u); u != "" {
					req.BTExcludeTracker = append(req.BTExcludeTracker, u)
				}
			}
		case "bt-prioritize-piece":
			req.BTPrioritizePiece = strings.TrimSpace(v)
		case "bt-metadata-only":
			if b, err := strconv.ParseBool(v); err == nil {
				req.BTMetadataOnly = &b
			}
		case "bt-save-metadata":
			if b, err := strconv.ParseBool(v); err == nil {
				req.BTSaveMetadata = &b
			}
		case "bt-load-saved-metadata":
			if b, err := strconv.ParseBool(v); err == nil {
				req.BTLoadSavedMetadata = &b
			}
		case "bt-remove-unselected-file":
			if b, err := strconv.ParseBool(v); err == nil {
				req.BTRemoveUnselectedFile = &b
			}
		case "bt-stop-timeout":
			if n, err := strconv.Atoi(v); err == nil && n >= 0 {
				req.BTStopTimeout = time.Duration(n) * time.Second
			}
		case "hash-check-only":
			if b, err := strconv.ParseBool(v); err == nil {
				req.HashCheckOnly = &b
			}
		case "pause-metadata":
			if b, err := strconv.ParseBool(v); err == nil {
				req.PauseMetadata = &b
			}
		case "check-integrity":
			if b, err := strconv.ParseBool(v); err == nil {
				req.CheckIntegrity = &b
			}
		}
	}
}

func addRPCHeaders(req *gdl.Request, raw any) {
	var lines []string
	switch h := raw.(type) {
	case string:
		lines = strings.Split(h, "\n")
	case []any:
		for _, item := range h {
			if s, ok := item.(string); ok {
				lines = append(lines, s)
			}
		}
	}
	for _, line := range lines {
		line = strings.TrimSpace(line)
		k, val, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		k = strings.TrimSpace(k)
		val = strings.TrimSpace(val)
		if k == "" {
			continue
		}
		if req.Headers == nil {
			req.Headers = make(http.Header)
		}
		req.Headers.Add(k, val)
	}
}

func (s *Server) methodSingleGID(params []json.RawMessage, fn func(string) error) (string, error) {
	if len(params) == 0 {
		return "", fmt.Errorf("missing GID")
	}
	var gid string
	if err := json.Unmarshal(params[0], &gid); err != nil {
		return "", err
	}
	if err := fn(gid); err != nil {
		return "", err
	}
	return gid, nil
}

func (s *Server) methodTellStatus(params []json.RawMessage) (map[string]any, error) {
	if len(params) == 0 {
		return nil, fmt.Errorf("missing GID")
	}
	var gid string
	if err := json.Unmarshal(params[0], &gid); err != nil {
		return nil, err
	}
	snap, ok := s.mgr.Get(gid)
	if !ok {
		return nil, fmt.Errorf("GID %s is not found", gid)
	}
	return s.formatTask(snap), nil
}

// ApplyGlobalOptions applies aria2-style global option key/value pairs onto a gdl.Config.
func ApplyGlobalOptions(cfg *gdl.Config, opts map[string]string) {
	for k, v := range opts {
		switch k {
		case "dir":
			if v != "" {
				cfg.Dir = engine.ExpandPath(v)
			}
		case "max-concurrent-downloads":
			if n, err := strconv.Atoi(v); err == nil && n > 0 {
				cfg.MaxConcurrent = n
			}
		case "max-connection-per-server":
			if n, err := strconv.Atoi(v); err == nil && n > 0 {
				cfg.MaxConnPerServer = n
			}
		case "split":
			if n, err := strconv.Atoi(v); err == nil && n > 0 {
				cfg.Split = n
			}
		case "min-split-size":
			if n, err := compat.ParseSize(v); err == nil && n > 0 {
				cfg.MinSplitSize = n
			}
		case "max-overall-download-limit":
			if n, err := compat.ParseSize(v); err == nil && n >= 0 {
				cfg.GlobalRateLimit = n
			}
		case "file-allocation":
			if v != "" {
				cfg.FileAllocation = v
			}
		case "continue":
			if b, err := strconv.ParseBool(v); err == nil {
				cfg.Continue = b
			}
		case "allow-overwrite":
			if b, err := strconv.ParseBool(v); err == nil {
				cfg.AllowOverwrite = b
			}
		case "auto-file-renaming":
			if b, err := strconv.ParseBool(v); err == nil {
				cfg.AutoFileRename = b
			}
		case "user-agent":
			cfg.UserAgent = v
		case "max-overall-upload-limit":
			if n, err := compat.ParseSize(v); err == nil && n >= 0 {
				cfg.GlobalUploadLimit = n
			}
		case "listen-port":
			if strings.TrimSpace(v) != "" {
				cfg.ListenPort = strings.TrimSpace(v)
			}
		case "bt-max-peers":
			if n, err := strconv.Atoi(v); err == nil && n >= 0 {
				cfg.BTMaxPeers = n
			}
		case "seed-ratio":
			if f, err := strconv.ParseFloat(v, 64); err == nil && f >= 0 {
				cfg.SeedRatio = f
			}
		case "seed-time":
			if f, err := strconv.ParseFloat(v, 64); err == nil && f >= 0 {
				cfg.SeedTime = time.Duration(f * float64(time.Minute))
			}
		case "enable-dht":
			if b, err := strconv.ParseBool(v); err == nil {
				cfg.EnableDHT = b
			}
		case "enable-peer-exchange":
			if b, err := strconv.ParseBool(v); err == nil {
				cfg.EnablePEX = b
			}
		case "bt-enable-lpd":
			if b, err := strconv.ParseBool(v); err == nil {
				cfg.EnableLPD = b
			}
		case "bt-sequential":
			if b, err := strconv.ParseBool(v); err == nil {
				cfg.BTSequential = b
			}
		case "bt-tracker":
			cfg.BTTracker = nil
			for _, u := range strings.Split(v, ",") {
				if u = strings.TrimSpace(u); u != "" {
					cfg.BTTracker = append(cfg.BTTracker, u)
				}
			}
		case "bt-exclude-tracker":
			cfg.BTExcludeTracker = nil
			for _, u := range strings.Split(v, ",") {
				if u = strings.TrimSpace(u); u != "" {
					cfg.BTExcludeTracker = append(cfg.BTExcludeTracker, u)
				}
			}
		case "bt-prioritize-piece":
			cfg.BTPrioritizePiece = strings.TrimSpace(v)
		case "bt-metadata-only":
			if b, err := strconv.ParseBool(v); err == nil {
				cfg.BTMetadataOnly = b
			}
		case "bt-save-metadata":
			if b, err := strconv.ParseBool(v); err == nil {
				cfg.BTSaveMetadata = b
			}
		case "bt-load-saved-metadata":
			if b, err := strconv.ParseBool(v); err == nil {
				cfg.BTLoadSavedMetadata = b
			}
		case "bt-remove-unselected-file":
			if b, err := strconv.ParseBool(v); err == nil {
				cfg.BTRemoveUnselectedFile = b
			}
		case "bt-stop-timeout":
			if n, err := strconv.Atoi(v); err == nil && n >= 0 {
				cfg.BTStopTimeout = time.Duration(n) * time.Second
			}
		case "bt-detach-seed-only":
			if b, err := strconv.ParseBool(v); err == nil {
				cfg.BTDetachSeedOnly = b
			}
		case "bt-hash-check-seed":
			if b, err := strconv.ParseBool(v); err == nil {
				cfg.BTHashCheckSeed = b
			}
		case "bt-seed-unverified":
			if b, err := strconv.ParseBool(v); err == nil {
				cfg.BTSeedUnverified = b
			}
		case "follow-torrent":
			cfg.FollowTorrent = strings.ToLower(strings.TrimSpace(v)) != "false"
		case "follow-metalink":
			cfg.FollowMetalink = strings.ToLower(strings.TrimSpace(v))
		case "hash-check-only":
			if b, err := strconv.ParseBool(v); err == nil {
				cfg.HashCheckOnly = b
			}
		case "pause-metadata":
			if b, err := strconv.ParseBool(v); err == nil {
				cfg.PauseMetadata = b
			}
		case "max-download-result":
			if n, err := strconv.Atoi(v); err == nil && n >= 0 {
				cfg.MaxDownloadResult = n
			}
		case "keep-unfinished-download-result":
			if b, err := strconv.ParseBool(v); err == nil {
				cfg.KeepUnfinishedDownloadResult = b
			}
		case "force-save":
			if b, err := strconv.ParseBool(v); err == nil {
				cfg.ForceSave = b
			}
		case "save-not-found":
			if b, err := strconv.ParseBool(v); err == nil {
				cfg.SaveNotFound = b
			}
		case "rpc-save-upload-metadata":
			if b, err := strconv.ParseBool(v); err == nil {
				cfg.RPCSaveUploadMetadata = b
			}
		case "stream-piece-selector":
			cfg.StreamPieceSelector = strings.TrimSpace(v)
		case "always-resume":
			if b, err := strconv.ParseBool(v); err == nil {
				cfg.AlwaysResume = b
			}
		case "use-head":
			if b, err := strconv.ParseBool(v); err == nil {
				cfg.UseHead = b
			}
		case "http-auth-challenge":
			if b, err := strconv.ParseBool(v); err == nil {
				cfg.HTTPAuthChallenge = b
			}
		case "dscp":
			if n, err := strconv.Atoi(v); err == nil && n >= 0 && n <= 63 {
				cfg.DSCP = n
			}
		case "enable-mmap":
			if b, err := strconv.ParseBool(v); err == nil {
				cfg.EnableMmap = b
			}
		case "uri-selector":
			if strings.TrimSpace(v) != "" {
				cfg.URISelector = strings.ToLower(strings.TrimSpace(v))
			}
		case "max-download-limit":
			if n, err := compat.ParseSize(v); err == nil && n >= 0 {
				cfg.DefaultRateLimit = n
			}
		case "lowest-speed-limit":
			if n, err := compat.ParseSize(v); err == nil && n >= 0 {
				cfg.LowestSpeedLimit = n
			}
		case "all-proxy":
			cfg.AllProxy = strings.TrimSpace(v)
		case "connect-timeout":
			if n, err := strconv.Atoi(v); err == nil && n >= 0 {
				cfg.ConnectTimeout = time.Duration(n) * time.Second
			}
		case "max-tries":
			if n, err := strconv.Atoi(v); err == nil && n >= 0 {
				cfg.MaxTries = n
			}
		case "on-download-start":
			cfg.HookOnStart = v
		case "on-download-complete":
			cfg.HookOnComplete = v
		case "on-download-error":
			cfg.HookOnError = v
		case "on-download-pause":
			cfg.HookOnPause = v
		case "on-download-stop":
			cfg.HookOnStop = v
		case "on-bt-download-complete":
			cfg.HookOnBTComplete = v
		}
	}
}

func (s *Server) methodChangeGlobalOption(params []json.RawMessage, extended bool) (string, error) {
	if len(params) == 0 {
		return "", fmt.Errorf("missing options")
	}
	var opts map[string]string
	if err := json.Unmarshal(params[0], &opts); err != nil {
		return "", err
	}
	effective := opts
	if !extended {
		effective = make(map[string]string, len(opts))
		for k, v := range opts {
			if isGDLOnlyOption(k) {
				continue
			}
			effective[k] = v
		}
	}
	s.mgr.Client().UpdateConfig(func(cfg *gdl.Config) {
		ApplyGlobalOptions(cfg, effective)
	})
	s.mgr.SetMaxConcurrent(s.mgr.Client().ConfigSnapshot().MaxConcurrent)
	s.mgr.SyncGlobalRateLimits()
	if st := s.mgr.Store(); st != nil {
		if err := st.SetOptions(effective); err != nil {
			return "", err
		}
	}
	return "OK", nil
}

func (s *Server) methodAddMetalink(params []json.RawMessage, extended bool) ([]string, error) {
	if len(params) == 0 {
		return nil, fmt.Errorf("missing metalink parameter")
	}
	var b64 string
	if err := json.Unmarshal(params[0], &b64); err != nil {
		return nil, fmt.Errorf("invalid metalink parameter: %w", err)
	}
	xmlBytes, err := base64.StdEncoding.DecodeString(b64)
	if err != nil {
		return nil, fmt.Errorf("decode metalink base64: %w", err)
	}
	cfg := s.mgr.Client().ConfigSnapshot()
	if cfg.RPCSaveUploadMetadata {
		dir := cfg.Dir
		if dir == "" {
			dir = "."
		}
		sum := sha1.Sum(xmlBytes)
		_ = os.MkdirAll(dir, 0o755)
		_ = os.WriteFile(filepath.Join(dir, hex.EncodeToString(sum[:])+".metalink"), xmlBytes, 0o644)
	}
	entries, err := protocol.ParseMetalinkWithOptions(xmlBytes, protocol.MetalinkFilter{
		PreferredProtocol:    cfg.MetalinkPreferredProtocol,
		Location:             cfg.MetalinkLocation,
		Language:             cfg.MetalinkLanguage,
		OS:                   cfg.MetalinkOS,
		Version:              cfg.MetalinkVersion,
		UniqueProtocol:       cfg.MetalinkEnableUniqueProtocol,
		BaseURI:              cfg.MetalinkBaseURI,
	})
	if err != nil {
		return nil, err
	}
	var gids []string
	for _, e := range entries {
		req := gdl.Request{
			URIs:     e.URIs,
			Out:      e.Filename,
			Checksum: e.Checksum,
		}
		if len(params) >= 2 {
			applyRPCOptions(&req, params[1], extended)
		}
		t, err := s.mgr.Add(req)
		if err != nil {
			return nil, err
		}
		gids = append(gids, t.GID)
	}
	return gids, nil
}

func (s *Server) methodGetUris(params []json.RawMessage) ([]map[string]string, error) {
	if len(params) == 0 {
		return nil, fmt.Errorf("missing GID")
	}
	var gid string
	if err := json.Unmarshal(params[0], &gid); err != nil {
		return nil, err
	}
	snap, ok := s.mgr.Get(gid)
	if !ok {
		return nil, fmt.Errorf("GID %s is not found", gid)
	}
	out := make([]map[string]string, len(snap.URIs))
	for i, u := range snap.URIs {
		st := "waiting"
		if i == 0 && (snap.Status == gdl.StatusActive || snap.Status == gdl.StatusComplete) {
			st = "used"
		}
		out[i] = map[string]string{"uri": u, "status": st}
	}
	return out, nil
}

func (s *Server) methodGetFiles(params []json.RawMessage) ([]map[string]any, error) {
	if len(params) == 0 {
		return nil, fmt.Errorf("missing GID")
	}
	var gid string
	if err := json.Unmarshal(params[0], &gid); err != nil {
		return nil, err
	}
	snap, ok := s.mgr.Get(gid)
	if !ok {
		return nil, fmt.Errorf("GID %s is not found", gid)
	}
	return s.formatTaskFiles(snap), nil
}

func (s *Server) methodGetPeers(params []json.RawMessage) ([]map[string]string, error) {
	if len(params) == 0 {
		return nil, fmt.Errorf("missing GID")
	}
	var gid string
	if err := json.Unmarshal(params[0], &gid); err != nil {
		return nil, err
	}
	peers, err := s.mgr.GetPeers(gid)
	if err != nil {
		return nil, err
	}
	out := make([]map[string]string, len(peers))
	for i, p := range peers {
		out[i] = map[string]string{
			"peerId":        p.PeerID,
			"ip":            p.IP,
			"port":          p.Port,
			"bitfield":      p.Bitfield,
			"amChoking":     strconv.FormatBool(p.AmChoking),
			"peerChoking":   strconv.FormatBool(p.PeerChoking),
			"downloadSpeed": strconv.FormatInt(p.DownloadSpeed, 10),
			"uploadSpeed":   strconv.FormatInt(p.UploadSpeed, 10),
			"seeder":        strconv.FormatBool(p.Seeder),
		}
	}
	return out, nil
}

func (s *Server) methodSelectFiles(params []json.RawMessage) (string, error) {
	if len(params) < 2 {
		return "", fmt.Errorf("missing GID or select-file spec")
	}
	var gid, spec string
	if err := json.Unmarshal(params[0], &gid); err != nil {
		return "", err
	}
	if err := json.Unmarshal(params[1], &spec); err != nil {
		return "", err
	}
	if err := s.mgr.SelectFiles(gid, spec); err != nil {
		return "", err
	}
	return "OK", nil
}

type torrentInspectFile struct {
	Index  int    `json:"index"`
	Path   string `json:"path"`
	Length int64  `json:"length"`
}

type torrentInspectResult struct {
	Name         string               `json:"name"`
	InfoHash     string               `json:"infoHash"`
	TotalLength  int64                `json:"totalLength"`
	PieceLength  int64                `json:"pieceLength"`
	NumPieces    int                  `json:"numPieces"`
	IsMultiFile  bool                 `json:"isMultiFile"`
	Private      bool                 `json:"private"`
	Comment      string               `json:"comment,omitempty"`
	CreatedBy    string               `json:"createdBy,omitempty"`
	CreationDate int64                `json:"creationDate,omitempty"`
	Trackers     []string             `json:"trackers,omitempty"`
	Files        []torrentInspectFile `json:"files"`
}

func (s *Server) methodInspectTorrent(params []json.RawMessage) (*torrentInspectResult, error) {
	if len(params) == 0 {
		return nil, fmt.Errorf("missing torrent parameter")
	}
	var src string
	if err := json.Unmarshal(params[0], &src); err != nil {
		return nil, fmt.Errorf("invalid torrent parameter: %w", err)
	}
	src = strings.TrimSpace(src)
	if src == "" {
		return nil, fmt.Errorf("empty torrent parameter")
	}

	var torrentBytes []byte
	var err error
	if strings.HasPrefix(src, "http://") || strings.HasPrefix(src, "https://") {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		req, rerr := http.NewRequestWithContext(ctx, http.MethodGet, src, nil)
		if rerr != nil {
			return nil, fmt.Errorf("invalid torrent URL: %w", rerr)
		}
		resp, herr := http.DefaultClient.Do(req)
		if herr != nil {
			return nil, fmt.Errorf("fetch torrent URL: %w", herr)
		}
		defer resp.Body.Close()
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			return nil, fmt.Errorf("fetch torrent URL: HTTP %d", resp.StatusCode)
		}
		const maxTorrentSize = 32 << 20
		torrentBytes, err = io.ReadAll(io.LimitReader(resp.Body, maxTorrentSize+1))
		if err != nil {
			return nil, fmt.Errorf("read torrent response: %w", err)
		}
		if int64(len(torrentBytes)) > maxTorrentSize {
			return nil, fmt.Errorf("torrent file exceeds %d bytes limit", maxTorrentSize)
		}
	} else {
		torrentBytes, err = base64.StdEncoding.DecodeString(src)
		if err != nil {
			return nil, fmt.Errorf("decode torrent base64: %w", err)
		}
	}

	meta, err := bt.ParseMetainfo(torrentBytes)
	if err != nil {
		return nil, err
	}

	files := make([]torrentInspectFile, 0, len(meta.Files))
	for _, f := range meta.Files {
		p := strings.Join(f.Path, "/")
		if p == "" {
			p = meta.Name
		}
		files = append(files, torrentInspectFile{
			Index:  f.Index,
			Path:   p,
			Length: f.Length,
		})
	}

	return &torrentInspectResult{
		Name:         meta.Name,
		InfoHash:     meta.InfoHash.Hex(),
		TotalLength:  meta.TotalLength,
		PieceLength:  meta.PieceLength,
		NumPieces:    meta.NumPieces(),
		IsMultiFile:  meta.IsMultiFile,
		Private:      meta.Private,
		Comment:      meta.Comment,
		CreatedBy:    meta.CreatedBy,
		CreationDate: meta.CreationDate,
		Trackers:     meta.Trackers(),
		Files:        files,
	}, nil
}

func (s *Server) methodGetOption(params []json.RawMessage, extended bool) (map[string]string, error) {
	if len(params) == 0 {
		return nil, fmt.Errorf("missing GID")
	}
	var gid string
	if err := json.Unmarshal(params[0], &gid); err != nil {
		return nil, err
	}
	snap, ok := s.mgr.Get(gid)
	if !ok {
		return nil, fmt.Errorf("GID %s is not found", gid)
	}
	opts := map[string]string{
		"dir":                       snap.Dir,
		"out":                       snap.Out,
		"split":                     strconv.Itoa(snap.Split),
		"max-connection-per-server": strconv.Itoa(snap.MaxConnPerServer),
		"min-split-size":            strconv.FormatInt(snap.MinSplitSize, 10),
		"max-download-limit":        strconv.FormatInt(snap.RateLimit, 10),
		"max-upload-limit":          strconv.FormatInt(snap.UploadLimit, 10),
		"lowest-speed-limit":        strconv.FormatInt(snap.LowestSpeedLimit, 10),
		"user-agent":                snap.UserAgent,
		"referer":                   snap.Referer,
		"select-file":               snap.SelectFile,
	}
	if snap.AllProxy != "" {
		opts["all-proxy"] = snap.AllProxy
	}
	if snap.SeedRatio != nil {
		opts["seed-ratio"] = strconv.FormatFloat(*snap.SeedRatio, 'f', -1, 64)
	}
	if snap.SeedTime != nil {
		opts["seed-time"] = strconv.FormatFloat(snap.SeedTime.Minutes(), 'f', -1, 64)
	}
	if extended {
		opts["category"] = snap.Category
		if snap.PackageID != "" {
			opts["package-id"] = snap.PackageID
		}
		if snap.PackageName != "" {
			opts["package-name"] = snap.PackageName
		}
		if snap.BTSequential != nil {
			opts["bt-sequential"] = strconv.FormatBool(*snap.BTSequential)
		}
	}
	return opts, nil
}

func (s *Server) methodChangeOption(params []json.RawMessage, extended bool) (string, error) {
	if len(params) < 2 {
		return "", fmt.Errorf("missing GID or options")
	}
	var gid string
	if err := json.Unmarshal(params[0], &gid); err != nil {
		return "", err
	}
	var opts map[string]string
	if err := json.Unmarshal(params[1], &opts); err != nil {
		return "", err
	}
	err := s.mgr.UpdateTaskOption(gid, func(req *gdl.Request) {
		if v, ok := opts["dir"]; ok {
			req.Dir = engine.ExpandPath(v)
		}
		if v, ok := opts["out"]; ok {
			req.Out = engine.ExpandPath(v)
		}
		if v, ok := opts["max-download-limit"]; ok {
			req.RateLimit, _ = compat.ParseSize(v)
		}
		if v, ok := opts["lowest-speed-limit"]; ok {
			req.LowestSpeedLimit, _ = compat.ParseSize(v)
		}
		if extended {
			if v, ok := opts["category"]; ok {
				req.Category = strings.TrimSpace(v)
			}
			if v, ok := opts["package-id"]; ok {
				req.PackageID = strings.TrimSpace(v)
			}
			if v, ok := opts["package-name"]; ok {
				req.PackageName = strings.TrimSpace(v)
			}
		}
		if v, ok := opts["split"]; ok {
			req.Split, _ = strconv.Atoi(v)
		}
		if v, ok := opts["max-connection-per-server"]; ok {
			req.MaxConnPerServer, _ = strconv.Atoi(v)
		}
		if v, ok := opts["min-split-size"]; ok {
			req.MinSplitSize, _ = compat.ParseSize(v)
		}
		if v, ok := opts["user-agent"]; ok {
			req.UserAgent = v
		}
		if v, ok := opts["referer"]; ok {
			req.Referer = v
		}
		if v, ok := opts["continue"]; ok {
			if b, err := strconv.ParseBool(v); err == nil {
				req.Continue = &b
			}
		}
		if v, ok := opts["allow-overwrite"]; ok {
			if b, err := strconv.ParseBool(v); err == nil {
				req.AllowOverwrite = &b
			}
		}
		if v, ok := opts["auto-file-renaming"]; ok {
			if b, err := strconv.ParseBool(v); err == nil {
				req.AutoFileRename = &b
			}
		}
		if v, ok := opts["file-allocation"]; ok && v != "" {
			req.FileAllocation = v
		}
		if v, ok := opts["all-proxy"]; ok {
			req.AllProxy = strings.TrimSpace(v)
		}
		if v, ok := opts["select-file"]; ok {
			req.SelectFile = strings.TrimSpace(v)
		}
		if v, ok := opts["max-upload-limit"]; ok {
			req.UploadLimit, _ = compat.ParseSize(v)
		}
		if v, ok := opts["seed-ratio"]; ok {
			if f, err := strconv.ParseFloat(v, 64); err == nil && f >= 0 {
				req.SeedRatio = &f
			}
		}
		if v, ok := opts["seed-time"]; ok {
			if f, err := strconv.ParseFloat(v, 64); err == nil && f >= 0 {
				d := time.Duration(f * float64(time.Minute))
				req.SeedTime = &d
			}
		}
		if v, ok := opts["bt-max-peers"]; ok {
			req.BTMaxPeers, _ = strconv.Atoi(v)
		}
		if extended {
			if v, ok := opts["bt-sequential"]; ok {
				if b, err := strconv.ParseBool(v); err == nil {
					req.BTSequential = &b
				}
			}
		}
		if v, ok := opts["bt-prioritize-piece"]; ok {
			req.BTPrioritizePiece = strings.TrimSpace(v)
		}
		if v, ok := opts["bt-remove-unselected-file"]; ok {
			if b, err := strconv.ParseBool(v); err == nil {
				req.BTRemoveUnselectedFile = &b
			}
		}
		if v, ok := opts["hash-check-only"]; ok {
			if b, err := strconv.ParseBool(v); err == nil {
				req.HashCheckOnly = &b
			}
		}
	})
	if err != nil {
		return "", err
	}
	if v, ok := opts["select-file"]; ok {
		_ = s.mgr.SelectFiles(gid, strings.TrimSpace(v))
	}
	return "OK", nil
}

func (s *Server) methodSaveCategory(params []json.RawMessage) (gdl.Category, error) {
	if len(params) == 0 {
		return gdl.Category{}, fmt.Errorf("missing category parameter")
	}
	var cat gdl.Category
	if err := json.Unmarshal(params[0], &cat); err != nil {
		return gdl.Category{}, fmt.Errorf("invalid category parameter: %w", err)
	}
	if err := s.mgr.SaveCategory(cat); err != nil {
		return gdl.Category{}, err
	}
	return cat, nil
}

func (s *Server) methodDeleteCategory(params []json.RawMessage) (string, error) {
	if len(params) == 0 {
		return "", fmt.Errorf("missing category name")
	}
	var name string
	if err := json.Unmarshal(params[0], &name); err != nil {
		return "", fmt.Errorf("invalid category name: %w", err)
	}
	if err := s.mgr.DeleteCategory(name); err != nil {
		return "", err
	}
	return "OK", nil
}

func (s *Server) methodEditTask(params []json.RawMessage) (string, error) {
	if len(params) < 2 {
		return "", fmt.Errorf("missing GID or edit payload")
	}
	var gid string
	if err := json.Unmarshal(params[0], &gid); err != nil {
		return "", fmt.Errorf("invalid GID: %w", err)
	}
	var payload struct {
		URIs             []string `json:"uris"`
		Category         *string  `json:"category"`
		Split            *int     `json:"split"`
		MaxConnPerServer *int     `json:"maxConnectionPerServer"`
		MinSplitSize     *string  `json:"minSplitSize"`
		MaxDownloadLimit *string  `json:"maxDownloadLimit"`
		MaxUploadLimit   *string  `json:"maxUploadLimit"`
		LowestSpeedLimit *string  `json:"lowestSpeedLimit"`
		UserAgent        *string  `json:"userAgent"`
		Referer          *string  `json:"referer"`
		SeedRatio        *string  `json:"seedRatio"`
		SeedTime         *string  `json:"seedTime"`
		BTSequential     *bool    `json:"btSequential"`
		Out              *string  `json:"out"`
	}
	if err := json.Unmarshal(params[1], &payload); err != nil {
		return "", fmt.Errorf("invalid edit payload: %w", err)
	}
	if payload.Out != nil {
		return "", fmt.Errorf("output filename cannot be edited")
	}
	edit := gdl.TaskEdit{
		URIs:             payload.URIs,
		Category:         payload.Category,
		Split:            payload.Split,
		MaxConnPerServer: payload.MaxConnPerServer,
		UserAgent:        payload.UserAgent,
		Referer:          payload.Referer,
		BTSequential:     payload.BTSequential,
	}
	if payload.SeedRatio != nil {
		v := strings.TrimSpace(*payload.SeedRatio)
		if v != "" {
			f, err := strconv.ParseFloat(v, 64)
			if err != nil || f < 0 {
				return "", fmt.Errorf("invalid seedRatio: %q", v)
			}
			edit.SeedRatio = &f
		}
	}
	if payload.SeedTime != nil {
		v := strings.TrimSpace(*payload.SeedTime)
		if v != "" {
			f, err := strconv.ParseFloat(v, 64)
			if err != nil || f < 0 {
				return "", fmt.Errorf("invalid seedTime: %q", v)
			}
			d := time.Duration(f * float64(time.Minute))
			edit.SeedTime = &d
		}
	}
	if payload.MinSplitSize != nil {
		v := strings.TrimSpace(*payload.MinSplitSize)
		var parsed int64
		if v != "" && v != "0" {
			n, err := compat.ParseSize(v)
			if err != nil {
				return "", fmt.Errorf("invalid minSplitSize: %w", err)
			}
			parsed = n
		}
		edit.MinSplitSize = &parsed
	}
	if payload.MaxDownloadLimit != nil {
		v := strings.TrimSpace(*payload.MaxDownloadLimit)
		var parsed int64
		if v != "" && v != "0" {
			n, err := compat.ParseSize(v)
			if err != nil {
				return "", fmt.Errorf("invalid maxDownloadLimit: %w", err)
			}
			parsed = n
		}
		edit.RateLimit = &parsed
	}
	if payload.MaxUploadLimit != nil {
		v := strings.TrimSpace(*payload.MaxUploadLimit)
		var parsed int64
		if v != "" && v != "0" {
			n, err := compat.ParseSize(v)
			if err != nil {
				return "", fmt.Errorf("invalid maxUploadLimit: %w", err)
			}
			parsed = n
		}
		edit.UploadLimit = &parsed
	}
	if payload.LowestSpeedLimit != nil {
		v := strings.TrimSpace(*payload.LowestSpeedLimit)
		var parsed int64
		if v != "" && v != "0" {
			n, err := compat.ParseSize(v)
			if err != nil {
				return "", fmt.Errorf("invalid lowestSpeedLimit: %w", err)
			}
			parsed = n
		}
		edit.LowestSpeedLimit = &parsed
	}
	if err := s.mgr.EditTask(gid, edit); err != nil {
		return "", err
	}
	return "OK", nil
}

func (s *Server) methodGetGlobalOption(extended bool) map[string]string {
	cfg := s.mgr.Client().ConfigSnapshot()
	opts := map[string]string{
		"dir":                        cfg.Dir,
		"max-concurrent-downloads":   strconv.Itoa(cfg.MaxConcurrent),
		"max-connection-per-server":  strconv.Itoa(cfg.MaxConnPerServer),
		"split":                      strconv.Itoa(cfg.Split),
		"min-split-size":             strconv.FormatInt(cfg.MinSplitSize, 10),
		"max-overall-download-limit": strconv.FormatInt(cfg.GlobalRateLimit, 10),
		"file-allocation":            cfg.FileAllocation,
		"continue":                   strconv.FormatBool(cfg.Continue),
		"allow-overwrite":            strconv.FormatBool(cfg.AllowOverwrite),
		"auto-file-renaming":         strconv.FormatBool(cfg.AutoFileRename),
		"user-agent":                 cfg.UserAgent,
		"max-overall-upload-limit":   strconv.FormatInt(cfg.GlobalUploadLimit, 10),
		"listen-port":                cfg.ListenPort,
		"bt-max-peers":               strconv.Itoa(cfg.BTMaxPeers),
		"seed-ratio":                 strconv.FormatFloat(cfg.SeedRatio, 'f', -1, 64),
		"seed-time":                  strconv.FormatFloat(cfg.SeedTime.Minutes(), 'f', -1, 64),
		"enable-dht":                 strconv.FormatBool(cfg.EnableDHT),
		"enable-peer-exchange":       strconv.FormatBool(cfg.EnablePEX),
		"bt-enable-lpd":              strconv.FormatBool(cfg.EnableLPD),
		"bt-tracker":                      strings.Join(cfg.BTTracker, ","),
		"bt-exclude-tracker":              strings.Join(cfg.BTExcludeTracker, ","),
		"bt-prioritize-piece":             cfg.BTPrioritizePiece,
		"bt-metadata-only":                strconv.FormatBool(cfg.BTMetadataOnly),
		"bt-save-metadata":                strconv.FormatBool(cfg.BTSaveMetadata),
		"bt-load-saved-metadata":          strconv.FormatBool(cfg.BTLoadSavedMetadata),
		"bt-remove-unselected-file":       strconv.FormatBool(cfg.BTRemoveUnselectedFile),
		"bt-stop-timeout":                 strconv.Itoa(int(cfg.BTStopTimeout.Seconds())),
		"bt-detach-seed-only":             strconv.FormatBool(cfg.BTDetachSeedOnly),
		"bt-hash-check-seed":              strconv.FormatBool(cfg.BTHashCheckSeed),
		"bt-seed-unverified":              strconv.FormatBool(cfg.BTSeedUnverified),
		"follow-torrent":                  strconv.FormatBool(cfg.FollowTorrent),
		"follow-metalink":                 cfg.FollowMetalink,
		"hash-check-only":                 strconv.FormatBool(cfg.HashCheckOnly),
		"pause-metadata":                  strconv.FormatBool(cfg.PauseMetadata),
		"max-download-result":             strconv.Itoa(cfg.MaxDownloadResult),
		"keep-unfinished-download-result": strconv.FormatBool(cfg.KeepUnfinishedDownloadResult),
		"force-save":                      strconv.FormatBool(cfg.ForceSave),
		"save-not-found":                  strconv.FormatBool(cfg.SaveNotFound),
		"rpc-save-upload-metadata":        strconv.FormatBool(cfg.RPCSaveUploadMetadata),
		"stream-piece-selector":           cfg.StreamPieceSelector,
		"always-resume":                   strconv.FormatBool(cfg.AlwaysResume),
		"use-head":                        strconv.FormatBool(cfg.UseHead),
		"http-auth-challenge":             strconv.FormatBool(cfg.HTTPAuthChallenge),
		"dscp":                            strconv.Itoa(cfg.DSCP),
		"enable-mmap":                     strconv.FormatBool(cfg.EnableMmap),
		"uri-selector":                    cfg.URISelector,
		"max-download-limit":              strconv.FormatInt(cfg.DefaultRateLimit, 10),
		"lowest-speed-limit":              strconv.FormatInt(cfg.LowestSpeedLimit, 10),
		"all-proxy":                       cfg.AllProxy,
		"connect-timeout":                 strconv.Itoa(int(cfg.ConnectTimeout.Seconds())),
		"max-tries":                       strconv.Itoa(cfg.MaxTries),
		"on-download-start":               cfg.HookOnStart,
		"on-download-complete":            cfg.HookOnComplete,
		"on-download-error":               cfg.HookOnError,
		"on-download-pause":               cfg.HookOnPause,
		"on-download-stop":                cfg.HookOnStop,
		"on-bt-download-complete":         cfg.HookOnBTComplete,
	}
	if extended {
		opts["bt-sequential"] = strconv.FormatBool(cfg.BTSequential)
	}
	return opts
}

func (s *Server) methodRetryTask(params []json.RawMessage) (string, error) {
	if len(params) == 0 {
		return "", fmt.Errorf("missing GID")
	}
	var gid string
	if err := json.Unmarshal(params[0], &gid); err != nil {
		return "", err
	}
	task, err := s.mgr.RetryTask(gid)
	if err != nil {
		return "", err
	}
	return task.GID, nil
}

func sliceTasks(snaps []gdl.TaskSnapshot, params []json.RawMessage) []gdl.TaskSnapshot {
	if len(params) == 0 || len(snaps) == 0 {
		return snaps
	}
	var offset int
	if err := json.Unmarshal(params[0], &offset); err != nil {
		return snaps
	}
	num := len(snaps)
	if len(params) >= 2 {
		if err := json.Unmarshal(params[1], &num); err != nil {
			num = len(snaps)
		}
	}
	if num <= 0 {
		return []gdl.TaskSnapshot{}
	}
	start := offset
	if start < 0 {
		start = len(snaps) + start
		if start < 0 {
			start = 0
		}
	}
	if start >= len(snaps) {
		return []gdl.TaskSnapshot{}
	}
	end := start + num
	if end > len(snaps) {
		end = len(snaps)
	}
	return snaps[start:end]
}

func (s *Server) methodRemoveDownloadResult(params []json.RawMessage) (string, error) {
	if len(params) == 0 {
		return "", fmt.Errorf("missing GID")
	}
	var gid string
	if err := json.Unmarshal(params[0], &gid); err != nil {
		return "", err
	}
	if err := s.mgr.RemoveResult(gid); err != nil {
		return "", err
	}
	return "OK", nil
}

func (s *Server) methodDeleteTask(params []json.RawMessage) (string, error) {
	if len(params) == 0 {
		return "", fmt.Errorf("missing GID")
	}
	var gid string
	if err := json.Unmarshal(params[0], &gid); err != nil {
		return "", err
	}
	deleteFiles := false
	if len(params) > 1 {
		var opts struct {
			DeleteFiles bool `json:"deleteFiles"`
		}
		if err := json.Unmarshal(params[1], &opts); err == nil {
			deleteFiles = opts.DeleteFiles
		} else {
			var flag bool
			if berr := json.Unmarshal(params[1], &flag); berr == nil {
				deleteFiles = flag
			}
		}
	}
	if err := s.mgr.DeleteTask(gid, deleteFiles); err != nil {
		return "", err
	}
	return "OK", nil
}

func (s *Server) methodMulticall(params []json.RawMessage) ([]any, error) {
	if len(params) == 0 {
		return nil, fmt.Errorf("missing calls")
	}
	var calls []struct {
		MethodName string            `json:"methodName"`
		Params     []json.RawMessage `json:"params"`
	}
	if err := json.Unmarshal(params[0], &calls); err != nil {
		return nil, err
	}
	results := make([]any, len(calls))
	for i, c := range calls {
		resp := s.dispatch(rpcRequest{JSONRPC: "2.0", Method: c.MethodName, Params: c.Params})
		if resp.Error != nil {
			results[i] = map[string]any{"code": resp.Error.Code, "message": resp.Error.Message}
		} else {
			results[i] = []any{resp.Result}
		}
	}
	return results, nil
}

func (s *Server) formatTasks(snaps []gdl.TaskSnapshot) []map[string]any {
	out := make([]map[string]any, len(snaps))
	for i, snap := range snaps {
		out[i] = s.formatTask(snap)
	}
	return out
}

func (s *Server) formatTaskFiles(snap gdl.TaskSnapshot) []map[string]any {
	if snap.BTSnapshot != nil && len(snap.BTSnapshot.Files) > 0 {
		out := make([]map[string]any, len(snap.BTSnapshot.Files))
		for i, f := range snap.BTSnapshot.Files {
			out[i] = map[string]any{
				"index":           strconv.Itoa(f.Index),
				"path":            f.Path,
				"length":          strconv.FormatInt(f.Length, 10),
				"completedLength": strconv.FormatInt(f.CompletedLength, 10),
				"selected":        strconv.FormatBool(f.Selected),
				"uris":            []map[string]string{},
			}
		}
		return out
	}
	outPath := s.mgr.ResolveOutPath(snap)
	uris := make([]map[string]string, len(snap.URIs))
	for i, u := range snap.URIs {
		st := "waiting"
		if i == 0 && (snap.Status == gdl.StatusActive || snap.Status == gdl.StatusComplete) {
			st = "used"
		}
		uris[i] = map[string]string{"uri": u, "status": st}
	}
	return []map[string]any{{
		"index":           "1",
		"path":            outPath,
		"length":          strconv.FormatInt(snap.Progress.TotalBytes, 10),
		"completedLength": strconv.FormatInt(snap.Progress.CompletedBytes, 10),
		"selected":        "true",
		"uris":            uris,
	}}
}

func (s *Server) formatTask(snap gdl.TaskSnapshot) map[string]any {
	m := map[string]any{
		"gid":             snap.GID,
		"status":          string(snap.Status),
		"totalLength":     strconv.FormatInt(snap.Progress.TotalBytes, 10),
		"completedLength": strconv.FormatInt(snap.Progress.CompletedBytes, 10),
		"downloadSpeed":   strconv.FormatInt(int64(snap.Progress.Speed), 10),
		"uploadLength":    strconv.FormatInt(snap.Progress.UploadBytes, 10),
		"uploadSpeed":     strconv.FormatInt(int64(snap.Progress.UploadSpeed), 10),
		"connections":     strconv.Itoa(snap.Progress.ActiveConns),
		"dir":             snap.Dir,
		"files":           s.formatTaskFiles(snap),
	}
	if snap.Category != "" {
		m["category"] = snap.Category
	}
	if snap.PackageID != "" {
		m["packageId"] = snap.PackageID
	}
	if snap.PackageName != "" {
		m["packageName"] = snap.PackageName
	}
	if snap.IsTorrent || snap.InfoHash != "" || snap.BTSnapshot != nil {
		m["isTorrent"] = true
		ih := snap.InfoHash
		if ih == "" && snap.BTSnapshot != nil {
			ih = snap.BTSnapshot.InfoHash
		}
		if ih != "" {
			m["infoHash"] = ih
		}
		if snap.BTSnapshot != nil {
			m["numSeeders"] = strconv.Itoa(snap.BTSnapshot.NumSeeders)
			m["seeder"] = strconv.FormatBool(snap.BTSnapshot.Seeder)
			m["bitfield"] = snap.BTSnapshot.Bitfield
			m["numPieces"] = strconv.Itoa(snap.BTSnapshot.NumPieces)
			m["pieceLength"] = strconv.FormatInt(snap.BTSnapshot.PieceLength, 10)
			btObj := map[string]any{
				"info": map[string]any{"name": snap.BTSnapshot.Name},
			}
			if snap.BTSnapshot.Comment != "" {
				btObj["comment"] = snap.BTSnapshot.Comment
			}
			if snap.BTSnapshot.CreationDate > 0 {
				btObj["creationDate"] = snap.BTSnapshot.CreationDate
			}
			if len(snap.BTSnapshot.Trackers) > 0 {
				announce := make([][]string, len(snap.BTSnapshot.Trackers))
				for i, tr := range snap.BTSnapshot.Trackers {
					announce[i] = []string{tr.URL}
				}
				btObj["announceList"] = announce
			}
			m["bittorrent"] = btObj
		} else {
			m["numSeeders"] = strconv.Itoa(snap.Progress.NumSeeders)
			m["seeder"] = strconv.FormatBool(snap.Progress.Seeder)
			if snap.Progress.Bitfield != "" {
				m["bitfield"] = snap.Progress.Bitfield
			}
			if snap.Progress.NumPieces > 0 {
				m["numPieces"] = strconv.Itoa(snap.Progress.NumPieces)
				m["pieceLength"] = strconv.FormatInt(snap.Progress.PieceLength, 10)
			}
		}
	}
	if snap.FileMissing {
		m["fileMissing"] = true
	}
	if snap.Err != nil {
		m["errorCode"] = strconv.Itoa(compat.ExitCode(snap.Err))
		m["errorMessage"] = snap.Err.Error()
	}
	return m
}

// Minimal RFC 6455 WebSocket handler (zero external dependencies).
const wsGUID = "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"

func (s *Server) handleWebSocket(w http.ResponseWriter, r *http.Request) {
	key := r.Header.Get("Sec-WebSocket-Key")
	if key == "" {
		http.Error(w, "missing Sec-WebSocket-Key", http.StatusBadRequest)
		return
	}
	hj, ok := w.(http.Hijacker)
	if !ok {
		http.Error(w, "hijacking not supported", http.StatusInternalServerError)
		return
	}
	conn, rw, err := hj.Hijack()
	if err != nil {
		return
	}
	wc := &wsClient{conn: conn, w: rw.Writer}
	s.trackWSClient(wc, true)
	defer func() {
		s.trackWSClient(wc, false)
		_ = conn.Close()
	}()

	sum := sha1.Sum([]byte(key + wsGUID))
	accept := base64.StdEncoding.EncodeToString(sum[:])
	wc.mu.Lock()
	_, _ = fmt.Fprintf(wc.w, "HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: %s\r\n\r\n", accept)
	_ = wc.w.Flush()
	wc.mu.Unlock()

	for {
		opcode, payload, rerr := readWSFrame(rw.Reader, s.maxReqSize)
		if rerr != nil {
			return
		}
		switch opcode {
		case 0x8: // close
			wc.mu.Lock()
			_ = writeWSFrame(wc.w, 0x8, nil)
			_ = wc.w.Flush()
			wc.mu.Unlock()
			return
		case 0x9: // ping -> pong
			wc.mu.Lock()
			_ = writeWSFrame(wc.w, 0xA, payload)
			_ = wc.w.Flush()
			wc.mu.Unlock()
		case 0x1, 0x2: // text / binary
			resp := s.processPayload(payload)
			wc.mu.Lock()
			werr := writeWSFrame(wc.w, 0x1, resp)
			if werr == nil {
				werr = wc.w.Flush()
			}
			wc.mu.Unlock()
			if werr != nil {
				return
			}
		}
	}
}

func readWSFrame(r *bufio.Reader, maxSize int64) (byte, []byte, error) {
	hdr := make([]byte, 2)
	if _, err := io.ReadFull(r, hdr); err != nil {
		return 0, nil, err
	}
	opcode := hdr[0] & 0x0F
	masked := (hdr[1] & 0x80) != 0
	length := uint64(hdr[1] & 0x7F)
	switch length {
	case 126:
		var ext uint16
		if err := binary.Read(r, binary.BigEndian, &ext); err != nil {
			return 0, nil, err
		}
		length = uint64(ext)
	case 127:
		if err := binary.Read(r, binary.BigEndian, &length); err != nil {
			return 0, nil, err
		}
	}
	if maxSize > 0 && length > uint64(maxSize) {
		return 0, nil, fmt.Errorf("websocket frame too large: %d > %d", length, maxSize)
	}
	var maskKey [4]byte
	if masked {
		if _, err := io.ReadFull(r, maskKey[:]); err != nil {
			return 0, nil, err
		}
	}
	payload := make([]byte, length)
	if _, err := io.ReadFull(r, payload); err != nil {
		return 0, nil, err
	}
	if masked {
		for i := range payload {
			payload[i] ^= maskKey[i%4]
		}
	}
	return opcode, payload, nil
}

func writeWSFrame(w *bufio.Writer, opcode byte, payload []byte) error {
	if err := w.WriteByte(0x80 | opcode); err != nil {
		return err
	}
	n := len(payload)
	switch {
	case n <= 125:
		if err := w.WriteByte(byte(n)); err != nil {
			return err
		}
	case n <= 65535:
		if err := w.WriteByte(126); err != nil {
			return err
		}
		if err := binary.Write(w, binary.BigEndian, uint16(n)); err != nil {
			return err
		}
	default:
		if err := w.WriteByte(127); err != nil {
			return err
		}
		if err := binary.Write(w, binary.BigEndian, uint64(n)); err != nil {
			return err
		}
	}
	_, err := w.Write(payload)
	return err
}

func (s *Server) trackWSClient(wc *wsClient, add bool) {
	s.wsMu.Lock()
	defer s.wsMu.Unlock()
	if s.wsClients == nil {
		s.wsClients = make(map[*wsClient]struct{})
	}
	if add {
		s.wsClients[wc] = struct{}{}
	} else {
		delete(s.wsClients, wc)
	}
}

// BroadcastNotification sends an aria2c-compatible JSON-RPC notification to all connected WebSocket clients.
func (s *Server) BroadcastNotification(method, gid string) {
	payload, err := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"method":  method,
		"params":  []map[string]string{{"gid": gid}},
	})
	if err != nil {
		return
	}
	s.wsMu.Lock()
	clients := make([]*wsClient, 0, len(s.wsClients))
	for wc := range s.wsClients {
		clients = append(clients, wc)
	}
	s.wsMu.Unlock()
	for _, wc := range clients {
		wc.mu.Lock()
		_ = writeWSFrame(wc.w, 0x1, payload)
		_ = wc.w.Flush()
		wc.mu.Unlock()
	}
}

func (s *Server) closeWebSockets() {
	s.wsMu.Lock()
	clients := make([]*wsClient, 0, len(s.wsClients))
	for wc := range s.wsClients {
		clients = append(clients, wc)
	}
	s.wsMu.Unlock()
	for _, wc := range clients {
		_ = wc.conn.Close()
	}
}

// ListenAndServe starts the HTTP/WS JSON-RPC server and shuts down gracefully when ctx is canceled.
func (s *Server) ListenAndServe(ctx context.Context, addr, certFile, keyFile string) error {
	mux := http.NewServeMux()
	mux.Handle("/jsonrpc", s)
	mux.Handle("/rpc", s)
	if s.uiHandler != nil {
		mux.Handle("/", s.uiHandler)
	}
	srv := &http.Server{Addr: addr, Handler: mux}
	srv.RegisterOnShutdown(s.closeWebSockets)
	if s.scheduler != nil {
		go s.scheduler.Start(ctx, 30*time.Second, s.ApplyScheduleRule)
	}

	errCh := make(chan error, 1)
	go func() {
		var err error
		if certFile != "" && keyFile != "" {
			err = srv.ListenAndServeTLS(certFile, keyFile)
		} else {
			err = srv.ListenAndServe()
		}
		if err != nil && err != http.ErrServerClosed {
			errCh <- err
		}
		close(errCh)
	}()

	select {
	case <-ctx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := srv.Shutdown(shutdownCtx); err != nil {
			_ = srv.Close()
		}
		<-errCh
		return nil
	case err := <-errCh:
		return err
	}
}
