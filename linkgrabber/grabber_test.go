package linkgrabber

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/divyam234/gdl/packagizer"
)

func TestGrabber_ProbeRedirectDedupFilterAndPackagizer(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/redirect":
			http.Redirect(w, r, "/files/archive-v1.zip", http.StatusFound)
		case "/files/archive-v1.zip":
			w.Header().Set("Content-Disposition", `attachment; filename="release-v1.zip"`)
			w.Header().Set("Content-Length", "4096")
			w.WriteHeader(http.StatusOK)
		case "/files/missing.bin":
			w.WriteHeader(http.StatusNotFound)
		case "/files/ignore.tmp":
			w.Header().Set("Content-Length", "1024")
			w.WriteHeader(http.StatusOK)
		case "/raw-links.txt":
			w.Header().Set("Content-Type", "text/plain")
			_, _ = fmt.Fprintf(w, "http://%s/files/archive-v1.zip\nhttp://%s/files/missing.bin\n", r.Host, r.Host)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	pkg := packagizer.NewService()
	_, _ = pkg.Save(packagizer.Rule{
		Name:            "Zip Rule",
		Enabled:         true,
		Priority:        10,
		FilenamePattern: `\.zip$`,
		SetCategory:     "Compressed",
		SetPackageName:  "Releases",
	})

	svc := NewService(pkg)
	items, err := svc.Grab(context.Background(), []string{
		srv.URL + "/redirect",
		srv.URL + "/files/missing.bin",
		srv.URL + "/files/ignore.tmp",
		srv.URL + "/redirect", // duplicate
	}, GrabOptions{
		ExcludeExtensions: []string{"tmp"},
	})
	if err != nil {
		t.Fatalf("Grab: %v", err)
	}
	if len(items) != 2 {
		t.Fatalf("expected 2 items (1 online zip + 1 offline bin; tmp excluded & dup removed), got %d: %+v", len(items), items)
	}

	var zipItem, missingItem *GrabbedItem
	for i := range items {
		if items[i].Filename == "release-v1.zip" {
			zipItem = &items[i]
		} else {
			missingItem = &items[i]
		}
	}
	if zipItem == nil || zipItem.Online != StatusOnline || zipItem.Size != 4096 || zipItem.Category != "Compressed" || zipItem.PackageName != "Releases" {
		t.Fatalf("unexpected zipItem: %+v", zipItem)
	}
	if missingItem == nil || missingItem.Online != StatusOffline || missingItem.Selected {
		t.Fatalf("expected missingItem to be offline & deselected, got %+v", missingItem)
	}

	// Confirm takes only selected items.
	taken := svc.TakeForConfirm(nil)
	if len(taken) != 1 || taken[0].ID != zipItem.ID {
		t.Fatalf("expected TakeForConfirm to return only selected online item, got %+v", taken)
	}
	if len(svc.List()) != 1 {
		t.Fatalf("expected 1 remaining unselected item, got %d", len(svc.List()))
	}

	// Pastebin / raw-links.txt expansion
	svc.Clear()
	expanded, err := svc.Grab(context.Background(), []string{srv.URL + "/raw-links.txt"}, GrabOptions{})
	if err != nil {
		t.Fatalf("Grab raw-links: %v", err)
	}
	if len(expanded) != 2 {
		t.Fatalf("expected 2 expanded URLs from raw-links.txt, got %d", len(expanded))
	}
}

func TestContainers_ClickNLoadAndRSDFAndDLC(t *testing.T) {
	// 1. Click'n'Load v2 (AES-128-CBC with IV=Key)
	keyHex := "0123456789abcdef0123456789abcdef"
	key, _ := hex.DecodeString(keyHex)
	plain := []byte("https://example.com/a.zip\r\nhttps://example.com/b.zip")
	padLen := aes.BlockSize - (len(plain) % aes.BlockSize)
	padded := append(append([]byte(nil), plain...), make([]byte, padLen)...)
	for i := len(plain); i < len(padded); i++ {
		padded[i] = byte(padLen)
	}
	block, _ := aes.NewCipher(key)
	ct := make([]byte, len(padded))
	cipher.NewCBCEncrypter(block, key).CryptBlocks(ct, padded)

	urls, err := ParseClickNLoad(base64.StdEncoding.EncodeToString(ct), fmt.Sprintf("function f(){ return '%s';}", keyHex))
	if err != nil {
		t.Fatalf("ParseClickNLoad: %v", err)
	}
	if len(urls) != 2 || urls[0] != "https://example.com/a.zip" || urls[1] != "https://example.com/b.zip" {
		t.Fatalf("unexpected Click'n'Load URLs: %v", urls)
	}

	// 2. RSDF round-trip
	rsdfKey, _ := hex.DecodeString(rsdfKeyHex)
	rsdfIV, _ := hex.DecodeString(rsdfIVHex)
	rsdfBlock, _ := aes.NewCipher(rsdfKey)
	rsdfPlain := []byte(base64.StdEncoding.EncodeToString([]byte("CCF: https://example.com/rsdf1.iso")) + "\n")
	rsdfEnc := make([]byte, len(rsdfPlain))
	cipher.NewCFBEncrypter(rsdfBlock, rsdfIV).XORKeyStream(rsdfEnc, rsdfPlain)
	res, err := DecodeContainer([]byte(hex.EncodeToString(rsdfEnc)), "rsdf")
	if err != nil {
		t.Fatalf("DecodeRSDF: %v", err)
	}
	if len(res.URLs) != 1 || res.URLs[0] != "https://example.com/rsdf1.iso" {
		t.Fatalf("unexpected RSDF result: %+v", res)
	}

	// 3. DLC XML
	dlcXML := `<dlc><content><package name="TestPkg"><file><url>https://example.com/dlc1.mkv</url></file></package></content></dlc>`
	resDLC, err := DecodeContainer([]byte(dlcXML), "dlc")
	if err != nil {
		t.Fatalf("DecodeDLC: %v", err)
	}
	if resDLC.PackageName != "TestPkg" || len(resDLC.URLs) != 1 || resDLC.URLs[0] != "https://example.com/dlc1.mkv" {
		t.Fatalf("unexpected DLC result: %+v", resDLC)
	}
}

func buildEncryptedTestDLC(t *testing.T, xmlBody string, dataKey, dataIV []byte) (dlcPayload string, dlcKeySuffix string) {
	t.Helper()
	b64XML := []byte(base64.StdEncoding.EncodeToString([]byte(xmlBody)))
	rem := len(b64XML) % aes.BlockSize
	if rem != 0 {
		b64XML = append(b64XML, make([]byte, aes.BlockSize-rem)...)
	}
	block, err := aes.NewCipher(dataKey)
	if err != nil {
		t.Fatalf("aes.NewCipher: %v", err)
	}
	enc := make([]byte, len(b64XML))
	cipher.NewCBCEncrypter(block, dataIV).CryptBlocks(enc, b64XML)
	dlcKeySuffix = strings.Repeat("K", dlcKeySuffixLen)
	return base64.StdEncoding.EncodeToString(enc) + dlcKeySuffix, dlcKeySuffix
}

func encryptTestRC(t *testing.T, rawRC, appKey, appIV []byte) string {
	t.Helper()
	block, err := aes.NewCipher(appKey)
	if err != nil {
		t.Fatalf("aes.NewCipher(appKey): %v", err)
	}
	ct := make([]byte, len(rawRC))
	cipher.NewCBCEncrypter(block, appIV).CryptBlocks(ct, rawRC)
	return base64.StdEncoding.EncodeToString(ct)
}

func TestDecodeDLC_RemoteJDDlcryptAndFallback(t *testing.T) {
	appKey := []byte(defaultDLCAppKey)
	appIV := []byte(defaultDLCAppIV)

	// Base64-obfuscated package name and URLs (standard real-world DLC XML format)
	pkgB64 := base64.StdEncoding.EncodeToString([]byte("RemoteDLC Release"))
	u1B64 := base64.StdEncoding.EncodeToString([]byte("https://files.example.com/archive.part1.rar"))
	u2B64 := base64.StdEncoding.EncodeToString([]byte("https://files.example.com/archive.part2.rar"))
	dlcXML := fmt.Sprintf(`<dlc><content><package name="%s"><file><url>%s</url></file><file><url>%s</url></file></package></content></dlc>`, pkgB64, u1B64, u2B64)

	// 1. 16-byte key (IV = key) via JD dlcrypt service
	key16 := []byte("0123456789abcdef")
	dlc16, suffix16 := buildEncryptedTestDLC(t, dlcXML, key16, key16)
	rc16 := encryptTestRC(t, key16, appKey, appIV)

	jdSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("srcType") != "dlc" || r.URL.Query().Get("destType") != "pylo" {
			http.Error(w, "bad params", http.StatusBadRequest)
			return
		}
		if r.URL.Query().Get("data") != suffix16 {
			http.Error(w, "unexpected dlcKey", http.StatusBadRequest)
			return
		}
		_, _ = fmt.Fprintf(w, "<rc>%s</rc>", rc16)
	}))
	defer jdSrv.Close()

	cfg := DefaultDLCDecryptConfig()
	cfg.JDServiceURL = jdSrv.URL
	cfg.DcryptURL = ""
	res, err := DecodeDLCContext(context.Background(), []byte(dlc16), &cfg)
	if err != nil {
		t.Fatalf("DecodeDLCContext (16-byte JD): %v", err)
	}
	if res.PackageName != "RemoteDLC Release" || len(res.URLs) != 2 ||
		res.URLs[0] != "https://files.example.com/archive.part1.rar" ||
		res.URLs[1] != "https://files.example.com/archive.part2.rar" {
		t.Fatalf("unexpected 16-byte JD result: %+v", res)
	}

	// 2. 32-byte (key || iv) variant via JD dlcrypt service
	key32 := []byte("fedcba9876543210")
	iv32 := []byte("1122334455667788")
	dlc32, _ := buildEncryptedTestDLC(t, dlcXML, key32, iv32)
	rc32 := encryptTestRC(t, append(append([]byte(nil), key32...), iv32...), appKey, appIV)

	jdSrv32 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = fmt.Fprintf(w, `{"rc":"%s"}`, rc32)
	}))
	defer jdSrv32.Close()

	cfg32 := DefaultDLCDecryptConfig()
	cfg32.JDServiceURL = jdSrv32.URL
	cfg32.DcryptURL = ""
	res32, err := DecodeContainerContext(context.Background(), []byte(dlc32), "dlc", &cfg32)
	if err != nil {
		t.Fatalf("DecodeContainerContext (32-byte JD): %v", err)
	}
	if len(res32.URLs) != 2 || res32.PackageName != "RemoteDLC Release" {
		t.Fatalf("unexpected 32-byte JD result: %+v", res32)
	}

	// 3. Fallback to dcrypt.it when JD service fails
	failSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "rate limited", http.StatusTooManyRequests)
	}))
	defer failSrv.Close()

	dcryptSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if err := r.ParseForm(); err != nil || strings.TrimSpace(r.FormValue("content")) != dlc16 {
			http.Error(w, "missing content", http.StatusBadRequest)
			return
		}
		_, _ = fmt.Fprint(w, `<textarea>{"success":{"links":["https://fallback.example.com/file1.zip","https://fallback.example.com/file2.zip"]}}</textarea>`)
	}))
	defer dcryptSrv.Close()

	cfgFB := DefaultDLCDecryptConfig()
	cfgFB.JDServiceURL = failSrv.URL
	cfgFB.DcryptURL = dcryptSrv.URL
	resFB, err := DecodeDLCContext(context.Background(), []byte(dlc16), &cfgFB)
	if err != nil {
		t.Fatalf("DecodeDLCContext (dcrypt.it fallback): %v", err)
	}
	if len(resFB.URLs) != 2 || resFB.URLs[0] != "https://fallback.example.com/file1.zip" {
		t.Fatalf("unexpected dcrypt.it fallback result: %+v", resFB)
	}
}
