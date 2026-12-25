package hoster

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestMega_KeyDecodeAttributeAndCTRStreamDecrypt(t *testing.T) {
	// Construct a 32-byte Mega raw key: upper 16 bytes + lower 16 bytes (first 8 = nonce)
	rawKey := make([]byte, 32)
	for i := range rawKey {
		rawKey[i] = byte(i + 1)
	}
	keyB64 := base64.RawURLEncoding.EncodeToString(rawKey)

	aesKey, nonce, err := DecodeMegaKey(keyB64)
	if err != nil {
		t.Fatalf("DecodeMegaKey: %v", err)
	}

	// Encrypt Mega attributes MEGA{"n":"secret-file.mkv"} with AES-128-CBC zero IV
	attrPlain := []byte(`MEGA{"n":"secret-file.mkv"}`)
	for len(attrPlain)%aes.BlockSize != 0 {
		attrPlain = append(attrPlain, 0)
	}
	blk, _ := aes.NewCipher(aesKey)
	attrCT := make([]byte, len(attrPlain))
	cipher.NewCBCEncrypter(blk, make([]byte, aes.BlockSize)).CryptBlocks(attrCT, attrPlain)
	atB64 := base64.RawURLEncoding.EncodeToString(attrCT)

	name, err := DecryptMegaAttributes(atB64, aesKey)
	if err != nil || name != "secret-file.mkv" {
		t.Fatalf("DecryptMegaAttributes: got %q err=%v", name, err)
	}

	// Encrypt stream with AES-128-CTR (nonce || 0*8) and verify DecryptMegaStream
	payload := []byte("mega decrypted payload bytes 1234567890")
	iv := make([]byte, 16)
	copy(iv[:8], nonce)
	enc := make([]byte, len(payload))
	cipher.NewCTR(blk, iv).XORKeyStream(enc, payload)

	decReader, err := DecryptMegaStream(bytes.NewReader(enc), aesKey, nonce)
	if err != nil {
		t.Fatalf("DecryptMegaStream: %v", err)
	}
	got, _ := io.ReadAll(decReader)
	if !bytes.Equal(got, payload) {
		t.Fatalf("CTR decrypt mismatch: got %q want %q", got, payload)
	}

	// End-to-end MegaResolver with httptest
	apiSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode([]map[string]any{
			{"s": 9999, "at": atB64, "g": "https://cdn.mega.test/dl/123"},
		})
	}))
	defer apiSrv.Close()

	mr := &MegaResolver{APIBase: apiSrv.URL}
	res, err := mr.Resolve(context.Background(), apiSrv.Client(), "https://mega.nz/file/AbCdEf12#"+keyB64, nil)
	if err != nil {
		t.Fatalf("MegaResolver.Resolve: %v", err)
	}
	if len(res.Files) != 1 || res.Files[0].Filename != "secret-file.mkv" || res.Files[0].MegaKeyHex == "" {
		t.Fatalf("unexpected Mega resolve result: %+v", res)
	}
}

func TestBuiltInHosters_GDriveDropboxGitHubPixeldrain(t *testing.T) {
	ctx := context.Background()
	svc := NewService()

	// 1. Google Drive confirm=t bypass
	gdRes, err := svc.Resolve(ctx, "https://drive.google.com/file/d/1AbCdEfGhIjKlMnOpQrSt/view?usp=sharing", false)
	if err != nil {
		t.Fatalf("GDrive Resolve: %v", err)
	}
	if !strings.Contains(gdRes.Files[0].URL, "confirm=t") || !strings.Contains(gdRes.Files[0].URL, "1AbCdEfGhIjKlMnOpQrSt") {
		t.Fatalf("unexpected GDrive URL: %s", gdRes.Files[0].URL)
	}

	// 2. Dropbox dl=0 -> dl=1
	dbRes, err := svc.Resolve(ctx, "https://www.dropbox.com/s/xyz/archive.zip?dl=0", false)
	if err != nil {
		t.Fatalf("Dropbox Resolve: %v", err)
	}
	if !strings.Contains(dbRes.Files[0].URL, "dl=1") {
		t.Fatalf("expected dl=1 in Dropbox URL, got %s", dbRes.Files[0].URL)
	}

	// 3. GitHub Releases API
	ghSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"tag_name": "v2.0.0",
			"assets": []map[string]any{
				{"name": "gdl-linux-amd64.tar.gz", "size": 5000, "browser_download_url": "https://github.com/divyam234/gdl/releases/download/v2.0.0/gdl-linux-amd64.tar.gz"},
			},
		})
	}))
	defer ghSrv.Close()
	ghr := &GitHubReleasesResolver{APIBase: ghSrv.URL}
	ghRes, err := ghr.Resolve(ctx, ghSrv.Client(), "https://github.com/divyam234/gdl/releases/tag/v2.0.0", nil)
	if err != nil || len(ghRes.Files) != 1 || ghRes.Files[0].Filename != "gdl-linux-amd64.tar.gz" {
		t.Fatalf("unexpected GitHub release result: %+v err=%v", ghRes, err)
	}

	// 4. Pixeldrain
	pdSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"name": "clip.mp4", "size": 12345})
	}))
	defer pdSrv.Close()
	pdr := &PixeldrainResolver{APIBase: pdSrv.URL}
	pdRes, err := pdr.Resolve(ctx, pdSrv.Client(), "https://pixeldrain.com/u/XyZ123", nil)
	if err != nil || pdRes.Files[0].Filename != "clip.mp4" || pdRes.Files[0].Size != 12345 {
		t.Fatalf("unexpected Pixeldrain result: %+v err=%v", pdRes, err)
	}
}

func TestDebridAndAccountManager(t *testing.T) {
	mockSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasPrefix(r.URL.Path, "/rd/user"):
			_ = json.NewEncoder(w).Encode(map[string]any{"username": "rduser", "type": "premium", "expiration": "2027-01-01"})
		case strings.HasPrefix(r.URL.Path, "/rd/unrestrict/link"):
			_ = json.NewEncoder(w).Encode(map[string]any{"filename": "movie.mkv", "filesize": 1048576, "download": "https://rd.cdn/movie.mkv"})
		case strings.HasPrefix(r.URL.Path, "/ad/user"):
			_ = json.NewEncoder(w).Encode(map[string]any{"status": "success", "data": map[string]any{"user": map[string]any{"username": "aduser", "isPremium": true}}})
		case strings.HasPrefix(r.URL.Path, "/ad/link/unlock"):
			_ = json.NewEncoder(w).Encode(map[string]any{"status": "success", "data": map[string]any{"link": "https://ad.cdn/file.zip", "filename": "file.zip", "filesize": 2048}})
		case strings.HasPrefix(r.URL.Path, "/tb/user/me"):
			_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "data": map[string]any{"email": "tb@test.dev", "plan": 2}})
		case strings.HasPrefix(r.URL.Path, "/pm/account/info"):
			_ = json.NewEncoder(w).Encode(map[string]any{"status": "success", "customer_id": "12345", "limit_used": 0.25})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer mockSrv.Close()

	svc := NewService()
	svc.Endpoints = DebridEndpoints{
		RealDebrid: mockSrv.URL + "/rd",
		AllDebrid:  mockSrv.URL + "/ad",
		TorBox:     mockSrv.URL + "/tb",
		Premiumize: mockSrv.URL + "/pm",
	}

	saved, err := svc.Accounts.Save(Account{Provider: "realdebrid", Label: "My RD", APIKey: "secret-rd-key", Enabled: true})
	if err != nil {
		t.Fatalf("Save account: %v", err)
	}
	if saved.APIKey != MaskedSecret {
		t.Fatalf("expected masked APIKey in Save response, got %q", saved.APIKey)
	}

	verified, err := svc.VerifyAccount(context.Background(), saved.ID)
	if err != nil || verified.Status != "valid" || !strings.Contains(verified.QuotaInfo, "rduser") {
		t.Fatalf("VerifyAccount RD: got %+v err=%v", verified, err)
	}

	// Resolve arbitrary hoster via Real-Debrid
	res, err := svc.Resolve(context.Background(), "https://rapidgator.net/file/12345/movie.mkv", true)
	if err != nil || !res.ViaDebrid || res.Files[0].URL != "https://rd.cdn/movie.mkv" {
		t.Fatalf("unexpected Debrid resolve: %+v err=%v", res, err)
	}

	// Verify AllDebrid, TorBox, Premiumize verifiers directly
	for _, prov := range []string{"alldebrid", "torbox", "premiumize"} {
		a, _ := svc.Accounts.Save(Account{Provider: prov, APIKey: "tok", Enabled: true})
		v, verr := svc.VerifyAccount(context.Background(), a.ID)
		if verr != nil || v.Status != "valid" {
			t.Fatalf("VerifyAccount %s failed: %+v err=%v", prov, v, verr)
		}
	}

	// Persistence round-trip
	opts := svc.Accounts.SaveToOptions()
	am2 := NewAccountManager()
	am2.LoadFromOptions(opts)
	if len(am2.List()) != 4 {
		t.Fatalf("expected 4 reloaded accounts, got %d", len(am2.List()))
	}
}
