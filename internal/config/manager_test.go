package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"s8-panel/internal/uri"
)

func TestManagerCRUDAndRules(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "s8-gateway.json")
	metaPath := filepath.Join(dir, "s8-meta.json")
	initial := `{
	"log": {"level": "info"},
  "dns": {
    "servers": [
      {"type": "udp", "tag": "dns-direct", "server": "223.5.5.5"},
      {"type": "tcp", "tag": "dns-remote", "server": "8.8.8.8", "detour": "Node-A"}
    ],
    "final": "dns-remote",
    "strategy": "ipv4_only"
  },
  "outbounds": [
    {"type": "vless", "tag": "Node-A", "server": "1.2.3.4", "server_port": 443, "uuid": "11111111-1111-1111-1111-111111111111"},
    {"type": "direct", "tag": "direct"}
  ],
  "route": {
    "auto_detect_interface": true,
    "rules": [
      {"inbound": ["dns-in"], "action": "hijack-dns"},
      {"action": "sniff"},
      {"source_ip_cidr": ["192.168.42.10/32"], "action": "route", "outbound": "Node-A"}
    ],
    "final": "Node-A"
  }
}`
	if err := os.WriteFile(cfgPath, []byte(initial), 0600); err != nil {
		t.Fatal(err)
	}
	m := &Manager{ConfigPath: cfgPath, MetaPath: metaPath}

	err := m.UpsertOutbounds([]map[string]any{
		{"type": "hysteria2", "tag": "Node-B", "server": "5.6.7.8", "server_port": 443, "password": "pw"},
	}, false)
	if err != nil {
		t.Fatalf("UpsertOutbounds failed: %v", err)
	}
	if err := m.AssignDevice("192.168.42.252", "Node-B"); err != nil {
		t.Fatalf("AssignDevice failed: %v", err)
	}
	obs, rules, finalOb, err := m.ExtractSummary()
	if err != nil {
		t.Fatal(err)
	}
	if len(obs) != 3 || len(rules) != 2 || finalOb != "Node-A" {
		t.Fatalf("unexpected state: obs=%d rules=%v final=%s", len(obs), rules, finalOb)
	}
	if rules[0].SourceIPCIDR[0] != "192.168.42.252/32" || rules[0].Outbound != "Node-B" {
		t.Fatalf("unexpected top rule: %#v", rules[0])
	}
	if err := m.DeleteOutbound("Node-A"); err != nil {
		t.Fatalf("DeleteOutbound failed: %v", err)
	}
	_, rules, finalOb, _ = m.ExtractSummary()
	if finalOb != "Node-B" || rules[1].Outbound != "Node-B" {
		t.Fatalf("expected fallback to Node-B, got final=%s rules=%v", finalOb, rules)
	}
	rawCfg, err := m.LoadRaw()
	if err != nil {
		t.Fatal(err)
	}
	rawRules := rawCfg["route"].(map[string]any)["rules"].([]any)
	if len(rawRules) != 4 {
		t.Fatalf("expected 2 system rules + 2 source rules, got %d", len(rawRules))
	}
	srvs := rawCfg["dns"].(map[string]any)["servers"].([]any)
	if srvs[1].(map[string]any)["detour"] != "Node-B" {
		t.Fatalf("expected dns-remote detour updated to Node-B, got %v", srvs[1])
	}
}

func TestMultiPortAndXrayBridgeSync(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "s8-gateway.json")
	metaPath := filepath.Join(dir, "s8-meta.json")
	xrayCfgPath := filepath.Join(dir, "s8-xray.json")
	initial := `{
  "inbounds": [
    {"type": "tproxy", "tag": "s8-tproxy", "listen": "0.0.0.0", "listen_port": 12345},
    {"type": "direct", "tag": "dns-in", "listen": "0.0.0.0", "listen_port": 15353},
    {"type": "tproxy", "tag": "s8-local-tproxy", "listen": "0.0.0.0", "listen_port": 12346}
  ],
  "outbounds": [
    {"type": "direct", "tag": "direct"}
  ],
  "route": {
    "auto_detect_interface": true,
    "rules": [
      {"inbound": ["dns-in"], "action": "hijack-dns"},
      {"action": "sniff"},
      {"source_ip_cidr": ["192.168.42.252/32"], "action": "route", "outbound": "direct"},
      {"inbound": ["s8-local-tproxy"], "action": "route", "outbound": "direct"}
    ],
    "final": "direct"
  }
}`
	if err := os.WriteFile(cfgPath, []byte(initial), 0600); err != nil {
		t.Fatal(err)
	}
	m := &Manager{ConfigPath: cfgPath, MetaPath: metaPath, XrayConfigPath: xrayCfgPath}
	nodes, errs := uri.ParseLinksEx("vless://00000000-0000-4000-8000-000000000002@cdn1.example.com:443?security=tls&type=xhttp&host=rn.example.com&path=%2Fp#XH-1\nvless://00000000-0000-4000-8000-000000000002@cdn2.example.com:443?security=tls&type=xhttp&host=rn.example.com&path=%2Fp#XH-1")
	if len(errs) != 0 || len(nodes) != 2 {
		t.Fatalf("parse failed: %v", errs)
	}
	if err := m.UpsertNodesEx(nodes, []int{20003, 20001}, true, false); err != nil {
		t.Fatalf("UpsertNodesEx failed: %v", err)
	}
	rawCfg, _ := m.LoadRaw()
	inbs := rawCfg["inbounds"].([]any)
	if len(inbs) != 5 {
		t.Fatalf("expected 3 core + 2 mixed inbounds, got %d", len(inbs))
	}
	// Route order: mixed-* rules must precede source_ip_cidr
	rules := rawCfg["route"].(map[string]any)["rules"].([]any)
	if rules[2].(map[string]any)["inbound"].([]any)[0] != "mixed-20001" {
		t.Fatalf("expected mixed-20001 rule before source_ip_cidr, got %#v", rules)
	}
	xBytes, err := os.ReadFile(xrayCfgPath)
	if err != nil {
		t.Fatal(err)
	}
	var xCfg map[string]any
	if err := json.Unmarshal(xBytes, &xCfg); err != nil {
		t.Fatal(err)
	}
	if len(xCfg["inbounds"].([]any)) != 2 {
		t.Fatalf("expected 2 xray bridge inbounds, got %d", len(xCfg["inbounds"].([]any)))
	}
}

func TestDestinationIPCIDRRulesAndDeviceOrdering(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "s8-gateway.json")
	metaPath := filepath.Join(dir, "s8-meta.json")
	initial := `{
  "outbounds": [
    {"type": "vless", "tag": "Node-A", "server": "1.2.3.4", "server_port": 443, "uuid": "11111111-1111-1111-1111-111111111111"},
    {"type": "direct", "tag": "direct"}
  ],
  "route": {
    "rules": [
      {"inbound": ["dns-in"], "action": "hijack-dns"},
      {"action": "sniff"},
      {"ip_cidr": ["198.51.100.15/32"], "action": "route", "outbound": "direct"},
      {"source_ip_cidr": ["192.168.42.252/32"], "action": "route", "outbound": "Node-A"}
    ],
    "final": "Node-A"
  }
}`
	if err := os.WriteFile(cfgPath, []byte(initial), 0600); err != nil {
		t.Fatal(err)
	}
	m := &Manager{ConfigPath: cfgPath, MetaPath: metaPath}
	_, rules, finalOb, err := m.ExtractSummary()
	if err != nil {
		t.Fatal(err)
	}
	if len(rules) != 2 || len(rules[0].IPCIDR) != 1 || rules[0].IPCIDR[0] != "198.51.100.15/32" {
		t.Fatalf("expected ip_cidr rule extracted first, got %#v", rules)
	}
	// Adding a new device should insert after leading ip_cidr rule
	if err := m.AssignDevice("192.168.42.10", "Node-A"); err != nil {
		t.Fatal(err)
	}
	_, rules, _, err = m.ExtractSummary()
	if err != nil {
		t.Fatal(err)
	}
	if len(rules) != 3 || rules[0].IPCIDR[0] != "198.51.100.15/32" || rules[1].SourceIPCIDR[0] != "192.168.42.10/32" {
		t.Fatalf("unexpected ordering after AssignDevice: %#v", rules)
	}
	// SaveRules with normalized ip_cidr without /32
	if err := m.SaveRules([]RuleSpec{{IPCIDR: []string{"198.51.100.15"}, Outbound: "direct"}, {SourceIPCIDR: []string{"192.168.42.252/32"}, Outbound: "Node-A"}}, finalOb); err != nil {
		t.Fatal(err)
	}
	_, rules, _, _ = m.ExtractSummary()
	if len(rules) != 2 || rules[0].IPCIDR[0] != "198.51.100.15/32" {
		t.Fatalf("expected normalized ip_cidr rule, got %#v", rules)
	}
}

func TestDomainSuffixNormalizationAndDNSSync(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "s8-gateway.json")
	metaPath := filepath.Join(dir, "s8-meta.json")
	initial := `{
  "dns": {
    "servers": [
      {"type": "udp", "tag": "dns-direct", "server": "223.5.5.5"},
      {"type": "tcp", "tag": "dns-remote", "server": "8.8.8.8", "detour": "Node-A"}
    ],
    "final": "dns-remote"
  },
  "outbounds": [
    {"type": "vless", "tag": "Node-A", "server": "1.2.3.4", "server_port": 443, "uuid": "11111111-1111-1111-1111-111111111111"},
    {"type": "direct", "tag": "direct"}
  ],
  "route": {
    "rules": [
      {"inbound": ["dns-in"], "action": "hijack-dns"},
      {"action": "sniff"},
      {"source_ip_cidr": ["192.168.42.252/32"], "action": "route", "outbound": "Node-A"}
    ],
    "final": "Node-A"
  }
}`
	if err := os.WriteFile(cfgPath, []byte(initial), 0600); err != nil {
		t.Fatal(err)
	}
	m := &Manager{ConfigPath: cfgPath, MetaPath: metaPath}
	if err := m.SaveRules([]RuleSpec{
		{DomainSuffix: []string{"*.yun.139.com"}, Outbound: "direct"},
		{SourceIPCIDR: []string{"192.168.42.252/32"}, Outbound: "Node-A"},
	}, "Node-A"); err != nil {
		t.Fatal(err)
	}
	_, rules, _, err := m.ExtractSummary()
	if err != nil {
		t.Fatal(err)
	}
	if len(rules) != 2 || len(rules[0].DomainSuffix) != 1 || rules[0].DomainSuffix[0] != "yun.139.com" {
		t.Fatalf("expected normalized yun.139.com rule, got %#v", rules)
	}
	rawCfg, _ := m.LoadRaw()
	dnsRules := rawCfg["dns"].(map[string]any)["rules"].([]any)
	if len(dnsRules) != 1 || dnsRules[0].(map[string]any)["server"] != "dns-direct" {
		t.Fatalf("expected dns-direct rule synced, got %#v", dnsRules)
	}
}

func TestRuleEnableDisableToggle(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "s8-gateway.json")
	metaPath := filepath.Join(dir, "s8-meta.json")
	initial := `{
  "dns": {
    "servers": [
      {"type": "udp", "tag": "dns-direct", "server": "223.5.5.5"},
      {"type": "tcp", "tag": "dns-remote", "server": "8.8.8.8", "detour": "Node-A"}
    ],
    "final": "dns-remote"
  },
  "outbounds": [
    {"type": "vless", "tag": "Node-A", "server": "1.2.3.4", "server_port": 443, "uuid": "11111111-1111-1111-1111-111111111111"},
    {"type": "direct", "tag": "direct"}
  ],
  "route": {
    "rules": [
      {"inbound": ["dns-in"], "action": "hijack-dns"},
      {"action": "sniff"},
      {"domain_suffix": ["yun.139.com"], "action": "route", "outbound": "direct"},
      {"source_ip_cidr": ["192.168.42.252/32"], "action": "route", "outbound": "Node-A"}
    ],
    "final": "Node-A"
  }
}`
	if err := os.WriteFile(cfgPath, []byte(initial), 0600); err != nil {
		t.Fatal(err)
	}
	m := &Manager{ConfigPath: cfgPath, MetaPath: metaPath}
	// Disable the domain rule while keeping the source IP rule enabled (and preserve note)
	if err := m.SaveRules([]RuleSpec{
		{DomainSuffix: []string{"yun.139.com"}, Outbound: "direct", Enabled: boolPtr(false), Note: "中国移动云盘"},
		{SourceIPCIDR: []string{"192.168.42.252/32"}, Outbound: "Node-A", Enabled: boolPtr(true), Note: "Windows宿主机"},
	}, "Node-A"); err != nil {
		t.Fatal(err)
	}
	_, rules, _, err := m.ExtractSummary()
	if err != nil {
		t.Fatal(err)
	}
	if len(rules) != 2 || rules[0].IsEnabled() || !rules[1].IsEnabled() || rules[0].Note != "中国移动云盘" || rules[1].Note != "Windows宿主机" {
		t.Fatalf("expected 1 disabled + 1 enabled rule with notes preserved, got %#v", rules)
	}
	rawCfg, _ := m.LoadRaw()
	rawRules := rawCfg["route"].(map[string]any)["rules"].([]any)
	if len(rawRules) != 3 {
		t.Fatalf("expected only 2 system + 1 active rule in sing-box config, got %d", len(rawRules))
	}
	if _, hasDNSRules := rawCfg["dns"].(map[string]any)["rules"]; hasDNSRules {
		t.Fatalf("expected dns.rules removed when direct domain rule disabled")
	}
	// Re-enable the domain rule
	if err := m.SaveRules([]RuleSpec{
		{DomainSuffix: []string{"yun.139.com"}, Outbound: "direct", Enabled: boolPtr(true)},
		{SourceIPCIDR: []string{"192.168.42.252/32"}, Outbound: "Node-A", Enabled: boolPtr(true)},
	}, "Node-A"); err != nil {
		t.Fatal(err)
	}
	rawCfg, _ = m.LoadRaw()
	if len(rawCfg["dns"].(map[string]any)["rules"].([]any)) != 1 {
		t.Fatalf("expected dns.rules restored on re-enable")
	}
}

func TestProxyGroupsSyncAndDeleteFallback(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "s8-gateway.json")
	metaPath := filepath.Join(dir, "s8-meta.json")
	initial := `{
  "outbounds": [
    {"type": "vless", "tag": "Node-1", "server": "1.1.1.1", "server_port": 443, "uuid": "11111111-1111-1111-1111-111111111111"},
    {"type": "vless", "tag": "Node-2", "server": "2.2.2.2", "server_port": 443, "uuid": "11111111-1111-1111-1111-111111111111"},
    {"type": "direct", "tag": "direct"}
  ],
  "route": {
    "rules": [{"source_ip_cidr": ["192.168.42.252/32"], "action": "route", "outbound": "Node-1"}],
    "final": "Node-1"
  }
}`
	if err := os.WriteFile(cfgPath, []byte(initial), 0600); err != nil {
		t.Fatal(err)
	}
	m := &Manager{ConfigPath: cfgPath, MetaPath: metaPath}
	if err := m.SaveGroup(ProxyGroupSpec{Tag: "代理组A", Members: []string{"Node-1", "Node-2"}}, ""); err != nil {
		t.Fatal(err)
	}
	if err := m.AssignDevice("192.168.42.252", "代理组A"); err != nil {
		t.Fatal(err)
	}
	// Deleting Node-1 should remove it from 代理组A and update Current to Node-2
	if err := m.DeleteOutbound("Node-1"); err != nil {
		t.Fatal(err)
	}
	ms := m.LoadMeta()
	if len(ms.Groups) != 1 || len(ms.Groups[0].Members) != 1 || ms.Groups[0].Current != "Node-2" {
		t.Fatalf("unexpected group after DeleteOutbound: %#v", ms.Groups)
	}
	// Deleting 代理组A should remove its selector outbound and fall back host rule
	if err := m.DeleteGroup("代理组A"); err != nil {
		t.Fatal(err)
	}
	_, rules, _, _ := m.ExtractSummary()
	if rules[0].Outbound != "Node-2" {
		t.Fatalf("expected device fallback to Node-2 after DeleteGroup, got %#v", rules[0])
	}
}

func TestSaveTestResultPersistence(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "s8-gateway.json")
	metaPath := filepath.Join(dir, "s8-meta.json")
	initial := `{
  "outbounds": [
    {"type": "vless", "tag": "Node-1", "server": "1.1.1.1", "server_port": 443, "uuid": "11111111-1111-1111-1111-111111111111"},
    {"type": "direct", "tag": "direct"}
  ],
  "route": {"rules": [], "final": "Node-1"}
}`
	if err := os.WriteFile(cfgPath, []byte(initial), 0600); err != nil {
		t.Fatal(err)
	}
	m := &Manager{ConfigPath: cfgPath, MetaPath: metaPath}
	m.SaveTestResult(TestResult{Tag: "Node-1", OK: true, LatencyMs: 320, ExitIP: "1.2.3.4", TestedAt: "11-27 16:08:00"})
	ms := m.LoadMeta()
	if tr, ok := ms.TestResults["Node-1"]; !ok || !tr.OK || tr.LatencyMs != 320 || tr.ExitIP != "1.2.3.4" {
		t.Fatalf("unexpected persisted test result: %#v", ms.TestResults)
	}
	if err := m.DeleteOutbound("Node-1"); err != nil {
		t.Fatal(err)
	}
	if _, exists := m.LoadMeta().TestResults["Node-1"]; exists {
		t.Fatalf("expected deleted node test result cleaned up")
	}
}

func TestVMessSecurityNormalization(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "s8-gateway.json")
	metaPath := filepath.Join(dir, "s8-meta.json")
	initial := `{
  "dns": {
    "servers": [
      {"type": "udp", "tag": "dns-direct", "server": "223.5.5.5"},
      {"type": "tcp", "tag": "dns-remote", "server": "8.8.8.8", "detour": "WS-Auto"}
    ]
  },
  "outbounds": [
    {"type": "vmess", "tag": "WS-Auto", "server": "1.1.1.1", "server_port": 443, "uuid": "11111111-1111-1111-1111-111111111111", "security": "auto"},
    {"type": "vmess", "tag": "WS-Empty", "server": "1.1.1.2", "server_port": 443, "uuid": "11111111-1111-1111-1111-111111111111"},
    {"type": "vmess", "tag": "WS-CC", "server": "1.1.1.3", "server_port": 443, "uuid": "11111111-1111-1111-1111-111111111111", "security": "chacha20-poly1305"},
    {"type": "direct", "tag": "direct"}
  ],
  "route": {"rules": [], "final": "WS-Auto"}
}`
	if err := os.WriteFile(cfgPath, []byte(initial), 0600); err != nil {
		t.Fatal(err)
	}
	m := &Manager{ConfigPath: cfgPath, MetaPath: metaPath}
	changed, err := m.NormalizeStoredConfig()
	if err != nil || !changed {
		t.Fatalf("expected first NormalizeStoredConfig changed=true, err=%v", err)
	}
	changed, err = m.NormalizeStoredConfig()
	if err != nil || changed {
		t.Fatalf("expected second NormalizeStoredConfig changed=false, err=%v (changed=%v)", err, changed)
	}
	if err := m.UpsertOutbounds([]map[string]any{
		{"type": "vmess", "tag": "WS-JSON", "server": "1.1.1.4", "server_port": 443, "uuid": "11111111-1111-1111-1111-111111111111", "security": "auto"},
	}, false); err != nil {
		t.Fatal(err)
	}
	obs, _, _, err := m.ExtractSummary()
	if err != nil {
		t.Fatal(err)
	}
	secByTag := map[string]string{}
	for _, ob := range obs {
		tag, _ := ob["tag"].(string)
		sec, _ := ob["security"].(string)
		secByTag[tag] = sec
	}
	if secByTag["WS-Auto"] != "aes-128-gcm" || secByTag["WS-Empty"] != "aes-128-gcm" || secByTag["WS-JSON"] != "aes-128-gcm" {
		t.Fatalf("expected normalized aes-128-gcm, got %#v", secByTag)
	}
	if secByTag["WS-CC"] != "chacha20-poly1305" {
		t.Fatalf("expected explicit chacha20-poly1305 preserved, got %#v", secByTag)
	}
}

func TestProxyGroupBitBrowserPortAndRename(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "s8-gateway.json")
	metaPath := filepath.Join(dir, "s8-meta.json")
	initial := `{
  "outbounds": [
    {"type": "vless", "tag": "Node-1", "server": "1.1.1.1", "server_port": 443, "uuid": "11111111-1111-1111-1111-111111111111"},
    {"type": "direct", "tag": "direct"}
  ],
  "route": {"rules": [], "final": "Node-1"}
}`
	if err := os.WriteFile(cfgPath, []byte(initial), 0600); err != nil {
		t.Fatal(err)
	}
	m := &Manager{ConfigPath: cfgPath, MetaPath: metaPath}
	if err := m.SaveGroup(ProxyGroupSpec{Tag: "COX", Members: []string{"Node-1"}}, ""); err != nil {
		t.Fatal(err)
	}
	if err := m.SetNodePort("COX", 20050); err != nil {
		t.Fatalf("SetNodePort on group failed: %v", err)
	}
	if err := m.AutoAssignPorts(20001, false); err != nil {
		t.Fatalf("AutoAssignPorts failed: %v", err)
	}
	ms := m.LoadMeta()
	if ms.Ports["COX"] != 20050 || ms.Ports["Node-1"] != 20001 {
		t.Fatalf("unexpected ports map: %#v", ms.Ports)
	}
	// Rename COX -> COX-New and verify port 20050 migrates cleanly
	if err := m.SaveGroup(ProxyGroupSpec{Tag: "COX-New", Members: []string{"Node-1"}}, "COX"); err != nil {
		t.Fatal(err)
	}
	ms = m.LoadMeta()
	if ms.Ports["COX-New"] != 20050 || ms.Ports["COX"] != 0 {
		t.Fatalf("expected port 20050 migrated on rename, got %#v", ms.Ports)
	}
	rawCfg, _ := m.LoadRaw()
	rawRules := rawCfg["route"].(map[string]any)["rules"].([]any)
	foundGroupPortRule := false
	for _, r := range rawRules {
		rm := r.(map[string]any)
		if rm["outbound"] == "COX-New" {
			foundGroupPortRule = true
		}
	}
	if !foundGroupPortRule {
		t.Fatalf("expected mixed port route rule pointing to COX-New, got %#v", rawRules)
	}
	assigned, err := m.AssignNextFreePort("COX-New", 20001)
	if err != nil || assigned != 20050 {
		t.Fatalf("expected existing port 20050 preserved by AssignNextFreePort, got %d err=%v", assigned, err)
	}
	if err := m.SaveGroup(ProxyGroupSpec{Tag: "NTT", Members: []string{"Node-1"}}, ""); err != nil {
		t.Fatal(err)
	}
	nttPort, err := m.AssignNextFreePort("NTT", 20001)
	if err != nil || nttPort != 20002 {
		t.Fatalf("expected next free port 20002 for NTT, got %d err=%v", nttPort, err)
	}
}

func TestRuleSetSyncAndToggle(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "s8-gateway.json")
	metaPath := filepath.Join(dir, "s8-meta.json")
	initial := `{
  "outbounds": [
    {"type": "vless", "tag": "Node-1", "server": "1.1.1.1", "server_port": 443, "uuid": "11111111-1111-1111-1111-111111111111"},
    {"type": "direct", "tag": "direct"}
  ],
  "route": {"rules": [{"inbound": ["dns-in"], "action": "hijack-dns"}], "final": "Node-1"}
}`
	if err := os.WriteFile(cfgPath, []byte(initial), 0600); err != nil {
		t.Fatal(err)
	}
	m := &Manager{ConfigPath: cfgPath, MetaPath: metaPath}
	// Saving without geoip-cn.srs on disk should fail cleanly
	if err := m.SaveRules([]RuleSpec{{RuleSet: []string{"geoip-cn"}, Outbound: "direct", Enabled: boolPtr(true)}}, "Node-1"); err == nil {
		t.Fatalf("expected error when geoip-cn.srs is missing")
	}
	// Create dummy geoip-cn.srs
	if err := os.WriteFile(filepath.Join(dir, "geoip-cn.srs"), []byte("srs"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := m.SaveRules([]RuleSpec{
		{RuleSet: []string{"geoip-cn"}, Outbound: "direct", Enabled: boolPtr(true), Note: "中国大陆IP"},
		{SourceIPCIDR: []string{"192.168.42.252/32"}, Outbound: "Node-1", Enabled: boolPtr(true)},
	}, "Node-1"); err != nil {
		t.Fatalf("SaveRules with rule_set failed: %v", err)
	}
	rawCfg, _ := m.LoadRaw()
	routeMap := rawCfg["route"].(map[string]any)
	rsDefs := routeMap["rule_set"].([]any)
	if len(rsDefs) != 1 || rsDefs[0].(map[string]any)["tag"] != "geoip-cn" {
		t.Fatalf("expected route.rule_set geoip-cn synced, got %#v", routeMap["rule_set"])
	}
	// Disable rule_set -> route.rule_set should be cleaned up while metadata preserves disabled row
	if err := m.SaveRules([]RuleSpec{
		{RuleSet: []string{"geoip-cn"}, Outbound: "direct", Enabled: boolPtr(false), Note: "中国大陆IP"},
		{SourceIPCIDR: []string{"192.168.42.252/32"}, Outbound: "Node-1", Enabled: boolPtr(true)},
	}, "Node-1"); err != nil {
		t.Fatal(err)
	}
	rawCfg, _ = m.LoadRaw()
	if _, ok := rawCfg["route"].(map[string]any)["rule_set"]; ok {
		t.Fatalf("expected route.rule_set removed when rule disabled")
	}
	_, rules, _, _ := m.ExtractSummary()
	if len(rules) != 2 || rules[0].IsEnabled() || len(rules[0].RuleSet) != 1 || rules[0].RuleSet[0] != "geoip-cn" {
		t.Fatalf("expected disabled rule_set preserved in ExtractSummary, got %#v", rules)
	}
}

func TestPerSourceIPDNSSyncAndPruning(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "s8-gateway.json")
	metaPath := filepath.Join(dir, "s8-meta.json")
	initial := `{
  "dns": {
    "servers": [
      {"type": "udp", "tag": "dns-direct", "server": "223.5.5.5"},
      {"type": "tcp", "tag": "dns-remote", "server": "8.8.8.8", "detour": "NTT"}
    ],
    "rules": [
      {"domain_suffix": ["163.com"], "server": "dns-direct"}
    ],
    "final": "dns-remote",
    "strategy": "ipv4_only"
  },
  "outbounds": [
    {"type": "direct", "tag": "direct"},
    {"type": "hysteria2", "tag": "US-Cox", "server": "203.0.113.10", "server_port": 6583, "password": "pw"},
    {"type": "vless", "tag": "US-NTT", "server": "203.0.113.20", "server_port": 34401, "uuid": "11111111-1111-1111-1111-111111111111"},
    {"type": "selector", "tag": "COX", "outbounds": ["US-Cox"]},
    {"type": "selector", "tag": "NTT", "outbounds": ["US-NTT"]}
  ],
  "route": {
    "rules": [
      {"inbound": ["dns-in"], "action": "hijack-dns"},
      {"action": "sniff"},
      {"domain_suffix": ["163.com"], "action": "route", "outbound": "direct"},
      {"source_ip_cidr": ["192.168.42.252/32"], "action": "route", "outbound": "COX"},
      {"source_ip_cidr": ["192.168.42.10/32"], "action": "route", "outbound": "direct"},
      {"source_ip_cidr": ["192.168.42.0/24"], "action": "route", "outbound": "NTT"}
    ],
    "final": "NTT"
  }
}`
	if err := os.WriteFile(cfgPath, []byte(initial), 0600); err != nil {
		t.Fatal(err)
	}
	m := &Manager{ConfigPath: cfgPath, MetaPath: metaPath}

	// 1. NormalizeStoredConfig should detect missing per-source DNS rules and sync them
	changed, err := m.NormalizeStoredConfig()
	if err != nil || !changed {
		t.Fatalf("expected NormalizeStoredConfig changed=true, err=nil; got changed=%v err=%v", changed, err)
	}
	rawCfg, _ := m.LoadRaw()
	dnsMap := rawCfg["dns"].(map[string]any)
	srvs := dnsMap["servers"].([]any)
	if len(srvs) != 3 {
		t.Fatalf("expected 3 DNS servers (dns-direct, dns-remote, dns-ob-COX), got %#v", srvs)
	}
	coxSrv := srvs[2].(map[string]any)
	if coxSrv["tag"] != "dns-ob-COX" || coxSrv["detour"] != "COX" || coxSrv["server"] != "8.8.8.8" {
		t.Fatalf("unexpected dns-ob-COX server: %#v", coxSrv)
	}
	dnsRules := dnsMap["rules"].([]any)
	if len(dnsRules) != 3 {
		t.Fatalf("expected 3 DNS rules (direct domain, .252->dns-ob-COX, .10->dns-direct; trailing .0/24->NTT trimmed), got %#v", dnsRules)
	}
	if dnsRules[0].(map[string]any)["server"] != "dns-direct" ||
		dnsRules[1].(map[string]any)["server"] != "dns-ob-COX" ||
		dnsRules[2].(map[string]any)["server"] != "dns-direct" {
		t.Fatalf("unexpected DNS rules order/targets: %#v", dnsRules)
	}

	// 2. Second NormalizeStoredConfig should be a no-op
	changed, err = m.NormalizeStoredConfig()
	if err != nil || changed {
		t.Fatalf("expected second NormalizeStoredConfig changed=false, got changed=%v err=%v", changed, err)
	}

	// 3. Shadow protection: .252->NTT before .0/24->COX must keep .252->dns-remote
	if err := m.SaveRules([]RuleSpec{
		{SourceIPCIDR: []string{"192.168.42.252/32"}, Outbound: "NTT"},
		{SourceIPCIDR: []string{"192.168.42.0/24"}, Outbound: "COX"},
	}, "NTT"); err != nil {
		t.Fatal(err)
	}
	rawCfg, _ = m.LoadRaw()
	dnsRules = rawCfg["dns"].(map[string]any)["rules"].([]any)
	if len(dnsRules) != 2 || dnsRules[0].(map[string]any)["server"] != "dns-remote" || dnsRules[1].(map[string]any)["server"] != "dns-ob-COX" {
		t.Fatalf("expected .252->dns-remote preserved before .0/24->dns-ob-COX, got %#v", dnsRules)
	}

	// 4. Pruning: reassign all devices back to NTT should prune dns-ob-COX
	if err := m.SaveRules([]RuleSpec{
		{SourceIPCIDR: []string{"192.168.42.252/32"}, Outbound: "NTT"},
	}, "NTT"); err != nil {
		t.Fatal(err)
	}
	rawCfg, _ = m.LoadRaw()
	dnsMap = rawCfg["dns"].(map[string]any)
	if len(dnsMap["servers"].([]any)) != 2 {
		t.Fatalf("expected dns-ob-COX pruned when unused, got %#v", dnsMap["servers"])
	}
	if _, hasRules := dnsMap["rules"]; hasRules {
		t.Fatalf("expected dns.rules removed when all source rules match dns.final, got %#v", dnsMap["rules"])
	}
}
