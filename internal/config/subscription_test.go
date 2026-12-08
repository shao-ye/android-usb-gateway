package config

import (
	"os"
	"path/filepath"
	"testing"

	"s8-panel/internal/uri"
)

func TestSubscriptionScopedSyncAndIsolation(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")
	metaPath := filepath.Join(dir, "meta.json")
	raw := `{
  "dns": {
    "servers": [
      {"tag": "dns-direct", "type": "udp", "server": "223.5.5.5"},
      {"tag": "dns-remote", "type": "tcp", "server": "8.8.8.8", "detour": "Manual-US"}
    ],
    "final": "dns-remote"
  },
  "inbounds": [
    {"type": "tproxy", "tag": "s8-tproxy", "listen": "0.0.0.0", "listen_port": 12345}
  ],
  "outbounds": [
    {"type": "direct", "tag": "direct"},
    {"type": "vless", "tag": "Manual-US", "server": "manual.example.com", "server_port": 443}
  ],
  "route": {"final": "Manual-US", "rules": []}
}`
	if err := os.WriteFile(cfgPath, []byte(raw), 0600); err != nil {
		t.Fatal(err)
	}
	m := &Manager{ConfigPath: cfgPath, MetaPath: metaPath}

	sub, err := m.SaveSubscription(SubscriptionSpec{
		Name:          "GLaDOS",
		URL:           "https://update.glados-config.com/singbox/1/2",
		TagPrefix:     "GL-",
		ExcludeFilter: "X5,到期",
		AutoPort:      true,
		GroupTag:      "GLaDOS-Auto",
		Enabled:       true,
	})
	if err != nil {
		t.Fatalf("SaveSubscription failed: %v", err)
	}

	// Sync #1: 3 parsed nodes (1 excluded by X5) -> 2 imported, Manual-US untouched
	parsed1, fmt1, warns1 := uri.ParseSubscription(`{
  "outbounds": [
    {"type": "anytls", "tag": "JP-TLS-1", "server": "jp1.example.com", "server_port": 443, "password": "p1"},
    {"type": "anytls", "tag": "JP-Express-X5-TLS-1", "server": "jp5.example.com", "server_port": 443, "password": "p5"},
    {"type": "vless", "tag": "US-TLS-1", "server": "us1.example.com", "server_port": 443, "uuid": "u1"}
  ]
}`)
	usage := &uri.SubscriptionUsage{Upload: 100, Download: 200, Total: 1000, Expire: 1800000000}
	res1, err := m.SyncSubscriptionNodes(sub.ID, parsed1, fmt1, usage, warns1)
	if err != nil {
		t.Fatalf("Sync #1 failed: %v", err)
	}
	if res1.Added != 2 || res1.Removed != 0 || res1.NodeCount != 2 {
		t.Fatalf("unexpected sync #1 counts: %+v", res1)
	}
	ms := m.LoadMeta()
	jpPort := ms.Ports["GL-JP-TLS-1"]
	if jpPort == 0 || ms.Ports["GL-US-TLS-1"] == 0 {
		t.Fatalf("expected auto ports allocated: %#v", ms.Ports)
	}
	if len(ms.Groups) != 1 || ms.Groups[0].Tag != "GLaDOS-Auto" || len(ms.Groups[0].Members) != 2 {
		t.Fatalf("expected synced group GLaDOS-Auto with 2 members, got %+v", ms.Groups)
	}

	// Sync #2: JP-TLS-1 kept (port preserved!), US-TLS-1 removed, SG-TLS-1 added, Manual-US still untouched!
	parsed2, fmt2, warns2 := uri.ParseSubscription(`{
  "outbounds": [
    {"type": "anytls", "tag": "JP-TLS-1", "server": "jp1-new.example.com", "server_port": 443, "password": "p1"},
    {"type": "anytls", "tag": "SG-TLS-1", "server": "sg1.example.com", "server_port": 443, "password": "p2"}
  ]
}`)
	res2, err := m.SyncSubscriptionNodes(sub.ID, parsed2, fmt2, usage, warns2)
	if err != nil {
		t.Fatalf("Sync #2 failed: %v", err)
	}
	if res2.Added != 1 || res2.Updated != 1 || res2.Removed != 1 {
		t.Fatalf("unexpected sync #2 counts: %+v", res2)
	}
	ms = m.LoadMeta()
	if ms.Ports["GL-JP-TLS-1"] != jpPort {
		t.Fatalf("expected GL-JP-TLS-1 port %d preserved, got %d", jpPort, ms.Ports["GL-JP-TLS-1"])
	}
	if ms.Ports["GL-US-TLS-1"] != 0 {
		t.Fatalf("expected removed node port freed, got %d", ms.Ports["GL-US-TLS-1"])
	}

	// Verify Manual-US was never touched
	cfg, _ := m.LoadRaw()
	foundManual := false
	for _, ob := range extractOutboundList(cfg) {
		if ob["tag"] == "Manual-US" {
			foundManual = true
		}
	}
	if !foundManual {
		t.Fatalf("Manual-US must never be deleted by subscription sync")
	}

	// Delete subscription with removeNodes=true: removes GL-* nodes, keeps Manual-US
	if err := m.DeleteSubscription(sub.ID, true); err != nil {
		t.Fatalf("DeleteSubscription failed: %v", err)
	}
	cfg, _ = m.LoadRaw()
	for _, ob := range extractOutboundList(cfg) {
		if ob["tag"] == "GL-JP-TLS-1" || ob["tag"] == "GL-SG-TLS-1" {
			t.Fatalf("expected subscription node removed, still found %v", ob["tag"])
		}
	}
}
