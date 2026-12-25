package rpc

import (
	"crypto/aes"
	"crypto/cipher"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/divyam234/gdl"
)

func TestLinkGrabberAndPackagizerRPC(t *testing.T) {
	fileSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", "11")
		_, _ = w.Write([]byte("hello world"))
	}))
	defer fileSrv.Close()

	dir := t.TempDir()
	client, err := gdl.NewClient(gdl.Config{Dir: dir})
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	mgr := gdl.NewManager(client)
	srv := NewServer(mgr, Options{})

	// 1. Save a Packagizer rule
	saveResp := srv.dispatch(rpcRequest{
		JSONRPC: "2.0",
		ID:      1,
		Method:  "gdl.savePackagizerRule",
		Params: []json.RawMessage{
			json.RawMessage(`{"name":"Bin Rule","enabled":true,"priority":10,"filenamePattern":"\\.bin$","setPackageName":"Binaries"}`),
		},
	})
	if saveResp.Error != nil {
		t.Fatalf("savePackagizerRule error: %+v", saveResp.Error)
	}

	// 2. Grab a link
	grabPayload, _ := json.Marshal(map[string]any{
		"urls": []string{fileSrv.URL + "/payload.bin"},
	})
	grabResp := srv.dispatch(rpcRequest{
		JSONRPC: "2.0",
		ID:      2,
		Method:  "gdl.grabLinks",
		Params:  []json.RawMessage{grabPayload},
	})
	if grabResp.Error != nil {
		t.Fatalf("grabLinks error: %+v", grabResp.Error)
	}

	// 3. Confirm grabbed -> queued paused with packageName "Binaries"
	confirmResp := srv.dispatch(rpcRequest{
		JSONRPC: "2.0",
		ID:      3,
		Method:  "gdl.confirmGrabbed",
		Params:  []json.RawMessage{json.RawMessage(`{"paused":true}`)},
	})
	if confirmResp.Error != nil {
		t.Fatalf("confirmGrabbed error: %+v", confirmResp.Error)
	}
	resMap := confirmResp.Result.(map[string]any)
	if resMap["count"].(int) != 1 {
		t.Fatalf("expected 1 confirmed task, got %+v", resMap)
	}

	tasks := mgr.ListByStatus()
	if len(tasks) != 1 || tasks[0].PackageName != "Binaries" || tasks[0].PackageID == "" {
		t.Fatalf("expected task with packageName=Binaries and packageId, got %+v", tasks)
	}

	// 4. Remove package via gdl.removePackage
	pkgIDParam, _ := json.Marshal(tasks[0].PackageID)
	rmResp := srv.dispatch(rpcRequest{
		JSONRPC: "2.0",
		ID:      4,
		Method:  "gdl.removePackage",
		Params:  []json.RawMessage{pkgIDParam},
	})
	if rmResp.Error != nil {
		t.Fatalf("removePackage error: %+v", rmResp.Error)
	}

	// 5. Click'n'Load HTTP endpoint test
	cnlSrv := httptest.NewServer(srv.ClickNLoadHandler())
	defer cnlSrv.Close()

	keyHex := "0123456789abcdef0123456789abcdef"
	key, _ := hex.DecodeString(keyHex)
	plain := []byte(fileSrv.URL + "/cnl-test.bin")
	pad := aes.BlockSize - (len(plain) % aes.BlockSize)
	padded := append(append([]byte(nil), plain...), make([]byte, pad)...)
	for i := len(plain); i < len(padded); i++ {
		padded[i] = byte(pad)
	}
	blk, _ := aes.NewCipher(key)
	ct := make([]byte, len(padded))
	cipher.NewCBCEncrypter(blk, key).CryptBlocks(ct, padded)

	form := url.Values{}
	form.Set("crypted", base64.StdEncoding.EncodeToString(ct))
	form.Set("jk", "function f(){ return '"+keyHex+"';}")
	form.Set("package", "CNLPack")
	resp, err := http.Post(cnlSrv.URL+"/flash/addcrypted2", "application/x-www-form-urlencoded", strings.NewReader(form.Encode()))
	if err != nil {
		t.Fatalf("POST /flash/addcrypted2: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK from Click'n'Load, got %d", resp.StatusCode)
	}
	grabbed := srv.Grabber().List()
	if len(grabbed) != 1 || grabbed[0].PackageName != "Binaries" {
		t.Fatalf("expected 1 grabbed item from Click'n'Load (overridden by Packagizer to Binaries), got %+v", grabbed)
	}
}
