package rpc

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/divyam234/gdl"
)

func TestAutomationRPC(t *testing.T) {
	client, err := gdl.NewClient(gdl.Config{Dir: t.TempDir()})
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	defer client.Close()
	mgr := gdl.NewManager(client)
	defer mgr.Shutdown()
	srv := NewServer(mgr, Options{})

	call := func(method string, params ...any) rpcResponse {
		t.Helper()
		rawParams := make([]json.RawMessage, len(params))
		for i, p := range params {
			b, _ := json.Marshal(p)
			rawParams[i] = b
		}
		body, _ := json.Marshal(rpcRequest{JSONRPC: "2.0", ID: 1, Method: method, Params: rawParams})
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/jsonrpc", bytes.NewReader(body))
		srv.ServeHTTP(rec, req)
		var resp rpcResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
			t.Fatalf("%s decode: %v", method, err)
		}
		if resp.Error != nil {
			t.Fatalf("%s error: %+v", method, resp.Error)
		}
		return resp
	}

	// 1. Schedule Rule CRUD
	saveRuleResp := call("gdl.saveScheduleRule", map[string]any{
		"name":          "Daytime Cap",
		"enabled":       true,
		"days":          []int{1, 2, 3, 4, 5},
		"startTime":     "09:00",
		"endTime":       "18:00",
		"action":        "limit",
		"downloadLimit": 5242880,
		"priority":      10,
	})
	ruleMap := saveRuleResp.Result.(map[string]any)
	ruleID := ruleMap["id"].(string)
	if ruleID == "" {
		t.Fatalf("expected non-empty rule id")
	}
	listRulesResp := call("gdl.listScheduleRules")
	if len(listRulesResp.Result.([]any)) != 1 {
		t.Fatalf("expected 1 rule, got %v", listRulesResp.Result)
	}
	call("gdl.deleteScheduleRule", ruleID)

	// 2. Event Hook CRUD + TestHook
	var hit bool
	whSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hit = true
		w.WriteHeader(http.StatusOK)
	}))
	defer whSrv.Close()

	saveHookResp := call("gdl.saveEventHook", map[string]any{
		"name":    "Discord Notify",
		"enabled": true,
		"event":   "onTaskComplete",
		"type":    "webhook",
		"url":     whSrv.URL,
	})
	hookID := saveHookResp.Result.(map[string]any)["id"].(string)
	call("gdl.testEventHook", hookID)
	if !hit {
		t.Fatalf("expected testEventHook to hit webhook server")
	}
	call("gdl.deleteEventHook", hookID)

	// 3. Proxy Pool CRUD + masking
	saveProxyResp := call("gdl.saveProxy", map[string]any{
		"name":     "SOCKS5 Exit",
		"url":      "socks5://127.0.0.1:1080",
		"username": "alice",
		"password": "topsecret",
		"domains":  []string{"*.mega.nz"},
		"enabled":  true,
	})
	pxMap := saveProxyResp.Result.(map[string]any)
	if pxMap["password"] != "********" {
		t.Fatalf("expected masked password, got %v", pxMap["password"])
	}
	pxID := pxMap["id"].(string)
	listPx := call("gdl.listProxies")
	if len(listPx.Result.([]any)) != 1 {
		t.Fatalf("expected 1 proxy, got %v", listPx.Result)
	}
	call("gdl.deleteProxy", pxID)
}
