package server

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"s8-panel/internal/config"
)

func TestServerEndpointsAndLANFilter(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "s8-gateway.json")
	metaPath := filepath.Join(dir, "s8-meta.json")
	initial := `{
  "outbounds": [
    {"type": "vless", "tag": "NTT-VLESS", "server": "1.1.1.1", "server_port": 443, "uuid": "11111111-1111-1111-1111-111111111111"},
    {"type": "direct", "tag": "direct"}
  ],
  "route": {
    "rules": [
      {"source_ip_cidr": ["192.168.42.10/32"], "action": "route", "outbound": "NTT-VLESS"}
    ],
    "final": "NTT-VLESS"
  }
}`
	if err := os.WriteFile(cfgPath, []byte(initial), 0600); err != nil {
		t.Fatal(err)
	}
	srv := &Server{
		Mgr: &config.Manager{ConfigPath: cfgPath, MetaPath: metaPath},
	}
	h := srv.Handler()

	// Blocked from external IP
	reqExt := httptest.NewRequest(http.MethodGet, "/api/status", nil)
	reqExt.RemoteAddr = "8.8.8.8:12345"
	rrExt := httptest.NewRecorder()
	h.ServeHTTP(rrExt, reqExt)
	if rrExt.Code != http.StatusForbidden {
		t.Fatalf("expected 403 from external IP, got %d", rrExt.Code)
	}

	// Allowed from 192.168.42.10 and import a new node
	body := `{"links":"hysteria2://pw@2.2.2.2:443?sni=www.bing.com&insecure=1#Hy2-Test","apply":true}`
	reqImp := httptest.NewRequest(http.MethodPost, "/api/nodes/import", bytes.NewBufferString(body))
	reqImp.RemoteAddr = "192.168.42.10:50000"
	rrImp := httptest.NewRecorder()
	h.ServeHTTP(rrImp, reqImp)
	if rrImp.Code != http.StatusOK {
		t.Fatalf("expected 200 on import, got %d: %s", rrImp.Code, rrImp.Body.String())
	}

	// Assign 192.168.42.252 -> Hy2-Test
	reqAssign := httptest.NewRequest(http.MethodPost, "/api/devices/assign", bytes.NewBufferString(`{"ip":"192.168.42.252","outbound":"Hy2-Test"}`))
	reqAssign.RemoteAddr = "192.168.42.252:50001"
	rrAssign := httptest.NewRecorder()
	h.ServeHTTP(rrAssign, reqAssign)
	if rrAssign.Code != http.StatusOK {
		t.Fatalf("expected 200 on assign, got %d: %s", rrAssign.Code, rrAssign.Body.String())
	}

	reqStatus := httptest.NewRequest(http.MethodGet, "/api/status", nil)
	reqStatus.RemoteAddr = "192.168.42.252:50002"
	rrStatus := httptest.NewRecorder()
	h.ServeHTTP(rrStatus, reqStatus)
	var st map[string]any
	if err := json.Unmarshal(rrStatus.Body.Bytes(), &st); err != nil {
		t.Fatal(err)
	}
	if int(st["node_count"].(float64)) != 3 || int(st["rule_count"].(float64)) != 2 {
		t.Fatalf("unexpected status: %v", st)
	}

	reqLocal := httptest.NewRequest(http.MethodPost, "/api/local/assign", bytes.NewBufferString(`{"outbound":"Hy2-Test"}`))
	reqLocal.RemoteAddr = "127.0.0.1:50003"
	rrLocal := httptest.NewRecorder()
	h.ServeHTTP(rrLocal, reqLocal)
	if rrLocal.Code != http.StatusOK {
		t.Fatalf("expected 200 on local assign, got %d: %s", rrLocal.Code, rrLocal.Body.String())
	}
	if ob, err := srv.Mgr.GetLocalOutbound(); err != nil || ob != "Hy2-Test" {
		t.Fatalf("expected local outbound Hy2-Test, got %q err=%v", ob, err)
	}

	reqHotspot := httptest.NewRequest(http.MethodPost, "/api/hotspot/assign", bytes.NewBufferString(`{"outbound":"NTT-VLESS"}`))
	reqHotspot.RemoteAddr = "192.168.42.252:50003"
	rrHotspot := httptest.NewRecorder()
	h.ServeHTTP(rrHotspot, reqHotspot)
	if rrHotspot.Code != http.StatusOK {
		t.Fatalf("expected 200 on hotspot assign, got %d: %s", rrHotspot.Code, rrHotspot.Body.String())
	}
	if ob, err := srv.Mgr.GetHotspotOutbound(); err != nil || ob != "NTT-VLESS" {
		t.Fatalf("expected hotspot outbound NTT-VLESS, got %q err=%v", ob, err)
	}
	reqSt2 := httptest.NewRequest(http.MethodGet, "/api/status", nil)
	reqSt2.RemoteAddr = "192.168.42.252:50011"
	rrSt2 := httptest.NewRecorder()
	h.ServeHTTP(rrSt2, reqSt2)
	var st2 map[string]any
	if err := json.Unmarshal(rrSt2.Body.Bytes(), &st2); err != nil {
		t.Fatal(err)
	}
	if st2["hotspot_outbound"] != "NTT-VLESS" {
		t.Fatalf("expected status hotspot_outbound NTT-VLESS, got %v", st2["hotspot_outbound"])
	}

	reqCell := httptest.NewRequest(http.MethodPost, "/api/cellular/config", bytes.NewBufferString(`{"enabled":true,"lock_host_to_wifi":true,"iface":"rmnet_data0"}`))
	reqCell.RemoteAddr = "192.168.42.252:50012"
	rrCell := httptest.NewRecorder()
	h.ServeHTTP(rrCell, reqCell)
	if rrCell.Code != http.StatusOK {
		t.Fatalf("expected 200 on cellular config enable, got %d: %s", rrCell.Code, rrCell.Body.String())
	}
	if !srv.Mgr.GetCellularConfig().Enabled || !srv.Mgr.GetCellularConfig().LockHostToWiFi {
		t.Fatalf("expected cellular config enabled+locked, got %+v", srv.Mgr.GetCellularConfig())
	}
	reqCellOff := httptest.NewRequest(http.MethodPost, "/api/cellular/config", bytes.NewBufferString(`{"enabled":false,"lock_host_to_wifi":true}`))
	reqCellOff.RemoteAddr = "192.168.42.252:50013"
	rrCellOff := httptest.NewRecorder()
	h.ServeHTTP(rrCellOff, reqCellOff)
	if rrCellOff.Code != http.StatusOK {
		t.Fatalf("expected 200 on cellular config disable, got %d: %s", rrCellOff.Code, rrCellOff.Body.String())
	}

	reqPort := httptest.NewRequest(http.MethodPost, "/api/nodes/port", bytes.NewBufferString(`{"tag":"Hy2-Test","port":20005}`))
	reqPort.RemoteAddr = "192.168.42.252:50004"
	rrPort := httptest.NewRecorder()
	h.ServeHTTP(rrPort, reqPort)
	if rrPort.Code != http.StatusOK {
		t.Fatalf("expected 200 on node port, got %d: %s", rrPort.Code, rrPort.Body.String())
	}
	if p := srv.Mgr.LoadMeta().Ports["Hy2-Test"]; p != 20005 {
		t.Fatalf("expected port 20005, got %d", p)
	}

	// Assign direct mixed port (for BitBrowser direct bypass of host transparent proxy)
	reqDirectPort := httptest.NewRequest(http.MethodPost, "/api/nodes/port", bytes.NewBufferString(`{"tag":"direct","port":20020}`))
	reqDirectPort.RemoteAddr = "192.168.42.252:50005"
	rrDirectPort := httptest.NewRecorder()
	h.ServeHTTP(rrDirectPort, reqDirectPort)
	if rrDirectPort.Code != http.StatusOK {
		t.Fatalf("expected 200 on direct port, got %d: %s", rrDirectPort.Code, rrDirectPort.Body.String())
	}
	if p := srv.Mgr.LoadMeta().Ports["direct"]; p != 20020 {
		t.Fatalf("expected direct port 20020, got %d", p)
	}

	// Create custom proxy group and assign device to it
	reqGrpSave := httptest.NewRequest(http.MethodPost, "/api/groups/save", bytes.NewBufferString(`{"tag":"代理组A","members":["Hy2-Test","NTT-VLESS"],"strategy":"stable","interval_sec":60}`))
	reqGrpSave.RemoteAddr = "192.168.42.252:50006"
	rrGrpSave := httptest.NewRecorder()
	h.ServeHTTP(rrGrpSave, reqGrpSave)
	if rrGrpSave.Code != http.StatusOK {
		t.Fatalf("expected 200 on group save, got %d: %s", rrGrpSave.Code, rrGrpSave.Body.String())
	}
	reqGrpList := httptest.NewRequest(http.MethodGet, "/api/groups", nil)
	reqGrpList.RemoteAddr = "192.168.42.252:50007"
	rrGrpList := httptest.NewRecorder()
	h.ServeHTTP(rrGrpList, reqGrpList)
	if rrGrpList.Code != http.StatusOK || !bytes.Contains(rrGrpList.Body.Bytes(), []byte("代理组A")) {
		t.Fatalf("expected group list to contain 代理组A, got %d: %s", rrGrpList.Code, rrGrpList.Body.String())
	}
	reqGrpSel := httptest.NewRequest(http.MethodPost, "/api/groups/select", bytes.NewBufferString(`{"tag":"代理组A","member":"NTT-VLESS"}`))
	reqGrpSel.RemoteAddr = "192.168.42.252:50008"
	rrGrpSel := httptest.NewRecorder()
	h.ServeHTTP(rrGrpSel, reqGrpSel)
	if rrGrpSel.Code != http.StatusOK {
		t.Fatalf("expected 200 on group select, got %d: %s", rrGrpSel.Code, rrGrpSel.Body.String())
	}
	if cur := srv.Mgr.LoadMeta().Groups[0].Current; cur != "NTT-VLESS" {
		t.Fatalf("expected group current NTT-VLESS, got %q", cur)
	}

	// Verify embedded bilingual assets (index.html + i18n.js)
	reqIdx := httptest.NewRequest(http.MethodGet, "/", nil)
	reqIdx.RemoteAddr = "192.168.42.252:50009"
	rrIdx := httptest.NewRecorder()
	h.ServeHTTP(rrIdx, reqIdx)
	if rrIdx.Code != http.StatusOK || !bytes.Contains(rrIdx.Body.Bytes(), []byte(`src="/i18n.js"`)) || !bytes.Contains(rrIdx.Body.Bytes(), []byte(`id="langSwitch"`)) {
		t.Fatalf("expected index.html to expose langSwitch and /i18n.js, got %d", rrIdx.Code)
	}
	reqI18n := httptest.NewRequest(http.MethodGet, "/i18n.js", nil)
	reqI18n.RemoteAddr = "192.168.42.252:50010"
	rrI18n := httptest.NewRecorder()
	h.ServeHTTP(rrI18n, reqI18n)
	if rrI18n.Code != http.StatusOK || !bytes.Contains(rrI18n.Body.Bytes(), []byte("s8_panel_lang")) {
		t.Fatalf("expected 200 on /i18n.js, got %d", rrI18n.Code)
	}
}

func TestLoggingToggleEndpoint(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "s8-gateway.json")
	controlPath := filepath.Join(dir, "s8-debug.conf")
	logPath := filepath.Join(dir, "s8-gateway.log")
	if err := os.WriteFile(cfgPath, []byte(`{"outbounds":[],"route":{"rules":[]}}`), 0600); err != nil {
		t.Fatal(err)
	}
	srv := &Server{Mgr: &config.Manager{
		ConfigPath:     cfgPath,
		LogPath:        logPath,
		LogControlPath: controlPath,
	}}
	h := srv.Handler()
	remote := "192.168.42.10:50000"

	get := httptest.NewRequest(http.MethodGet, "/api/logging", nil)
	get.RemoteAddr = remote
	getRR := httptest.NewRecorder()
	h.ServeHTTP(getRR, get)
	if getRR.Code != http.StatusOK || !bytes.Contains(getRR.Body.Bytes(), []byte(`"enabled":false`)) {
		t.Fatalf("expected logging disabled by default, got %d: %s", getRR.Code, getRR.Body.String())
	}

	post := httptest.NewRequest(http.MethodPost, "/api/logging", bytes.NewBufferString(`{"enabled":true}`))
	post.RemoteAddr = remote
	postRR := httptest.NewRecorder()
	h.ServeHTTP(postRR, post)
	if postRR.Code != http.StatusOK || !bytes.Contains(postRR.Body.Bytes(), []byte(`"enabled":true`)) {
		t.Fatalf("expected logging enabled, got %d: %s", postRR.Code, postRR.Body.String())
	}
	control, err := os.ReadFile(controlPath)
	if err != nil || !bytes.Contains(control, []byte("ENABLED=1")) {
		t.Fatalf("expected persisted logging control, data=%q err=%v", control, err)
	}

	postOff := httptest.NewRequest(http.MethodPost, "/api/logging", bytes.NewBufferString(`{"enabled":false}`))
	postOff.RemoteAddr = remote
	postOffRR := httptest.NewRecorder()
	h.ServeHTTP(postOffRR, postOff)
	if postOffRR.Code != http.StatusOK || !bytes.Contains(postOffRR.Body.Bytes(), []byte(`"enabled":false`)) {
		t.Fatalf("expected logging disabled, got %d: %s", postOffRR.Code, postOffRR.Body.String())
	}
}
