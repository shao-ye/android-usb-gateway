package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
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
	if len(inbs) != 7 {
		t.Fatalf("expected 5 core (incl. hotspot tproxy+dns) + 2 mixed inbounds, got %d", len(inbs))
	}
	// Route order: mixed-* rules must precede source_ip_cidr
	rules := rawCfg["route"].(map[string]any)["rules"].([]any)
	if len(rules) < 6 || !hasInboundTag(rules[3].(map[string]any), "mixed-20001") || rules[5].(map[string]any)["source_ip_cidr"] == nil {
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

func TestGatewayListenerGuards(t *testing.T) {
	dir := t.TempDir()
	manager := &Manager{ConfigPath: filepath.Join(dir, "s8-gateway.json"), MetaPath: filepath.Join(dir, "meta.json")}
	raw, err := os.ReadFile(filepath.Join("..", "..", "magisk-module", "s8-gateway.example.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(manager.ConfigPath, raw, 0600); err != nil {
		t.Fatal(err)
	}
	check := func() {
		t.Helper()
		cfg, err := manager.LoadRaw()
		if err != nil {
			t.Fatal(err)
		}
		rules := extractMapSlice(cfg["route"].(map[string]any)["rules"])
		if len(rules) < 5 || rules[0]["action"] != "hijack-dns" || len(rules[0]) != 2 ||
			!hasInboundTag(rules[0], "dns-in") || !hasInboundTag(rules[0], "dns-hotspot") {
			t.Fatalf("dedicated DNS must not depend on sniffing: %v", rules)
		}
		ports, _ := json.Marshal(rules[1]["port"])
		addresses := extractStringSlice(rules[1]["ip_cidr"])
		if rules[1]["action"] != "reject" || string(ports) != "[12345,12346,12347]" ||
			strings.Join(addresses, ",") != "127.0.0.0/8,0.0.0.0/32,::1/128,::/128" {
			t.Fatalf("unexpected local listener guard: %v", rules[1])
		}
		if rules[2]["action"] != "sniff" || rules[3]["protocol"] != "dns" || rules[4]["ip_is_private"] != true {
			t.Fatalf("unexpected routing order: %v", rules)
		}
		for _, rule := range rules[2:] {
			if rule["action"] == "reject" || hasInboundTag(rule, "dns-in") || hasInboundTag(rule, "dns-hotspot") {
				t.Fatalf("duplicate listener rule: %v", rule)
			}
		}
	}
	check()
	legacy, err := manager.LoadRaw()
	if err != nil {
		t.Fatal(err)
	}
	route := legacy["route"].(map[string]any)
	route["rules"] = append(route["rules"].([]any)[2:], map[string]any{"action": "hijack-dns", "inbound": []string{"dns-in"}})
	legacyRaw, err := json.Marshal(legacy)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(manager.ConfigPath, legacyRaw, 0600); err != nil {
		t.Fatal(err)
	}
	if changed, err := manager.NormalizeStoredConfig(); err != nil || !changed {
		t.Fatalf("legacy migration changed=%t err=%v", changed, err)
	}
	check()
	if err := manager.SaveRules([]RuleSpec{{IPCIDR: []string{"192.0.2.1/32"}, Outbound: "direct"}}, "direct"); err != nil {
		t.Fatal(err)
	}
	if err := manager.SetHotspotOutbound("direct"); err != nil {
		t.Fatal(err)
	}
	if err := manager.SetLocalOutbound("direct"); err != nil {
		t.Fatal(err)
	}
	check()
	if _, rules, _, err := manager.ExtractSummary(); err != nil || len(rules) != 1 || len(rules[0].IPCIDR) != 1 || rules[0].IPCIDR[0] != "192.0.2.1/32" {
		t.Fatalf("unexpected user rules: %v, err=%v", rules, err)
	}
	if changed, err := manager.NormalizeStoredConfig(); err != nil || changed {
		t.Fatalf("repeated normalization changed=%t err=%v", changed, err)
	}
	delete(route, "default_mark")
	if _, err := manager.RestoreBundle(&Bundle{GatewayConfig: legacy}); err != nil {
		t.Fatal(err)
	}
	check()
	restored, err := manager.LoadRaw()
	if err != nil || restored["route"].(map[string]any)["default_mark"] != float64(255) {
		t.Fatalf("missing gateway mark after restore, err=%v", err)
	}
}

func TestGatewayGuardsPreserveCustomRules(t *testing.T) {
	dir := t.TempDir()
	manager := &Manager{ConfigPath: filepath.Join(dir, "gateway.json"), MetaPath: filepath.Join(dir, "meta.json")}
	initial := `{
		"inbounds": [
			{"type":"tproxy","tag":"s8-tproxy","listen_port":12345},
			{"type":"direct","tag":"dns-in","listen_port":15353}
		],
		"outbounds": [{"type":"direct","tag":"direct"}],
		"route": {"default_mark":123,"final":"direct","rules":[
			{"action":"hijack-dns","inbound":"dns-in"},
			{"action":"reject","ip_cidr":["127.0.0.0/8","0.0.0.0/32","::1/128","::/128"],"port":[8081]}
		]}
	}`
	if err := os.WriteFile(manager.ConfigPath, []byte(initial), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := manager.NormalizeStoredConfig(); err != nil {
		t.Fatal(err)
	}
	if err := manager.SaveRules(nil, "direct"); err != nil {
		t.Fatal(err)
	}
	if err := manager.AssignDevice("192.168.42.77", "direct"); err != nil {
		t.Fatal(err)
	}
	cfg, err := manager.LoadRaw()
	if err != nil {
		t.Fatal(err)
	}
	route := cfg["route"].(map[string]any)
	rules := extractMapSlice(route["rules"])
	if len(rules) != 4 || route["default_mark"] != float64(123) || !hasInboundTag(rules[0], "dns-hotspot") {
		t.Fatalf("unexpected custom config after edits: %v", route)
	}
	for index, want := range []string{"[12345,12347]", "[8081]"} {
		rule := rules[index+1]
		ports, _ := json.Marshal(rule["port"])
		if rule["action"] != "reject" || string(ports) != want {
			t.Fatalf("expected reject on %s, got %v", want, rule)
		}
	}
}

func TestHotspotOutboundAndDNSDetour(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "s8-gateway.json")
	metaPath := filepath.Join(dir, "s8-panel-meta.json")
	raw := `{
  "dns": {
    "servers": [
      {"tag": "dns-direct", "type": "udp", "server": "223.5.5.5"},
      {"tag": "dns-remote", "type": "tcp", "server": "8.8.8.8", "detour": "NTT"}
    ],
    "final": "dns-remote"
  },
  "inbounds": [
    {"type": "tproxy", "tag": "s8-tproxy", "listen": "0.0.0.0", "listen_port": 12345},
    {"type": "tproxy", "tag": "s8-local-tproxy", "listen": "0.0.0.0", "listen_port": 12346},
    {"type": "direct", "tag": "dns-in", "listen": "0.0.0.0", "listen_port": 15353}
  ],
  "outbounds": [
    {"type": "direct", "tag": "direct"},
    {"type": "vless", "tag": "NTT", "server": "1.1.1.1", "server_port": 443, "uuid": "11111111-1111-1111-1111-111111111111"},
    {"type": "vless", "tag": "COX", "server": "2.2.2.2", "server_port": 443, "uuid": "22222222-2222-2222-2222-222222222222"}
  ],
  "route": {
    "rules": [
      {"action": "sniff"},
      {"protocol": "dns", "action": "hijack-dns"},
      {"source_ip_cidr": ["192.168.42.252/32"], "action": "route", "outbound": "NTT"},
      {"inbound": ["s8-local-tproxy"], "action": "route", "outbound": "direct"}
    ],
    "final": "NTT"
  }
}`
	if err := os.WriteFile(cfgPath, []byte(raw), 0600); err != nil {
		t.Fatal(err)
	}
	m := &Manager{ConfigPath: cfgPath, MetaPath: metaPath}

	// 1. NormalizeStoredConfig should auto-add s8-hotspot-tproxy (12347) and dns-hotspot (15354)
	changed, err := m.NormalizeStoredConfig()
	if err != nil || !changed {
		t.Fatalf("expected NormalizeStoredConfig changed=true, got changed=%v err=%v", changed, err)
	}
	cfg, err := m.LoadRaw()
	if err != nil {
		t.Fatal(err)
	}
	inbTags := map[string]bool{}
	for _, im := range extractMapSlice(cfg["inbounds"]) {
		inbTags[im["tag"].(string)] = true
	}
	if !inbTags["s8-hotspot-tproxy"] || !inbTags["dns-hotspot"] {
		t.Fatalf("expected hotspot inbounds added, got %+v", inbTags)
	}

	// Default GetHotspotOutbound falls back to route.final when no explicit rule exists
	if ob, err := m.GetHotspotOutbound(); err != nil || ob != "NTT" {
		t.Fatalf("expected default hotspot outbound NTT, got %q err=%v", ob, err)
	}

	// 2. Assign hotspot to COX while host .252 stays on NTT
	if err := m.SetHotspotOutbound("COX"); err != nil {
		t.Fatal(err)
	}
	if ob, err := m.GetHotspotOutbound(); err != nil || ob != "COX" {
		t.Fatalf("expected hotspot outbound COX, got %q err=%v", ob, err)
	}

	// Verify route rule ordering: source_ip_cidr (.252) -> s8-hotspot-tproxy (COX) -> s8-local-tproxy (direct)
	cfg, _ = m.LoadRaw()
	routeRules := extractMapSlice(cfg["route"].(map[string]any)["rules"])
	srcIdx, hsIdx, localIdx := -1, -1, -1
	for i, rm := range routeRules {
		if _, ok := rm["source_ip_cidr"]; ok {
			srcIdx = i
		}
		if hasInboundTag(rm, "s8-hotspot-tproxy") {
			hsIdx = i
		}
		if hasInboundTag(rm, "s8-local-tproxy") {
			localIdx = i
		}
	}
	if !(srcIdx >= 0 && hsIdx > srcIdx && localIdx > hsIdx) {
		t.Fatalf("unexpected rule order srcIdx=%d hsIdx=%d localIdx=%d rules=%#v", srcIdx, hsIdx, localIdx, routeRules)
	}

	// Verify DNS rules preserve .252->dns-remote, add hotspot->dns-ob-COX, add s8-local-tproxy->dns-direct, and enable independent_cache
	dnsMap := cfg["dns"].(map[string]any)
	if ic, _ := dnsMap["independent_cache"].(bool); !ic {
		t.Fatalf("expected dns.independent_cache=true, got %#v", dnsMap["independent_cache"])
	}
	dnsRules := extractMapSlice(dnsMap["rules"])
	if len(dnsRules) != 3 {
		t.Fatalf("expected 3 DNS rules (.252->dns-remote, hotspot->dns-ob-COX, local->dns-direct), got %#v", dnsRules)
	}
	if dnsRules[0]["server"] != "dns-remote" || dnsRules[1]["server"] != "dns-ob-COX" || dnsRules[2]["server"] != "dns-direct" {
		t.Fatalf("unexpected DNS rules: %#v", dnsRules)
	}
	if !hasInboundTag(dnsRules[1], "dns-hotspot") || !hasInboundTag(dnsRules[1], "s8-hotspot-tproxy") {
		t.Fatalf("expected hotspot DNS rule to match dns-hotspot and s8-hotspot-tproxy, got %#v", dnsRules[1])
	}
	if !hasInboundTag(dnsRules[2], "s8-local-tproxy") {
		t.Fatalf("expected local DNS rule to match s8-local-tproxy, got %#v", dnsRules[2])
	}
	// Switching local outbound to COX should route s8-local-tproxy DNS through dns-ob-COX
	if err := m.SetLocalOutbound("COX"); err != nil {
		t.Fatal(err)
	}
	cfg, _ = m.LoadRaw()
	dnsRules = extractMapSlice(cfg["dns"].(map[string]any)["rules"])
	if len(dnsRules) != 3 || dnsRules[2]["server"] != "dns-ob-COX" || !hasInboundTag(dnsRules[2], "s8-local-tproxy") {
		t.Fatalf("expected s8-local-tproxy DNS updated to dns-ob-COX, got %#v", dnsRules)
	}
	// Assigning a dedicated mixed port to direct should prepend mixed-<port> -> dns-direct
	if err := m.SetNodePort("direct", 20020); err != nil {
		t.Fatal(err)
	}
	cfg, _ = m.LoadRaw()
	dnsRules = extractMapSlice(cfg["dns"].(map[string]any)["rules"])
	if len(dnsRules) != 4 || dnsRules[0]["server"] != "dns-direct" || !hasInboundTag(dnsRules[0], "mixed-20020") {
		t.Fatalf("expected mixed-20020 -> dns-direct prepended, got %#v", dnsRules)
	}
}

func TestCellularDualWANAndAntiLeakLock(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "s8-gateway.json")
	metaPath := filepath.Join(dir, "s8-panel-meta.json")
	raw := `{
  "dns": {
    "servers": [
      {"tag": "dns-direct", "type": "udp", "server": "223.5.5.5"},
      {"tag": "dns-remote", "type": "tcp", "server": "8.8.8.8", "detour": "NTT"}
    ],
    "final": "dns-remote"
  },
  "inbounds": [
    {"type": "tproxy", "tag": "s8-tproxy", "listen": "0.0.0.0", "listen_port": 12345},
    {"type": "tproxy", "tag": "s8-local-tproxy", "listen": "0.0.0.0", "listen_port": 12346},
    {"type": "direct", "tag": "dns-in", "listen": "0.0.0.0", "listen_port": 15353}
  ],
  "outbounds": [
    {"type": "direct", "tag": "direct"},
    {"type": "vless", "tag": "NTT", "server": "1.1.1.1", "server_port": 443, "uuid": "11111111-1111-1111-1111-111111111111"},
    {"type": "socks", "tag": "XrayBridge", "server": "127.0.0.1", "server_port": 30001}
  ],
  "route": {
    "rules": [
      {"action": "sniff"},
      {"protocol": "dns", "action": "hijack-dns"},
      {"source_ip_cidr": ["192.168.42.252/32"], "action": "route", "outbound": "NTT"},
      {"inbound": ["s8-local-tproxy"], "action": "route", "outbound": "direct"}
    ],
    "final": "NTT"
  }
}`
	if err := os.WriteFile(cfgPath, []byte(raw), 0600); err != nil {
		t.Fatal(err)
	}
	m := &Manager{ConfigPath: cfgPath, MetaPath: metaPath}

	// 1. Enable cellular dual-WAN with strict Wi-Fi anti-leak lock
	if err := m.SetCellularConfig(true, true, "rmnet_data0"); err != nil {
		t.Fatal(err)
	}
	// Assign both S8 hotspot and dedicated BitBrowser port 20099 to cellular-direct
	if err := m.SetHotspotOutbound(CellularOutboundTag); err != nil {
		t.Fatal(err)
	}
	if err := m.SetNodePort(CellularOutboundTag, 20099); err != nil {
		t.Fatal(err)
	}

	cfg, err := m.LoadRaw()
	if err != nil {
		t.Fatal(err)
	}
	obByTag := map[string]map[string]any{}
	cellCount := 0
	for _, ob := range extractOutboundList(cfg) {
		tag := ob["tag"].(string)
		if tag == CellularOutboundTag {
			cellCount++
		}
		obByTag[tag] = ob
	}
	if cellCount != 1 {
		t.Fatalf("expected exactly 1 cellular-direct outbound after multiple saves, got %d", cellCount)
	}
	if obByTag[CellularOutboundTag]["bind_interface"] != "rmnet_data0" {
		t.Fatalf("expected cellular-direct bound to rmnet_data0, got %#v", obByTag[CellularOutboundTag])
	}
	if obByTag["direct"]["bind_interface"] != "wlan0" || obByTag["NTT"]["bind_interface"] != "wlan0" {
		t.Fatalf("expected direct & NTT hard-locked to wlan0, got direct=%#v NTT=%#v", obByTag["direct"], obByTag["NTT"])
	}
	if _, hasBind := obByTag["XrayBridge"]["bind_interface"]; hasBind {
		t.Fatalf("must NOT bind loopback XrayBridge socks outbound to wlan0: %#v", obByTag["XrayBridge"])
	}

	// Verify DNS servers & rules
	dnsMap := cfg["dns"].(map[string]any)
	srvByTag := map[string]map[string]any{}
	for _, s := range extractMapSlice(dnsMap["servers"]) {
		srvByTag[s["tag"].(string)] = s
	}
	if srvByTag["dns-direct"]["bind_interface"] != "wlan0" {
		t.Fatalf("expected dns-direct bound to wlan0, got %#v", srvByTag["dns-direct"])
	}
	if srvByTag[ManagedCellularDNSTag] == nil || srvByTag[ManagedCellularDNSTag]["detour"] != CellularOutboundTag {
		t.Fatalf("expected dns-cellular server detouring via cellular-direct, got %#v", srvByTag[ManagedCellularDNSTag])
	}
	dnsRules := extractMapSlice(dnsMap["rules"])
	foundMixedDNS, foundHotspotDNS := false, false
	for _, dr := range dnsRules {
		if hasInboundTag(dr, "mixed-20099") && dr["server"] == ManagedCellularDNSTag {
			foundMixedDNS = true
		}
		if hasInboundTag(dr, "dns-hotspot") && dr["server"] == ManagedCellularDNSTag {
			foundHotspotDNS = true
		}
	}
	if !foundMixedDNS || !foundHotspotDNS {
		t.Fatalf("expected mixed-20099 and dns-hotspot DNS rules to use dns-cellular, got %#v", dnsRules)
	}

	// Verify s8-cellular.conf written
	confBytes, err := os.ReadFile(filepath.Join(dir, "s8-cellular.conf"))
	if err != nil || !strings.Contains(string(confBytes), "ENABLED=1") || !strings.Contains(string(confBytes), "LOCK_WIFI=1") {
		t.Fatalf("unexpected s8-cellular.conf: err=%v content=%q", err, string(confBytes))
	}

	// 2. Disable cellular dual-WAN and verify full clean rollback
	if err := m.SetCellularConfig(false, true, ""); err != nil {
		t.Fatal(err)
	}
	cfg, _ = m.LoadRaw()
	for _, ob := range extractOutboundList(cfg) {
		if ob["tag"] == CellularOutboundTag {
			t.Fatalf("expected cellular-direct removed on disable")
		}
		if _, hasBind := ob["bind_interface"]; hasBind {
			t.Fatalf("expected bind_interface cleared on disable for %v", ob["tag"])
		}
	}
	if hsOb, _ := m.GetHotspotOutbound(); hsOb != "direct" {
		t.Fatalf("expected hotspot outbound fallen back to direct on disable, got %q", hsOb)
	}
}

func TestMACBindingAndIPDriftAutoMigration(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "s8-gateway.json")
	metaPath := filepath.Join(dir, "s8-panel-meta.json")
	raw := `{
  "dns": {
    "servers": [
      {"tag": "dns-direct", "type": "udp", "server": "223.5.5.5"},
      {"tag": "dns-remote", "type": "tcp", "server": "8.8.8.8", "detour": "NTT"}
    ],
    "final": "dns-remote"
  },
  "inbounds": [
    {"type": "tproxy", "tag": "s8-tproxy", "listen": "0.0.0.0", "listen_port": 12345},
    {"type": "tproxy", "tag": "s8-local-tproxy", "listen": "0.0.0.0", "listen_port": 12346},
    {"type": "direct", "tag": "dns-in", "listen": "0.0.0.0", "listen_port": 15353}
  ],
  "outbounds": [
    {"type": "direct", "tag": "direct"},
    {"type": "vless", "tag": "NTT", "server": "1.1.1.1", "server_port": 443, "uuid": "11111111-1111-1111-1111-111111111111"},
    {"type": "vless", "tag": "COX", "server": "2.2.2.2", "server_port": 443, "uuid": "22222222-2222-2222-2222-222222222222"}
  ],
  "route": {
    "rules": [
      {"action": "sniff"},
      {"protocol": "dns", "action": "hijack-dns"},
      {"source_ip_cidr": ["192.168.43.206/32"], "action": "route", "outbound": "COX"},
      {"inbound": ["s8-local-tproxy"], "action": "route", "outbound": "direct"}
    ],
    "final": "NTT"
  }
}`
	if err := os.WriteFile(cfgPath, []byte(raw), 0600); err != nil {
		t.Fatal(err)
	}
	m := &Manager{ConfigPath: cfgPath, MetaPath: metaPath}
	if err := m.SaveDeviceAlias("192.168.43.206", "我的iPhone"); err != nil {
		t.Fatal(err)
	}

	// 1. First observation at .206 auto-bootstraps MAC binding
	mig, err := m.SyncObservedDevices([]ObservedDevice{
		{IP: "192.168.43.206", MAC: "82:2E:5C:EC:41:32", Hostname: "iPhone", Active: true},
	})
	if err != nil || len(mig) != 0 {
		t.Fatalf("unexpected initial sync: mig=%v err=%v", mig, err)
	}
	ms := m.LoadMeta()
	b, ok := ms.MACBindings["82:2e:5c:ec:41:32"]
	if !ok || b.LastIP != "192.168.43.206" || b.Outbound != "COX" || b.Alias != "我的iPhone" {
		t.Fatalf("unexpected bootstrapped MAC binding: %+v", b)
	}

	// 2. Simulate DHCP lease drift: same MAC reappears at new IP 192.168.43.118
	mig, err = m.SyncObservedDevices([]ObservedDevice{
		{IP: "192.168.43.118", MAC: "82:2e:5c:ec:41:32", Hostname: "iPhone", Active: true},
	})
	if err != nil || len(mig) != 1 {
		t.Fatalf("expected 1 MAC drift migration, got mig=%v err=%v", mig, err)
	}
	_, rules, _, err := m.ExtractSummary()
	if err != nil {
		t.Fatal(err)
	}
	foundNew, foundOld := false, false
	for _, r := range rules {
		for _, c := range r.SourceIPCIDR {
			if c == "192.168.43.118/32" && r.Outbound == "COX" {
				foundNew = true
			}
			if c == "192.168.43.206/32" {
				foundOld = true
			}
		}
	}
	if !foundNew || foundOld {
		t.Fatalf("expected .206/32 migrated to .118/32->COX, got rules=%+v", rules)
	}
	ms = m.LoadMeta()
	if ms.Devices["192.168.43.118"].Alias != "我的iPhone" || ms.Devices["192.168.43.206"].Alias != "" {
		t.Fatalf("expected alias migrated to .118, got devices=%+v", ms.Devices)
	}
	if ms.MACBindings["82:2e:5c:ec:41:32"].LastIP != "192.168.43.118" {
		t.Fatalf("expected binding LastIP updated to .118, got %+v", ms.MACBindings["82:2e:5c:ec:41:32"])
	}

	// 3. RemoveDevice cleans up /32 rule, alias, and MAC binding
	if err := m.RemoveDevice("192.168.43.118"); err != nil {
		t.Fatal(err)
	}
	_, rules, _, _ = m.ExtractSummary()
	for _, r := range rules {
		for _, c := range r.SourceIPCIDR {
			if c == "192.168.43.118/32" {
				t.Fatalf("expected .118/32 rule deleted, got %+v", rules)
			}
		}
	}
	ms = m.LoadMeta()
	if _, exists := ms.Devices["192.168.43.118"]; exists {
		t.Fatalf("expected .118 alias deleted")
	}
	if _, exists := ms.MACBindings["82:2e:5c:ec:41:32"]; exists {
		t.Fatalf("expected MAC binding deleted")
	}

	// 4. BlockMAC & UnblockMAC persist to metadata and s8-blocked-macs.txt
	if _, err := m.BlockMAC("AA:BB:CC:DD:EE:FF", "192.168.43.88", "GuestPhone"); err != nil {
		t.Fatal(err)
	}
	if list := m.ListBlockedMACs(); len(list) != 1 || list[0].MAC != "aa:bb:cc:dd:ee:ff" || list[0].Name != "GuestPhone" {
		t.Fatalf("unexpected blocked list: %+v", list)
	}
	bFile, err := os.ReadFile(filepath.Join(dir, "s8-blocked-macs.txt"))
	if err != nil || strings.TrimSpace(string(bFile)) != "aa:bb:cc:dd:ee:ff" {
		t.Fatalf("unexpected s8-blocked-macs.txt: err=%v content=%q", err, string(bFile))
	}
	if err := m.UnblockMAC("aa:bb:cc:dd:ee:ff"); err != nil {
		t.Fatal(err)
	}
	if list := m.ListBlockedMACs(); len(list) != 0 {
		t.Fatalf("expected empty blocked list after unblock, got %+v", list)
	}
	if _, err := os.Stat(filepath.Join(dir, "s8-blocked-macs.txt")); !os.IsNotExist(err) {
		t.Fatalf("expected s8-blocked-macs.txt removed when empty")
	}
}

func TestChainedProxyDetourLifecycle(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")
	metaPath := filepath.Join(dir, "meta.json")
	raw := `{
  "dns": {
    "servers": [
      {"tag": "dns-direct", "type": "udp", "server": "223.5.5.5"},
      {"tag": "dns-remote", "type": "tcp", "server": "8.8.8.8", "detour": "US-Front"}
    ],
    "final": "dns-remote"
  },
  "inbounds": [
    {"type": "tproxy", "tag": "s8-tproxy", "listen": "0.0.0.0", "listen_port": 12345}
  ],
  "outbounds": [
    {"type": "direct", "tag": "direct"},
    {"type": "vless", "tag": "US-Front", "server": "front.example.com", "server_port": 443},
    {"type": "http", "tag": "Res-HTTP", "server": "res.example.com", "server_port": 7154, "username": "TOKEN", "password": ""}
  ],
  "route": {
    "final": "US-Front",
    "rules": []
  }
}`
	if err := os.WriteFile(cfgPath, []byte(raw), 0600); err != nil {
		t.Fatal(err)
	}
	m := &Manager{ConfigPath: cfgPath, MetaPath: metaPath}

	// 1. Enable cellular + Wi-Fi lock, then chain Res-HTTP -> US-Front
	if err := m.SetCellularConfig(true, true, "rmnet_data0"); err != nil {
		t.Fatal(err)
	}
	if err := m.SetOutboundDetour("Res-HTTP", "US-Front"); err != nil {
		t.Fatalf("SetOutboundDetour failed: %v", err)
	}
	cfg, err := m.LoadRaw()
	if err != nil {
		t.Fatal(err)
	}
	obByTag := map[string]map[string]any{}
	for _, ob := range extractOutboundList(cfg) {
		obByTag[ob["tag"].(string)] = ob
	}
	if obByTag["Res-HTTP"]["detour"] != "US-Front" {
		t.Fatalf("expected Res-HTTP detour=US-Front, got %#v", obByTag["Res-HTTP"])
	}
	if _, hasBind := obByTag["Res-HTTP"]["bind_interface"]; hasBind {
		t.Fatalf("chained outbound must NOT have bind_interface alongside detour: %#v", obByTag["Res-HTTP"])
	}
	if obByTag["US-Front"]["bind_interface"] != "wlan0" {
		t.Fatalf("upstream outbound should keep wlan0 lock: %#v", obByTag["US-Front"])
	}

	// 2. Assigning device to HTTP outbound generates DoH (https:443) DNS detour
	if err := m.AssignDevice("192.168.42.99", "Res-HTTP"); err != nil {
		t.Fatal(err)
	}
	cfg, _ = m.LoadRaw()
	dnsMap := cfg["dns"].(map[string]any)
	foundDoH := false
	for _, srv := range extractMapSlice(dnsMap["servers"]) {
		if srv["tag"] == "dns-ob-Res-HTTP" {
			if srv["type"] != "https" || srv["detour"] != "Res-HTTP" {
				t.Fatalf("expected DoH server for HTTP outbound, got %#v", srv)
			}
			foundDoH = true
		}
	}
	if !foundDoH {
		t.Fatalf("expected dns-ob-Res-HTTP server in %#v", dnsMap["servers"])
	}

	// 3. Reject self-cycle and mutual cycle (US-Front -> Res-HTTP -> US-Front)
	if err := m.SetOutboundDetour("Res-HTTP", "Res-HTTP"); err == nil {
		t.Fatalf("expected self-cycle error")
	}
	if err := m.SetOutboundDetour("US-Front", "Res-HTTP"); err == nil {
		t.Fatalf("expected mutual cycle error")
	}

	// 4. Reject group cycle (Group G has Res-HTTP, Res-HTTP detours through G)
	if err := m.SaveGroup(ProxyGroupSpec{Tag: "G-Mix", Members: []string{"US-Front", "Res-HTTP"}, Current: "US-Front"}, ""); err != nil {
		t.Fatal(err)
	}
	if err := m.SetOutboundDetour("Res-HTTP", "G-Mix"); err == nil {
		t.Fatalf("expected indirect cycle error through group G-Mix")
	}

	// 5. Allow detouring through a group that does NOT include Res-HTTP
	if err := m.SaveGroup(ProxyGroupSpec{Tag: "G-Front", Members: []string{"US-Front"}, Current: "US-Front"}, ""); err != nil {
		t.Fatal(err)
	}
	if err := m.SetOutboundDetour("Res-HTTP", "G-Front"); err != nil {
		t.Fatalf("expected valid detour through G-Front, got %v", err)
	}

	// 6. Deleting G-Front cleanly strips Res-HTTP's detour instead of leaving dangling ref
	if err := m.DeleteGroup("G-Front"); err != nil {
		t.Fatalf("DeleteGroup failed: %v", err)
	}
	cfg, _ = m.LoadRaw()
	for _, ob := range extractOutboundList(cfg) {
		if ob["tag"] == "Res-HTTP" {
			if _, hasDetour := ob["detour"]; hasDetour {
				t.Fatalf("expected detour cleared after upstream group deletion, got %#v", ob)
			}
			if ob["bind_interface"] != "wlan0" {
				t.Fatalf("expected bind_interface restored to wlan0 after detour cleared, got %#v", ob)
			}
		}
	}
}

func TestSaveOutboundInPlaceRename(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")
	metaPath := filepath.Join(dir, "meta.json")
	raw := `{
  "dns": {
    "servers": [
      {"tag": "dns-direct", "type": "udp", "server": "223.5.5.5"},
      {"tag": "dns-remote", "type": "tcp", "server": "8.8.8.8", "detour": "US-Front"}
    ],
    "final": "dns-remote"
  },
  "inbounds": [
    {"type": "tproxy", "tag": "s8-tproxy", "listen": "0.0.0.0", "listen_port": 12345}
  ],
  "outbounds": [
    {"type": "direct", "tag": "direct"},
    {"type": "vless", "tag": "US-Front", "server": "front.example.com", "server_port": 443},
    {"type": "http", "tag": "Old-Res", "server": "res.example.com", "server_port": 7154, "detour": "US-Front"}
  ],
  "route": {
    "final": "US-Front",
    "rules": []
  }
}`
	if err := os.WriteFile(cfgPath, []byte(raw), 0600); err != nil {
		t.Fatal(err)
	}
	m := &Manager{ConfigPath: cfgPath, MetaPath: metaPath}
	if err := m.SetNodePort("Old-Res", 20045); err != nil {
		t.Fatal(err)
	}
	if err := m.AssignDevice("192.168.42.88", "Old-Res"); err != nil {
		t.Fatal(err)
	}

	// Rename Old-Res -> New-Res in-place via SaveOutbound
	edited := map[string]any{
		"type":        "http",
		"tag":         "New-Res",
		"server":      "res2.example.com",
		"server_port": 7154,
		"detour":      "US-Front",
	}
	if err := m.SaveOutbound(edited, true, "Old-Res"); err != nil {
		t.Fatalf("SaveOutbound rename failed: %v", err)
	}

	cfg, _ := m.LoadRaw()
	obs := extractOutboundList(cfg)
	if len(obs) != 3 {
		t.Fatalf("expected 3 outbounds (in-place rename, no duplicate), got %d: %#v", len(obs), obs)
	}
	if obs[2]["tag"] != "New-Res" || obs[2]["server"] != "res2.example.com" {
		t.Fatalf("expected index 2 renamed in-place to New-Res, got %#v", obs[2])
	}
	ms := m.LoadMeta()
	if ms.Ports["New-Res"] != 20045 || ms.Ports["Old-Res"] != 0 {
		t.Fatalf("expected port 20045 migrated from Old-Res to New-Res, got %#v", ms.Ports)
	}
	_, rules, _, _ := m.ExtractSummary()
	foundMigrated := false
	for _, r := range rules {
		if r.Outbound == "New-Res" {
			foundMigrated = true
		}
		if r.Outbound == "Old-Res" {
			t.Fatalf("stale rule still referencing Old-Res: %+v", r)
		}
	}
	if !foundMigrated {
		t.Fatalf("expected device rule migrated to New-Res, got %+v", rules)
	}
}
