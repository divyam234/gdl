package rpc_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/divyam234/gdl"
	"github.com/divyam234/gdl/rpc"
)

func TestExtensionOriginCORS(t *testing.T) {
	client, err := gdl.NewClient(gdl.DefaultConfig())
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	mgr := gdl.NewManager(client)
	defer mgr.Shutdown()

	// AllowOriginAll is false by default; extension origins must still receive CORS headers.
	srv := httptest.NewServer(rpc.NewServer(mgr, rpc.Options{AllowOriginAll: false}))
	defer srv.Close()

	for _, origin := range []string{
		"chrome-extension://abcdefghijklmnop",
		"moz-extension://12345678-1234-1234-1234-123456789abc",
	} {
		req, _ := http.NewRequest(http.MethodOptions, srv.URL+"/jsonrpc", nil)
		req.Header.Set("Origin", origin)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()

		if got := resp.Header.Get("Access-Control-Allow-Origin"); got != origin {
			t.Fatalf("Origin %q: Access-Control-Allow-Origin = %q, want %q", origin, got, origin)
		}
		if hdrs := resp.Header.Get("Access-Control-Allow-Headers"); !strings.Contains(hdrs, "Authorization") {
			t.Fatalf("Origin %q: Access-Control-Allow-Headers = %q, want Authorization included", origin, hdrs)
		}
	}

	// Regular web origins should remain blocked when AllowOriginAll is false.
	req, _ := http.NewRequest(http.MethodOptions, srv.URL+"/jsonrpc", nil)
	req.Header.Set("Origin", "https://evil.example")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if got := resp.Header.Get("Access-Control-Allow-Origin"); got != "" {
		t.Fatalf("web origin got Access-Control-Allow-Origin = %q, want empty", got)
	}
}
