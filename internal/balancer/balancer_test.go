package balancer

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"s8-panel/internal/config"
)

func setupTestGroupManager(t *testing.T) *config.Manager {
	t.Helper()
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "s8-gateway.json")
	metaPath := filepath.Join(dir, "s8-meta.json")
	initial := `{
  "outbounds": [
    {"type": "vless", "tag": "Node-1", "server": "1.1.1.1", "server_port": 443, "uuid": "11111111-1111-1111-1111-111111111111"},
    {"type": "vless", "tag": "Node-2", "server": "2.2.2.2", "server_port": 443, "uuid": "11111111-1111-1111-1111-111111111111"},
    {"type": "vless", "tag": "Node-3", "server": "3.3.3.3", "server_port": 443, "uuid": "11111111-1111-1111-1111-111111111111"},
    {"type": "direct", "tag": "direct"}
  ],
  "route": {"rules": [], "final": "Node-1"}
}`
	if err := os.WriteFile(cfgPath, []byte(initial), 0600); err != nil {
		t.Fatal(err)
	}
	m := &config.Manager{ConfigPath: cfgPath, MetaPath: metaPath}
	if err := m.SaveGroup(config.ProxyGroupSpec{
		Tag:             "代理组A",
		Members:         []string{"Node-1", "Node-2", "Node-3"},
		Strategy:        "stable",
		IntervalSec:     60,
		FailThreshold:   2,
		CooldownSec:     300,
		SwitchMarginPct: 25,
		Current:         "Node-1",
	}, ""); err != nil {
		t.Fatal(err)
	}
	return m
}

func TestStickyAndEmergencyFailover(t *testing.T) {
	m := setupTestGroupManager(t)
	now := time.Date(2026, 11, 27, 10, 0, 0, 0, time.UTC)

	var mu sync.Mutex
	active := "Node-1"
	nodeLat := map[string]int64{"Node-1": 220, "Node-2": 180, "Node-3": 350}
	nodeFail := map[string]bool{}
	switchCount := 0

	eng := NewEngine(m, "")
	eng.NowFn = func() time.Time { return now }
	eng.QueryNowFn = func(ctx context.Context, groupTag string) (string, error) {
		mu.Lock()
		defer mu.Unlock()
		return active, nil
	}
	eng.SwitchFn = func(ctx context.Context, groupTag, memberTag string) error {
		mu.Lock()
		defer mu.Unlock()
		active = memberTag
		switchCount++
		return nil
	}
	eng.ProbeFn = func(ctx context.Context, tag string) (int64, error) {
		mu.Lock()
		defer mu.Unlock()
		if nodeFail[tag] {
			return 0, fmt.Errorf("timeout")
		}
		return nodeLat[tag], nil
	}

	// 1. Small latency advantage on Node-2 (180ms vs 220ms) should NOT flap away from healthy Node-1
	eng.EvaluateDue(context.Background(), true)
	if active != "Node-1" || switchCount != 0 {
		t.Fatalf("expected sticky Node-1 without flapping, got active=%s switches=%d", active, switchCount)
	}

	// 2. Node-1 fails once (< fail_threshold=2) -> should still wait before circuit break
	mu.Lock()
	nodeFail["Node-1"] = true
	mu.Unlock()
	eng.EvaluateDue(context.Background(), true)
	if active != "Node-1" {
		t.Fatalf("expected to tolerate single transient fail, got %s", active)
	}

	// 3. Node-1 fails twice -> immediate failover to best healthy node (Node-2)
	eng.EvaluateDue(context.Background(), true)
	if active != "Node-2" || switchCount != 1 {
		t.Fatalf("expected emergency failover to Node-2, got active=%s switches=%d", active, switchCount)
	}

	// 4. Snapshot reflects history and metrics
	snap := eng.Snapshot(context.Background())
	if len(snap) != 1 || snap[0].EffectiveCurrent != "Node-2" || len(snap[0].SwitchHistory) != 1 {
		t.Fatalf("unexpected snapshot: %#v", snap)
	}
}

func TestInitialSingleFailureRespectsThreshold(t *testing.T) {
	m := setupTestGroupManager(t)
	eng := NewEngine(m, "")
	active := "Node-1"
	eng.QueryNowFn = func(ctx context.Context, groupTag string) (string, error) { return active, nil }
	eng.SwitchFn = func(ctx context.Context, groupTag, memberTag string) error {
		active = memberTag
		return nil
	}
	eng.ProbeFn = func(ctx context.Context, tag string) (int64, error) {
		if tag == "Node-1" {
			return 0, fmt.Errorf("cold timeout")
		}
		return 300, nil
	}
	eng.EvaluateDue(context.Background(), true)
	if active != "Node-1" {
		t.Fatalf("expected single initial failure not to trip fail_threshold=2, got %s", active)
	}
}

func TestNoFlappingOnCrossBorderLatencyAndCooldownEnforced(t *testing.T) {
	m := setupTestGroupManager(t)
	now := time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC)

	var mu sync.Mutex
	active := "Node-1"
	nodeLat := map[string]int64{"Node-1": 850, "Node-2": 780, "Node-3": 1400}
	switchCount := 0

	eng := NewEngine(m, "")
	eng.NowFn = func() time.Time { return now }
	eng.QueryNowFn = func(ctx context.Context, groupTag string) (string, error) {
		mu.Lock()
		defer mu.Unlock()
		return active, nil
	}
	eng.SwitchFn = func(ctx context.Context, groupTag, memberTag string) error {
		mu.Lock()
		defer mu.Unlock()
		active = memberTag
		switchCount++
		return nil
	}
	eng.ProbeFn = func(ctx context.Context, tag string) (int64, error) {
		mu.Lock()
		defer mu.Unlock()
		return nodeLat[tag], nil
	}

	// 1. Cross-border healthy RTT (780ms vs 850ms) over multiple rounds must NOT flap
	for i := 0; i < 5; i++ {
		now = now.Add(60 * time.Second)
		eng.EvaluateDue(context.Background(), true)
	}
	if active != "Node-1" || switchCount != 0 {
		t.Fatalf("expected no flapping on normal 780-850ms RTT, got active=%s switches=%d", active, switchCount)
	}

	// 2. Both nodes congested (>2000ms) with tiny score diff must NOT ping-pong
	mu.Lock()
	nodeLat["Node-1"] = 2300
	nodeLat["Node-2"] = 2200
	nodeLat["Node-3"] = 2400
	mu.Unlock()
	for i := 0; i < 6; i++ {
		now = now.Add(60 * time.Second)
		eng.EvaluateDue(context.Background(), true)
	}
	if active != "Node-1" || switchCount != 0 {
		t.Fatalf("expected no ping-pong when all nodes are similarly slow, got active=%s switches=%d", active, switchCount)
	}

	// 3. Node-2 recovers to 400ms while Node-1 remains >2000ms -> should switch once score delta >= 8
	mu.Lock()
	nodeLat["Node-1"] = 2600
	nodeLat["Node-2"] = 400
	mu.Unlock()
	for i := 0; i < 6; i++ {
		now = now.Add(60 * time.Second)
		eng.EvaluateDue(context.Background(), true)
	}
	if active != "Node-2" || switchCount != 1 {
		t.Fatalf("expected degraded switch to faster Node-2, got active=%s switches=%d", active, switchCount)
	}

	// 4. Immediately reverse latencies inside 300s cooldown -> must NOT switch back before cooldown expires
	mu.Lock()
	nodeLat["Node-1"] = 300
	nodeLat["Node-2"] = 2700
	mu.Unlock()
	for i := 0; i < 3; i++ {
		now = now.Add(60 * time.Second)
		eng.EvaluateDue(context.Background(), true)
	}
	if active != "Node-2" || switchCount != 1 {
		t.Fatalf("expected cooldown to block rapid reverse switch, got active=%s switches=%d", active, switchCount)
	}
}

func TestLockedRegionBlocksMismatchAndTriggersImmediateDriftFailover(t *testing.T) {
	m := setupTestGroupManager(t)
	if err := m.SaveGroup(config.ProxyGroupSpec{
		Tag:             "代理组A",
		Members:         []string{"Node-1", "Node-2", "Node-3"},
		Strategy:        "stable",
		IntervalSec:     60,
		FailThreshold:   2,
		CooldownSec:     300,
		SwitchMarginPct: 25,
		LockedRegion:    "us",
		Current:         "Node-1",
	}, "代理组A"); err != nil {
		t.Fatal(err)
	}
	// Node-1 is US, Node-2 is SG (super fast 40ms!), Node-3 is US (300ms)
	m.SaveTestResult(config.TestResult{Tag: "Node-1", OK: true, CountryCode: "US", City: "Los Angeles", ExitIP: "1.1.1.1"})
	m.SaveTestResult(config.TestResult{Tag: "Node-2", OK: true, CountryCode: "SG", City: "Singapore", ExitIP: "2.2.2.2"})
	m.SaveTestResult(config.TestResult{Tag: "Node-3", OK: true, CountryCode: "US", City: "San Jose", ExitIP: "3.3.3.3"})

	now := time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC)
	var mu sync.Mutex
	active := "Node-1"
	nodeLat := map[string]int64{"Node-1": 600, "Node-2": 40, "Node-3": 300}
	nodeFail := map[string]bool{}
	switchCount := 0

	eng := NewEngine(m, "")
	eng.NowFn = func() time.Time { return now }
	eng.QueryNowFn = func(ctx context.Context, groupTag string) (string, error) {
		mu.Lock()
		defer mu.Unlock()
		return active, nil
	}
	eng.SwitchFn = func(ctx context.Context, groupTag, memberTag string) error {
		mu.Lock()
		defer mu.Unlock()
		active = memberTag
		switchCount++
		return nil
	}
	eng.ProbeFn = func(ctx context.Context, tag string) (int64, error) {
		mu.Lock()
		defer mu.Unlock()
		if nodeFail[tag] {
			return 0, fmt.Errorf("timeout")
		}
		return nodeLat[tag], nil
	}

	// 1. Even if Node-1 fails twice and Node-2 (SG) is super fast (40ms), MUST fail over to Node-3 (US), never Node-2 (SG)
	mu.Lock()
	nodeFail["Node-1"] = true
	mu.Unlock()
	eng.EvaluateDue(context.Background(), true)
	eng.EvaluateDue(context.Background(), true)
	if active != "Node-3" || switchCount != 1 {
		t.Fatalf("expected failover to US Node-3 (skipping fast SG Node-2), got active=%s switches=%d", active, switchCount)
	}

	// 2. Now Node-1 recovers (US), while active Node-3's exit IP drifts to JP!
	// Even inside the 300s cooldown, MUST immediately switch away from drifted Node-3 to US Node-1!
	mu.Lock()
	nodeFail["Node-1"] = false
	mu.Unlock()
	m.SaveTestResult(config.TestResult{Tag: "Node-3", OK: true, CountryCode: "JP", City: "Tokyo", ExitIP: "3.3.3.9"})
	now = now.Add(30 * time.Second) // still inside 300s cooldown
	eng.EvaluateDue(context.Background(), true)
	if active != "Node-1" || switchCount != 2 {
		t.Fatalf("expected immediate drift failover from JP Node-3 to US Node-1 inside cooldown, got active=%s switches=%d", active, switchCount)
	}

	snap := eng.Snapshot(context.Background())
	if len(snap) != 1 || snap[0].LockedRegion != "US" {
		t.Fatalf("expected LockedRegion=US in snapshot, got %#v", snap)
	}
	var sawMismatch bool
	for _, mm := range snap[0].MembersMetrics {
		if mm.Tag == "Node-2" && mm.RegionMismatch && mm.CountryCode == "SG" {
			sawMismatch = true
		}
	}
	if !sawMismatch {
		t.Fatalf("expected Node-2 to carry RegionMismatch=true & CountryCode=SG in snapshot: %#v", snap[0].MembersMetrics)
	}
}

func TestActiveWatchdogFastFailoverAndClashRestartFilter(t *testing.T) {
	m := setupTestGroupManager(t)
	now := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)

	var mu sync.Mutex
	active := "Node-1"
	nodeFail := map[string]bool{}
	clashRestarting := false
	switchCount := 0

	eng := NewEngine(m, "")
	eng.NowFn = func() time.Time { return now }
	eng.RecheckDelay = 0
	eng.QueryNowFn = func(ctx context.Context, groupTag string) (string, error) {
		mu.Lock()
		defer mu.Unlock()
		return active, nil
	}
	eng.SwitchFn = func(ctx context.Context, groupTag, memberTag string) error {
		mu.Lock()
		defer mu.Unlock()
		active = memberTag
		switchCount++
		return nil
	}
	eng.ProbeFn = func(ctx context.Context, tag string) (int64, error) {
		mu.Lock()
		defer mu.Unlock()
		if clashRestarting {
			return 0, fmt.Errorf(`Get "http://127.0.0.1:9090/proxies/%s/delay": dial tcp 127.0.0.1:9090: connect: connection refused`, tag)
		}
		if nodeFail[tag] {
			return 0, fmt.Errorf("HTTP 504: Timeout")
		}
		if tag == "Node-2" {
			return 180, nil
		}
		return 250, nil
	}

	// 1. Initial full evaluation establishes healthy baseline on Node-1, Node-2, Node-3
	eng.EvaluateDue(context.Background(), true)
	if active != "Node-1" {
		t.Fatalf("expected Node-1 active initially, got %s", active)
	}

	// 2. Transient local Clash API restart (127.0.0.1:9090 connection refused) MUST NOT count as node failure
	mu.Lock()
	clashRestarting = true
	mu.Unlock()
	now = now.Add(15 * time.Second)
	eng.CheckActiveMembers(context.Background())
	if active != "Node-1" || switchCount != 0 {
		t.Fatalf("expected Clash API restart ignored without switching, got active=%s switches=%d", active, switchCount)
	}
	snap := eng.Snapshot(context.Background())
	if snap[0].MembersMetrics[0].ConsecFails != 0 {
		t.Fatalf("expected 0 ConsecFails after local Clash API restart, got %d", snap[0].MembersMetrics[0].ConsecFails)
	}

	// 3. Only 15s later (still well inside 60s full interval), Node-1 genuinely dies ->
	// CheckActiveMembers probes Node-1, confirms with 1 quick re-check, and immediately fails over to Node-2!
	mu.Lock()
	clashRestarting = false
	nodeFail["Node-1"] = true
	mu.Unlock()
	now = now.Add(15 * time.Second) // 30s since lastEval (< 60s interval)
	eng.CheckActiveMembers(context.Background())
	if active != "Node-2" || switchCount != 1 {
		t.Fatalf("expected fast-path watchdog failover to Node-2 within 15s tick, got active=%s switches=%d", active, switchCount)
	}
}
