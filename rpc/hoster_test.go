package rpc

import (
	"encoding/json"
	"testing"

	"github.com/divyam234/gdl"
	"github.com/divyam234/gdl/hoster"
)

func TestHosterAndAccountRPC(t *testing.T) {
	client, err := gdl.NewClient(gdl.Config{Dir: t.TempDir()})
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	mgr := gdl.NewManager(client)
	srv := NewServer(mgr, Options{})

	// 1. List built-in hosters
	listResp := srv.dispatch(rpcRequest{JSONRPC: "2.0", ID: 1, Method: "gdl.listHosters"})
	if listResp.Error != nil {
		t.Fatalf("listHosters error: %+v", listResp.Error)
	}
	hosters := listResp.Result.([]hoster.HosterInfo)
	if len(hosters) < 8 {
		t.Fatalf("expected >=8 built-in hosters, got %d", len(hosters))
	}

	// 2. Resolve Dropbox URL
	resResp := srv.dispatch(rpcRequest{
		JSONRPC: "2.0",
		ID:      2,
		Method:  "gdl.resolveHoster",
		Params:  []json.RawMessage{json.RawMessage(`{"url":"https://www.dropbox.com/s/abc/test.zip?dl=0"}`)},
	})
	if resResp.Error != nil {
		t.Fatalf("resolveHoster error: %+v", resResp.Error)
	}
	resolved := resResp.Result.(*hoster.ResolvedResult)
	if resolved.Provider != "dropbox" || len(resolved.Files) != 1 {
		t.Fatalf("unexpected resolve result: %+v", resolved)
	}

	// 3. Save, list (masked), and delete account
	saveResp := srv.dispatch(rpcRequest{
		JSONRPC: "2.0",
		ID:      3,
		Method:  "gdl.saveAccount",
		Params:  []json.RawMessage{json.RawMessage(`{"provider":"realdebrid","label":"RD","apiKey":"supersecret","enabled":true}`)},
	})
	if saveResp.Error != nil {
		t.Fatalf("saveAccount error: %+v", saveResp.Error)
	}
	acct := saveResp.Result.(hoster.Account)
	if acct.APIKey != hoster.MaskedSecret {
		t.Fatalf("expected masked apiKey, got %q", acct.APIKey)
	}

	idParam, _ := json.Marshal(acct.ID)
	delResp := srv.dispatch(rpcRequest{
		JSONRPC: "2.0",
		ID:      4,
		Method:  "gdl.deleteAccount",
		Params:  []json.RawMessage{idParam},
	})
	if delResp.Error != nil {
		t.Fatalf("deleteAccount error: %+v", delResp.Error)
	}
}
