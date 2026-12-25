package rpc_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"github.com/divyam234/gdl"
	"github.com/divyam234/gdl/rpc"
)

func newNamespaceTestServer(t *testing.T) (*httptest.Server, func(method string, params ...any) map[string]any) {
	t.Helper()
	cfg := gdl.DefaultConfig()
	cfg.Dir = t.TempDir()
	cfg.MaxConcurrent = 2
	cfg.Split = 2
	client, err := gdl.NewClient(cfg)
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	mgr := gdl.NewManager(client)
	t.Cleanup(mgr.Shutdown)
	srv := rpc.NewServer(mgr, rpc.Options{Version: "test-ns"})
	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)

	call := func(method string, params ...any) map[string]any {
		t.Helper()
		if params == nil {
			params = []any{}
		}
		body, err := json.Marshal(map[string]any{
			"jsonrpc": "2.0",
			"id":      1,
			"method":  method,
			"params":  params,
		})
		if err != nil {
			t.Fatalf("marshal %s: %v", method, err)
		}
		resp, err := http.Post(ts.URL+"/jsonrpc", "application/json", bytes.NewReader(body))
		if err != nil {
			t.Fatalf("post %s: %v", method, err)
		}
		defer resp.Body.Close()
		var out map[string]any
		if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
			t.Fatalf("decode %s: %v", method, err)
		}
		return out
	}

	return ts, call
}

func TestGDLPrimaryNamespaceAndExtendedOptions(t *testing.T) {
	fileSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("hello gdl namespace"))
	}))
	defer fileSrv.Close()

	_, call := newNamespaceTestServer(t)

	// Core version & session under gdl.*
	ver := call("gdl.getVersion")
	if ver["error"] != nil {
		t.Fatalf("gdl.getVersion failed: %v", ver["error"])
	}
	if ver["result"].(map[string]any)["version"] != "test-ns" {
		t.Fatalf("unexpected version: %v", ver["result"])
	}

	sess := call("gdl.getSessionInfo")
	if sess["error"] != nil || sess["result"].(map[string]any)["sessionId"] == "" {
		t.Fatalf("gdl.getSessionInfo failed: %v", sess)
	}

	// Add a paused task with both standard and gdl-extended options via gdl.addUri.
	addResp := call("gdl.addUri", []string{fileSrv.URL + "/archive.zip"}, map[string]any{
		"pause":         "true",
		"out":           "custom.zip",
		"split":         "4",
		"category":      "Archives",
		"package-id":    "pkg-42",
		"package-name":  "Release Bundle",
		"bt-sequential": "true",
	})
	if addResp["error"] != nil {
		t.Fatalf("gdl.addUri failed: %v", addResp["error"])
	}
	gid := addResp["result"].(string)

	// gdl.getOption returns both standard and extended options.
	gdlOpts := call("gdl.getOption", gid)["result"].(map[string]any)
	if gdlOpts["out"] != "custom.zip" || gdlOpts["split"] != "4" {
		t.Fatalf("expected standard options on gdl.getOption, got %+v", gdlOpts)
	}
	if gdlOpts["category"] != "Archives" || gdlOpts["package-id"] != "pkg-42" || gdlOpts["package-name"] != "Release Bundle" || gdlOpts["bt-sequential"] != "true" {
		t.Fatalf("expected extended options on gdl.getOption, got %+v", gdlOpts)
	}

	// gdl.changeOption updates extended options.
	if resp := call("gdl.changeOption", gid, map[string]string{
		"category":      "Backups",
		"package-name":  "Updated Bundle",
		"bt-sequential": "false",
	}); resp["error"] != nil {
		t.Fatalf("gdl.changeOption failed: %v", resp["error"])
	}
	gdlOpts = call("gdl.getOption", gid)["result"].(map[string]any)
	if gdlOpts["category"] != "Backups" || gdlOpts["package-name"] != "Updated Bundle" || gdlOpts["bt-sequential"] != "false" {
		t.Fatalf("expected updated extended options on gdl.getOption, got %+v", gdlOpts)
	}

	// gdl.getGlobalOption / gdl.changeGlobalOption support bt-sequential.
	if resp := call("gdl.changeGlobalOption", map[string]string{"bt-sequential": "true"}); resp["error"] != nil {
		t.Fatalf("gdl.changeGlobalOption failed: %v", resp["error"])
	}
	gdlGlobal := call("gdl.getGlobalOption")["result"].(map[string]any)
	if gdlGlobal["bt-sequential"] != "true" {
		t.Fatalf("expected bt-sequential=true in gdl.getGlobalOption, got %+v", gdlGlobal["bt-sequential"])
	}

	// Core lifecycle under gdl.*
	if st := call("gdl.tellStatus", gid); st["error"] != nil {
		t.Fatalf("gdl.tellStatus failed: %v", st["error"])
	}
	if resp := call("gdl.tellWaiting", 0, 10); resp["error"] != nil || len(resp["result"].([]any)) != 1 {
		t.Fatalf("gdl.tellWaiting unexpected: %v", resp)
	}
	if resp := call("gdl.getGlobalStat"); resp["error"] != nil {
		t.Fatalf("gdl.getGlobalStat failed: %v", resp["error"])
	}
	if resp := call("gdl.pauseAll"); resp["error"] != nil {
		t.Fatalf("gdl.pauseAll failed: %v", resp["error"])
	}
	if resp := call("gdl.remove", gid); resp["error"] != nil {
		t.Fatalf("gdl.remove failed: %v", resp["error"])
	}
	if resp := call("gdl.purgeDownloadResult"); resp["error"] != nil {
		t.Fatalf("gdl.purgeDownloadResult failed: %v", resp["error"])
	}
}

func TestAria2CompatAliasStrictOptionsAndMethods(t *testing.T) {
	fileSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("aria2 compat payload"))
	}))
	defer fileSrv.Close()

	_, call := newNamespaceTestServer(t)

	// aria2.addUri accepts valid aria2c options but ignores gdl-only options.
	addResp := call("aria2.addUri", []string{fileSrv.URL + "/file.bin"}, map[string]any{
		"pause":         "true",
		"out":           "compat.bin",
		"split":         "3",
		"category":      "ShouldBeIgnored",
		"package-id":    "pkg-ignored",
		"package-name":  "Ignored Package",
		"bt-sequential": "true",
	})
	if addResp["error"] != nil {
		t.Fatalf("aria2.addUri failed: %v", addResp["error"])
	}
	gid := addResp["result"].(string)

	// Inspect via gdl.getOption to confirm gdl-only options were NOT applied by aria2.addUri.
	gdlOpts := call("gdl.getOption", gid)["result"].(map[string]any)
	if gdlOpts["out"] != "compat.bin" || gdlOpts["split"] != "3" {
		t.Fatalf("expected valid aria2c options to apply, got %+v", gdlOpts)
	}
	if gdlOpts["category"] == "ShouldBeIgnored" {
		t.Fatalf("expected aria2.addUri to ignore gdl-only category option, got %+v", gdlOpts)
	}
	if _, hasPkgID := gdlOpts["package-id"]; hasPkgID {
		t.Fatalf("expected aria2.addUri to ignore package-id, got %+v", gdlOpts)
	}
	if _, hasPkgName := gdlOpts["package-name"]; hasPkgName {
		t.Fatalf("expected aria2.addUri to ignore package-name, got %+v", gdlOpts)
	}
	if _, hasSeq := gdlOpts["bt-sequential"]; hasSeq {
		t.Fatalf("expected aria2.addUri to ignore bt-sequential, got %+v", gdlOpts)
	}

	// aria2.getOption omits gdl-only option keys even if set via gdl.changeOption.
	_ = call("gdl.changeOption", gid, map[string]string{
		"category":      "Videos",
		"package-id":    "pkg-99",
		"package-name":  "Movie Pack",
		"bt-sequential": "true",
	})
	ariaOpts := call("aria2.getOption", gid)["result"].(map[string]any)
	for _, forbidden := range []string{"category", "package-id", "package-name", "bt-sequential"} {
		if _, exists := ariaOpts[forbidden]; exists {
			t.Fatalf("aria2.getOption should not expose gdl-only key %q, got %+v", forbidden, ariaOpts)
		}
	}

	// aria2.changeGlobalOption ignores bt-sequential and aria2.getGlobalOption omits it.
	if resp := call("aria2.changeGlobalOption", map[string]string{
		"split":         "6",
		"bt-sequential": "true",
	}); resp["error"] != nil {
		t.Fatalf("aria2.changeGlobalOption failed: %v", resp["error"])
	}
	ariaGlobal := call("aria2.getGlobalOption")["result"].(map[string]any)
	if ariaGlobal["split"] != "6" {
		t.Fatalf("expected split=6 in aria2.getGlobalOption, got %v", ariaGlobal["split"])
	}
	if _, exists := ariaGlobal["bt-sequential"]; exists {
		t.Fatalf("aria2.getGlobalOption should not expose bt-sequential")
	}
	gdlGlobal := call("gdl.getGlobalOption")["result"].(map[string]any)
	if gdlGlobal["bt-sequential"] != "false" {
		t.Fatalf("expected aria2.changeGlobalOption not to modify bt-sequential, got %v", gdlGlobal["bt-sequential"])
	}

	// Extended gdl-only methods must NOT exist under aria2.*
	for _, invalid := range []string{"aria2.grabLinks", "aria2.listHosters", "aria2.listCategories", "aria2.getTelemetry", "aria2.addMedia"} {
		resp := call(invalid)
		if resp["error"] == nil {
			t.Fatalf("expected method-not-found error for %s, got result %v", invalid, resp["result"])
		}
		errObj := resp["error"].(map[string]any)
		if int(errObj["code"].(float64)) != -32601 {
			t.Fatalf("expected -32601 for %s, got %v", invalid, errObj)
		}
	}

	// system.listMethods advertises both primary gdl.* methods and aria2.* compat aliases.
	rawMethods := call("system.listMethods")["result"].([]any)
	methods := make([]string, len(rawMethods))
	for i, m := range rawMethods {
		methods[i] = m.(string)
	}
	for _, want := range []string{"gdl.addUri", "gdl.getVersion", "gdl.grabLinks", "aria2.addUri", "aria2.getVersion"} {
		if !slices.Contains(methods, want) {
			t.Fatalf("system.listMethods missing %q", want)
		}
	}
	if slices.Index(methods, "gdl.addUri") > slices.Index(methods, "aria2.addUri") {
		t.Fatalf("expected primary gdl.* methods to be listed before aria2.* compat aliases")
	}
}
