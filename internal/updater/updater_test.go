package updater

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func TestCompareVersions(t *testing.T) {
	cases := []struct {
		a, b string
		want int
	}{
		{"v1.0.0", "v1.2.0", -1},
		{"v1.2.0", "v1.2.0", 0},
		{"v1.3.0", "v1.2.9", 1},
		{"dev", "v1.0.0", -1},
		{"v1.10.0", "v1.2.0", 1},
	}
	for _, tc := range cases {
		if got := CompareVersions(tc.a, tc.b); got != tc.want {
			t.Fatalf("CompareVersions(%q, %q) = %d, want %d", tc.a, tc.b, got, tc.want)
		}
	}
}

func TestVerifyELF64ARM64(t *testing.T) {
	dir := t.TempDir()
	good := make([]byte, 32)
	copy(good[0:4], []byte{0x7f, 'E', 'L', 'F'})
	good[4] = 2   // 64-bit
	good[5] = 1   // little-endian
	good[18] = 183 // EM_AARCH64
	goodPath := filepath.Join(dir, "good")
	_ = os.WriteFile(goodPath, good, 0755)
	if err := VerifyELF64ARM64(goodPath); err != nil {
		t.Fatalf("expected valid arm64 ELF, got %v", err)
	}

	badPath := filepath.Join(dir, "bad")
	_ = os.WriteFile(badPath, []byte("not an elf binary at all"), 0755)
	if err := VerifyELF64ARM64(badPath); err == nil {
		t.Fatalf("expected invalid ELF to fail")
	}
}

func TestCheckAndApplyPanelAndFull(t *testing.T) {
	panelPayload := []byte("fake-new-s8-panel-binary-v1.3.0")
	panelSum := sha256Hex(panelPayload)

	var zipBuf bytes.Buffer
	zw := zip.NewWriter(&zipBuf)
	addZipFile := func(name string, data []byte) {
		w, _ := zw.Create(name)
		_, _ = w.Write(data)
	}
	addZipFile("s8-panel", panelPayload)
	addZipFile("service.sh", []byte("#!/system/bin/sh\necho ok\n"))
	addZipFile("s8-gateway.json", []byte(`{"should":"never-overwrite"}`))
	_ = zw.Close()
	zipPayload := zipBuf.Bytes()
	zipSum := sha256Hex(zipPayload)

	sumsText := fmt.Sprintf("%s  s8-panel\n%s  android-usb-gateway-magisk-v1.3.0.zip\n", panelSum, zipSum)

	var srvURL string
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/shao-ye/android-usb-gateway/releases/latest":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"tag_name":     "v1.3.0",
				"published_at": "2026-12-06T12:00:00Z",
				"html_url":     "https://github.com/shao-ye/android-usb-gateway/releases/tag/v1.3.0",
				"body":         "In-panel self-update",
				"assets": []map[string]any{
					{"name": "s8-panel", "size": len(panelPayload), "browser_download_url": srvURL + "/dl/s8-panel"},
					{"name": "android-usb-gateway-magisk-v1.3.0.zip", "size": len(zipPayload), "browser_download_url": srvURL + "/dl/magisk.zip"},
					{"name": "SHA256SUMS.txt", "size": len(sumsText), "browser_download_url": srvURL + "/dl/SHA256SUMS.txt"},
				},
			})
		case "/dl/s8-panel":
			_, _ = w.Write(panelPayload)
		case "/dl/magisk.zip":
			_, _ = w.Write(zipPayload)
		case "/dl/SHA256SUMS.txt":
			_, _ = w.Write([]byte(sumsText))
		default:
			http.NotFound(w, r)
		}
	}))
	defer ts.Close()
	srvURL = ts.URL

	modDir := t.TempDir()
	rtBin := filepath.Join(t.TempDir(), "s8-panel")
	origCfg := []byte(`{"user":"kept"}`)
	_ = os.WriteFile(filepath.Join(modDir, "s8-gateway.json"), origCfg, 0600)
	_ = os.WriteFile(filepath.Join(modDir, "s8-panel"), []byte("old-panel"), 0755)

	eng := &Engine{
		CurrentVersion:  "v1.2.0",
		Repo:            DefaultRepo,
		ModuleDir:       modDir,
		RuntimePanelBin: rtBin,
		APIBase:         ts.URL,
		HTTPClient:      ts.Client(),
		SkipVerifyExec:  true,
		NoRestart:       true,
	}

	chk, err := eng.Check(context.Background())
	if err != nil {
		t.Fatalf("Check failed: %v", err)
	}
	if !chk.HasUpdate || chk.LatestVersion != "v1.3.0" || chk.PanelAsset == nil || chk.MagiskAsset == nil {
		t.Fatalf("unexpected CheckResult: %+v", chk)
	}

	// Test panel-only upgrade
	res, err := eng.Apply(context.Background(), "panel")
	if err != nil {
		t.Fatalf("Apply(panel) failed: %v", err)
	}
	if res.SHA256Verified != panelSum {
		t.Fatalf("unexpected sha: %s", res.SHA256Verified)
	}
	if got, _ := os.ReadFile(rtBin); !bytes.Equal(got, panelPayload) {
		t.Fatalf("runtime panel binary not updated")
	}

	// Test full upgrade preserves s8-gateway.json while updating service.sh
	resFull, err := eng.Apply(context.Background(), "full")
	if err != nil {
		t.Fatalf("Apply(full) failed: %v", err)
	}
	if resFull.SHA256Verified != zipSum {
		t.Fatalf("unexpected full sha: %s", resFull.SHA256Verified)
	}
	if got, _ := os.ReadFile(filepath.Join(modDir, "s8-gateway.json")); !bytes.Equal(got, origCfg) {
		t.Fatalf("s8-gateway.json was overwritten! got=%s", string(got))
	}
	if _, err := os.Stat(filepath.Join(modDir, "service.sh")); err != nil {
		t.Fatalf("service.sh was not extracted: %v", err)
	}
}

func sha256Hex(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}
