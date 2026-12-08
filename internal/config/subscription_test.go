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

func TestInferNodeRegionAndGeoProbeParser(t *testing.T) {
	if cc, v := InferNodeRegion("Fast-B1-1", nil); cc != "" || v {
		t.Fatalf("anonymous Fast-B1-1 must not be misclassified, got (%q, %v)", cc, v)
	}
	if cc, v := InferNodeRegion("Balancer-B1-6", nil); cc != "" || v {
		t.Fatalf("anonymous Balancer-B1-6 must not be misclassified, got (%q, %v)", cc, v)
	}
	if cc, v := InferNodeRegion("JP-Express-X5-TLS-1", nil); cc != "JP" || v {
		t.Fatalf("expected (JP, false), got (%q, %v)", cc, v)
	}
	if cc, v := InferNodeRegion("🇺🇸 洛杉矶-01", nil); cc != "US" || v {
		t.Fatalf("expected (US, false), got (%q, %v)", cc, v)
	}
	// Verified GeoIP MUST override a misleading node name!
	if cc, v := InferNodeRegion("US-Fake-1", &TestResult{OK: true, CountryCode: "sg"}); cc != "SG" || !v {
		t.Fatalf("expected verified GeoIP SG to override US-Fake-1, got (%q, %v)", cc, v)
	}

	// Test parseGeoProbeBody with ip-api, ipinfo, and plain IP
	g1, ok1 := parseGeoProbeBody([]byte(`{"status":"success","query":"162.230.69.134","countryCode":"US","country":"United States","city":"Oklahoma City","isp":"AT&T Services"}`))
	if !ok1 || g1.ExitIP != "162.230.69.134" || g1.CountryCode != "US" || g1.City != "Oklahoma City" || g1.Org != "AT&T Services" {
		t.Fatalf("unexpected ip-api parse: %+v ok=%v", g1, ok1)
	}
	g2, ok2 := parseGeoProbeBody([]byte(`{"ip":"203.198.34.144","country":"HK","city":"Hong Kong","org":"AS4760 HKT"}`))
	if !ok2 || g2.ExitIP != "203.198.34.144" || g2.CountryCode != "HK" || g2.City != "Hong Kong" || g2.Org != "AS4760 HKT" {
		t.Fatalf("unexpected ipinfo parse: %+v ok=%v", g2, ok2)
	}
	g3, ok3 := parseGeoProbeBody([]byte("1.2.3.4\n"))
	if !ok3 || g3.ExitIP != "1.2.3.4" || g3.CountryCode != "" {
		t.Fatalf("unexpected plain IP parse: %+v ok=%v", g3, ok3)
	}
}

func TestRegionAutoGroupingCacheInvalidationAndDriftEviction(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")
	metaPath := filepath.Join(dir, "meta.json")
	raw := `{
  "inbounds": [{"type": "tproxy", "tag": "s8-tproxy", "listen": "0.0.0.0", "listen_port": 12345}],
  "outbounds": [
    {"type": "direct", "tag": "direct"},
    {"type": "vless", "tag": "Manual-US", "server": "manual-us.example.com", "server_port": 443}
  ],
  "route": {"final": "Manual-US", "rules": []}
}`
	if err := os.WriteFile(cfgPath, []byte(raw), 0600); err != nil {
		t.Fatal(err)
	}
	m := &Manager{ConfigPath: cfgPath, MetaPath: metaPath}

	sub, err := m.SaveSubscription(SubscriptionSpec{
		Name:      "GLaDOS",
		URL:       "https://update.glados-config.com/singbox/1/2",
		GroupTag:  "GLaDOS",
		GroupMode: "region",
		Enabled:   true,
	})
	if err != nil {
		t.Fatal(err)
	}

	// Sync #1: US-1, JP-1, and anonymous Fast-B1-1
	parsed1, fmt1, _ := uri.ParseSubscription(`{
  "outbounds": [
    {"type": "anytls", "tag": "US-1", "server": "us1.example.com", "server_port": 443, "password": "p1"},
    {"type": "anytls", "tag": "JP-1", "server": "jp1.example.com", "server_port": 443, "password": "p2"},
    {"type": "anytls", "tag": "Fast-B1-1", "server": "10.0.0.1", "server_port": 443, "password": "p3"}
  ]
}`)
	res1, err := m.SyncSubscriptionNodes(sub.ID, parsed1, fmt1, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(res1.NeedsProbe) != 3 {
		t.Fatalf("expected 3 nodes needing GeoIP probe, got %v", res1.NeedsProbe)
	}
	findGroup := func(tag string) *ProxyGroupSpec {
		ms := m.LoadMeta()
		for i := range ms.Groups {
			if ms.Groups[i].Tag == tag {
				g := ms.Groups[i]
				return &g
			}
		}
		return nil
	}
	gUS := findGroup("GLaDOS-US")
	gJP := findGroup("GLaDOS-JP")
	if gUS == nil || gUS.LockedRegion != "US" || len(gUS.Members) != 1 || gUS.Members[0] != "US-1" {
		t.Fatalf("expected GLaDOS-US with only US-1 (no unprobed Fast-B1-1), got %+v", gUS)
	}
	if gJP == nil || gJP.LockedRegion != "JP" || len(gJP.Members) != 1 || gJP.Members[0] != "JP-1" {
		t.Fatalf("expected GLaDOS-JP with JP-1, got %+v", gJP)
	}

	// Create a MANUAL US-locked group containing Fast-B1-1 (as current!) and Manual-US
	m.SaveTestResult(TestResult{Tag: "Fast-B1-1", OK: true, CountryCode: "US", City: "Los Angeles", ExitIP: "10.0.0.1"})
	m.SaveTestResult(TestResult{Tag: "Manual-US", OK: true, CountryCode: "US", City: "San Jose", ExitIP: "10.0.0.2"})
	if err := m.SaveGroup(ProxyGroupSpec{
		Tag:          "代理组1",
		Members:      []string{"Fast-B1-1", "Manual-US"},
		Current:      "Fast-B1-1",
		LockedRegion: "US",
	}, ""); err != nil {
		t.Fatal(err)
	}
	// Reconcile now puts verified US Fast-B1-1 into GLaDOS-US too
	if _, _, err := m.ReconcileRegionGroups(); err != nil {
		t.Fatal(err)
	}
	gUS = findGroup("GLaDOS-US")
	if gUS == nil || len(gUS.Members) != 2 {
		t.Fatalf("expected Fast-B1-1 added to GLaDOS-US after US probe, got %+v", gUS)
	}

	// Sync #2: Fast-B1-1's server IP changes (10.0.0.1 -> 10.0.0.99)!
	// Stale US TestResult must be invalidated -> Fast-B1-1 dropped from GLaDOS-US and queued in NeedsProbe.
	parsed2, fmt2, _ := uri.ParseSubscription(`{
  "outbounds": [
    {"type": "anytls", "tag": "US-1", "server": "us1.example.com", "server_port": 443, "password": "p1"},
    {"type": "anytls", "tag": "JP-1", "server": "jp1.example.com", "server_port": 443, "password": "p2"},
    {"type": "anytls", "tag": "Fast-B1-1", "server": "10.0.0.99", "server_port": 443, "password": "p3"}
  ]
}`)
	res2, err := m.SyncSubscriptionNodes(sub.ID, parsed2, fmt2, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if res2.Invalidated != 1 {
		t.Fatalf("expected 1 invalidated cache entry for changed Fast-B1-1, got %d", res2.Invalidated)
	}
	gUS = findGroup("GLaDOS-US")
	if gUS == nil || len(gUS.Members) != 1 || gUS.Members[0] != "US-1" {
		t.Fatalf("expected unverified changed Fast-B1-1 removed from GLaDOS-US, got %+v", gUS)
	}

	// Now GeoIP probe reveals Fast-B1-1 relocated to Singapore (SG)!
	m.SaveTestResult(TestResult{Tag: "Fast-B1-1", OK: true, CountryCode: "SG", City: "Singapore", ExitIP: "10.0.0.99"})
	if !m.HasLockedRegionMismatch("Fast-B1-1", "SG") {
		t.Fatalf("expected HasLockedRegionMismatch to detect Fast-B1-1 in US-locked 代理组1")
	}
	upd, ev, err := m.ReconcileRegionGroups()
	if err != nil {
		t.Fatal(err)
	}
	if upd == 0 || ev != 1 {
		t.Fatalf("expected 1 eviction from 代理组1 and GLaDOS-SG creation, got upd=%d ev=%d", upd, ev)
	}

	// Verify 代理组1 evicted Fast-B1-1 and safely switched Current -> Manual-US
	gManual := findGroup("代理组1")
	if gManual == nil || len(gManual.Members) != 1 || gManual.Members[0] != "Manual-US" || gManual.Current != "Manual-US" {
		t.Fatalf("expected 代理组1 to evict SG Fast-B1-1 and keep Manual-US, got %+v", gManual)
	}
	// Verify GLaDOS-SG was created with Fast-B1-1 and LockedRegion=SG
	gSG := findGroup("GLaDOS-SG")
	if gSG == nil || gSG.LockedRegion != "SG" || len(gSG.Members) != 1 || gSG.Members[0] != "Fast-B1-1" {
		t.Fatalf("expected GLaDOS-SG created with Fast-B1-1, got %+v", gSG)
	}
}
