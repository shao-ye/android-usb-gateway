package config

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"s8-panel/internal/uri"
)

// Manager owns reading, validating, persisting, reloading, and testing sing-box + xray configs.
type Manager struct {
	mu             sync.Mutex
	ConfigPath     string
	SingBoxBin     string
	PIDFile        string
	LogPath        string
	LogControlPath string
	MetaPath       string
	XrayBin        string
	XrayConfigPath string
	XrayPIDFile    string
	XrayLogPath    string
	OnChange       func(reason string)
	suppressNotify bool
}

const (
	DefaultLogMaxBytes  int64 = 5 * 1024 * 1024 * 1024
	DefaultLogRetention       = 72 * time.Hour
)

type LogSettings struct {
	Enabled  bool  `json:"enabled"`
	MaxBytes int64 `json:"max_bytes"`
	Bytes    int64 `json:"bytes"`
}

func (m *Manager) logControlPath() string {
	if m.LogControlPath != "" {
		return m.LogControlPath
	}
	return "/data/adb/modules/s8_gateway/s8-debug.conf"
}

func (m *Manager) loadLogSettingsUnlocked() (bool, int64) {
	enabled := false
	maxBytes := DefaultLogMaxBytes
	raw, err := os.ReadFile(m.logControlPath())
	if err != nil {
		return enabled, maxBytes
	}
	for _, line := range strings.Split(string(raw), "\n") {
		parts := strings.SplitN(strings.TrimSpace(line), "=", 2)
		if len(parts) != 2 {
			continue
		}
		switch strings.TrimSpace(parts[0]) {
		case "ENABLED":
			enabled = strings.TrimSpace(parts[1]) == "1" || strings.EqualFold(strings.TrimSpace(parts[1]), "true")
		case "MAX_BYTES":
			// Kept in the control file for readability; the total budget is fixed.
		}
	}
	return enabled, maxBytes
}

func (m *Manager) GetLogSettings() LogSettings {
	m.mu.Lock()
	defer m.mu.Unlock()
	enabled, maxBytes := m.loadLogSettingsUnlocked()
	logPath := m.LogPath
	if logPath == "" {
		logPath = "/data/local/tmp/s8-gateway.log"
	}
	bytes := cleanupLogDirectory(filepath.Dir(logPath))
	return LogSettings{Enabled: enabled, MaxBytes: maxBytes, Bytes: bytes}
}

func (m *Manager) CleanupLogs() {
	logPath := m.LogPath
	if logPath == "" {
		logPath = "/data/local/tmp/s8-gateway.log"
	}
	_ = cleanupLogDirectory(filepath.Dir(logPath))
}

func (m *Manager) SetLogEnabled(enabled bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	path := m.logControlPath()
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	tmp := path + ".tmp"
	value := "0"
	if enabled {
		value = "1"
	}
	if err := os.WriteFile(tmp, []byte("ENABLED="+value+"\nMAX_BYTES="+strconv.FormatInt(DefaultLogMaxBytes, 10)+"\n"), 0600); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	logPath := m.LogPath
	if logPath == "" {
		logPath = "/data/local/tmp/s8-gateway.log"
	}
	_ = cleanupLogDirectory(filepath.Dir(logPath))
	if m.XrayBin != "" && m.XrayConfigPath != "" {
		if _, err := os.Stat(m.XrayConfigPath); err == nil {
			if err := m.reloadXrayUnlocked(true); err != nil {
				return err
			}
		}
	}
	return m.reloadSingBoxUnlocked()
}

type logBudgetState struct {
	bytes       int64
	initialized bool
}

var logBudgets = struct {
	sync.Mutex
	states map[string]*logBudgetState
}{states: map[string]*logBudgetState{}}

func managedLogFile(name string) bool {
	base := filepath.Base(name)
	return strings.HasPrefix(base, "s8-") && strings.Contains(base, ".log")
}

func collectManagedLogFiles(dir string) []os.FileInfo {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	files := make([]os.FileInfo, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() || !managedLogFile(entry.Name()) {
			continue
		}
		info, err := entry.Info()
		if err == nil && info.Mode().IsRegular() {
			files = append(files, info)
		}
	}
	return files
}

func prepareLogBudgetLocked(dir string) int64 {
	cutoff := time.Now().Add(-DefaultLogRetention)
	files := collectManagedLogFiles(dir)
	total := int64(0)
	for _, info := range files {
		path := filepath.Join(dir, info.Name())
		if info.ModTime().Before(cutoff) {
			_ = os.Remove(path)
			continue
		}
		total += info.Size()
	}
	if total > DefaultLogMaxBytes {
		files = collectManagedLogFiles(dir)
		sort.Slice(files, func(i, j int) bool { return files[i].ModTime().Before(files[j].ModTime()) })
		for _, info := range files {
			if total <= DefaultLogMaxBytes {
				break
			}
			path := filepath.Join(dir, info.Name())
			if strings.Contains(info.Name(), ".log.") {
				_ = os.Remove(path)
			} else if file, err := os.OpenFile(path, os.O_WRONLY|os.O_TRUNC, 0644); err == nil {
				_ = file.Close()
			}
			total -= info.Size()
		}
	}
	return total
}

func cleanupLogDirectory(dir string) int64 {
	logBudgets.Lock()
	defer logBudgets.Unlock()
	state := logBudgets.states[dir]
	if state == nil {
		state = &logBudgetState{}
		logBudgets.states[dir] = state
	}
	state.bytes = prepareLogBudgetLocked(dir)
	state.initialized = true
	return state.bytes
}

func reserveLogBytes(dir string, requested int64) int64 {
	logBudgets.Lock()
	defer logBudgets.Unlock()
	state := logBudgets.states[dir]
	if state == nil {
		state = &logBudgetState{}
		logBudgets.states[dir] = state
	}
	if !state.initialized {
		state.bytes = prepareLogBudgetLocked(dir)
		state.initialized = true
	}
	available := DefaultLogMaxBytes - state.bytes
	if available <= 0 {
		return 0
	}
	if requested > available {
		requested = available
	}
	state.bytes += requested
	return requested
}

func releaseLogBytes(dir string, released int64) {
	if released <= 0 {
		return
	}
	logBudgets.Lock()
	defer logBudgets.Unlock()
	if state := logBudgets.states[dir]; state != nil {
		state.bytes -= released
		if state.bytes < 0 {
			state.bytes = 0
		}
	}
}

func rotateLogFile(path string, file **os.File, day *string) error {
	today := time.Now().Format("20060102")
	if *day == "" {
		*day = today
		return nil
	}
	if *day == today {
		return nil
	}
	if err := (*file).Close(); err != nil {
		return err
	}
	rotated := path + "." + *day
	_ = os.Remove(rotated)
	if err := os.Rename(path, rotated); err != nil && !os.IsNotExist(err) {
		return err
	}
	next, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0644)
	if err != nil {
		return err
	}
	*file = next
	*day = today
	return nil
}

type boundedLogWriter struct {
	mu   sync.Mutex
	file *os.File
	path string
	dir  string
	day  string
}

func (w *boundedLogWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if len(p) == 0 {
		return 0, nil
	}
	oldDay := w.day
	if err := rotateLogFile(w.path, &w.file, &w.day); err != nil {
		return 0, err
	}
	if oldDay != w.day {
		cleanupLogDirectory(w.dir)
	}
	allowed := reserveLogBytes(w.dir, int64(len(p)))
	if allowed <= 0 {
		return len(p), nil
	}
	written, err := w.file.Write(p[:int(allowed)])
	if written < int(allowed) {
		releaseLogBytes(w.dir, allowed-int64(written))
	}
	if err != nil {
		return written, err
	}
	return len(p), nil
}

func (w *boundedLogWriter) Close() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.file.Close()
}

func (m *Manager) openProcessLogWriter(path string) (io.Writer, func() error, error) {
	enabled, _ := m.loadLogSettingsUnlocked()
	if !enabled {
		return io.Discard, func() error { return nil }, nil
	}
	dir := filepath.Dir(path)
	cleanupLogDirectory(dir)
	file, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0644)
	if err != nil {
		return nil, nil, err
	}
	writer := &boundedLogWriter{file: file, path: path, dir: dir, day: time.Now().Format("20060102")}
	return writer, writer.Close, nil
}

func (m *Manager) notifyChange(reason string) {
	if m.OnChange != nil {
		m.OnChange(reason)
	}
}

type RuleSpec struct {
	SourceIPCIDR []string `json:"source_ip_cidr,omitempty"`
	IPCIDR       []string `json:"ip_cidr,omitempty"`
	DomainSuffix []string `json:"domain_suffix,omitempty"`
	RuleSet      []string `json:"rule_set,omitempty"`
	Outbound     string   `json:"outbound"`
	Enabled      *bool    `json:"enabled,omitempty"`
	Note         string   `json:"note,omitempty"`
}

func (r RuleSpec) IsEnabled() bool {
	return r.Enabled == nil || *r.Enabled
}

func boolPtr(v bool) *bool {
	return &v
}

type DeviceMeta struct {
	Alias string `json:"alias"`
}

type XrayNodeSpec struct {
	Protocol string         `json:"protocol,omitempty"`
	Server   string         `json:"server,omitempty"`
	Port     int            `json:"port,omitempty"`
	Outbound map[string]any `json:"outbound"`
}

type ProxyGroupSpec struct {
	Tag             string   `json:"tag"`
	Members         []string `json:"members"`
	Strategy        string   `json:"strategy,omitempty"`
	IntervalSec     int      `json:"interval_sec,omitempty"`
	FailThreshold   int      `json:"fail_threshold,omitempty"`
	CooldownSec     int      `json:"cooldown_sec,omitempty"`
	SwitchMarginPct int      `json:"switch_margin_pct,omitempty"`
	Current         string   `json:"current,omitempty"`
	LockedRegion    string   `json:"locked_region,omitempty"`
	Enabled         *bool    `json:"enabled,omitempty"`
}

func (g ProxyGroupSpec) IsEnabled() bool {
	return g.Enabled == nil || *g.Enabled
}

func (g ProxyGroupSpec) Normalized() ProxyGroupSpec {
	if g.Strategy != "latency" {
		g.Strategy = "stable"
	}
	if g.IntervalSec < 15 {
		g.IntervalSec = 60
	}
	if g.FailThreshold < 1 {
		g.FailThreshold = 2
	}
	if g.CooldownSec < 0 {
		g.CooldownSec = 300
	}
	if g.SwitchMarginPct <= 0 {
		g.SwitchMarginPct = 25
	}
	g.LockedRegion = strings.ToUpper(strings.TrimSpace(g.LockedRegion))
	if g.Enabled == nil {
		g.Enabled = boolPtr(true)
	}
	return g
}

const (
	CellularOutboundTag   = "cellular-direct"
	ManagedCellularDNSTag = "dns-cellular"
)

type CellularConfig struct {
	Enabled        bool   `json:"enabled"`
	LockHostToWiFi bool   `json:"lock_host_to_wifi"`
	Iface          string `json:"iface,omitempty"`
}

type MACBinding struct {
	MAC      string `json:"mac"`
	LastIP   string `json:"last_ip"`
	Source   string `json:"source,omitempty"`
	Outbound string `json:"outbound,omitempty"`
	Alias    string `json:"alias,omitempty"`
	Hostname string `json:"hostname,omitempty"`
}

type BlockedMAC struct {
	MAC       string `json:"mac"`
	LastIP    string `json:"last_ip,omitempty"`
	Name      string `json:"name,omitempty"`
	BlockedAt string `json:"blocked_at,omitempty"`
}

type ObservedDevice struct {
	IP       string
	MAC      string
	Source   string
	Hostname string
	Active   bool
}

type MetaStore struct {
	Devices       map[string]DeviceMeta   `json:"devices"`
	MACBindings   map[string]MACBinding   `json:"mac_bindings,omitempty"`
	BlockedMACs   map[string]BlockedMAC   `json:"blocked_macs,omitempty"`
	Ports         map[string]int          `json:"ports,omitempty"`
	XrayNodes     map[string]XrayNodeSpec `json:"xray_nodes,omitempty"`
	Rules         []RuleSpec              `json:"rules,omitempty"`
	Groups        []ProxyGroupSpec        `json:"groups,omitempty"`
	Subscriptions []SubscriptionSpec      `json:"subscriptions,omitempty"`
	TestResults   map[string]TestResult   `json:"test_results,omitempty"`
	Cellular      CellularConfig          `json:"cellular,omitempty"`
}

func (m *Manager) LoadRaw() (map[string]any, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.loadRawUnlocked()
}

func (m *Manager) loadRawUnlocked() (map[string]any, error) {
	data, err := os.ReadFile(m.ConfigPath)
	if err != nil {
		return nil, err
	}
	var cfg map[string]any
	if err := json.Unmarshal(data, &cfg); err != nil {
		return nil, err
	}
	return cfg, nil
}

func (m *Manager) LoadMeta() MetaStore {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.loadMetaUnlocked()
}

func (m *Manager) loadMetaUnlocked() MetaStore {
	ms := MetaStore{
		Devices:     map[string]DeviceMeta{},
		Ports:       map[string]int{},
		XrayNodes:   map[string]XrayNodeSpec{},
		TestResults: map[string]TestResult{},
	}
	if m.MetaPath == "" {
		return ms
	}
	data, err := os.ReadFile(m.MetaPath)
	if err != nil {
		return ms
	}
	_ = json.Unmarshal(data, &ms)
	if ms.Devices == nil {
		ms.Devices = map[string]DeviceMeta{}
	}
	if ms.Ports == nil {
		ms.Ports = map[string]int{}
	}
	if ms.XrayNodes == nil {
		ms.XrayNodes = map[string]XrayNodeSpec{}
	}
	if ms.TestResults == nil {
		ms.TestResults = map[string]TestResult{}
	}
	return ms
}

func (m *Manager) saveMetaUnlocked(ms MetaStore) error {
	if m.MetaPath == "" {
		return nil
	}
	b, err := json.MarshalIndent(ms, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(m.MetaPath, append(b, '\n'), 0600)
}

func (m *Manager) SaveDeviceAlias(key, alias string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	ms := m.loadMetaUnlocked()
	oldAlias := ms.Devices[key].Alias
	alias = strings.TrimSpace(alias)
	if alias == "" {
		delete(ms.Devices, key)
	} else {
		ms.Devices[key] = DeviceMeta{Alias: alias}
	}
	if alias != "" && net.ParseIP(key) != nil {
		cidr := key + "/32"
		for i := range ms.Rules {
			r := &ms.Rules[i]
			if len(r.SourceIPCIDR) == 1 && len(r.IPCIDR) == 0 && len(r.DomainSuffix) == 0 && len(r.RuleSet) == 0 && r.SourceIPCIDR[0] == cidr {
				if r.Note == "" || (oldAlias != "" && r.Note == oldAlias) {
					r.Note = alias
				}
			}
		}
	}
	if err := m.saveMetaUnlocked(ms); err != nil {
		return err
	}
	go m.notifyChange("device_alias")
	return nil
}

func extractRouteRules(cfg map[string]any) (rules []RuleSpec, finalOutbound string) {
	if routeMap, ok := cfg["route"].(map[string]any); ok {
		if f, ok := routeMap["final"].(string); ok {
			finalOutbound = f
		}
		if rawRules, ok := routeMap["rules"].([]any); ok {
			for _, item := range rawRules {
				rm, ok := item.(map[string]any)
				if !ok {
					continue
				}
				var spec RuleSpec
				if ob, ok := rm["outbound"].(string); ok {
					spec.Outbound = ob
				}
				spec.SourceIPCIDR = extractStringSlice(rm["source_ip_cidr"])
				spec.IPCIDR = extractStringSlice(rm["ip_cidr"])
				spec.DomainSuffix = extractStringSlice(rm["domain_suffix"])
				spec.RuleSet = extractStringSlice(rm["rule_set"])
				if (len(spec.SourceIPCIDR) > 0 || len(spec.IPCIDR) > 0 || len(spec.DomainSuffix) > 0 || len(spec.RuleSet) > 0) && spec.Outbound != "" {
					spec.Enabled = boolPtr(true)
					rules = append(rules, spec)
				}
			}
		}
	}
	return rules, finalOutbound
}

func rulesEqual(a, b []RuleSpec) bool {
	if len(a) != len(b) {
		return false
	}
	strSliceEq := func(x, y []string) bool {
		if len(x) != len(y) {
			return false
		}
		for i := range x {
			if x[i] != y[i] {
				return false
			}
		}
		return true
	}
	for i := range a {
		if a[i].Outbound != b[i].Outbound ||
			!strSliceEq(a[i].SourceIPCIDR, b[i].SourceIPCIDR) ||
			!strSliceEq(a[i].IPCIDR, b[i].IPCIDR) ||
			!strSliceEq(a[i].DomainSuffix, b[i].DomainSuffix) ||
			!strSliceEq(a[i].RuleSet, b[i].RuleSet) {
			return false
		}
	}
	return true
}

func mergeMetaRules(metaRules, activeRules []RuleSpec) []RuleSpec {
	if len(metaRules) == 0 {
		return activeRules
	}
	var enabledInMeta []RuleSpec
	for _, r := range metaRules {
		if r.IsEnabled() {
			enabledInMeta = append(enabledInMeta, r)
		}
	}
	if rulesEqual(enabledInMeta, activeRules) {
		normalized := make([]RuleSpec, len(metaRules))
		for i, r := range metaRules {
			normalized[i] = r
			normalized[i].Enabled = boolPtr(r.IsEnabled())
		}
		return normalized
	}
	return activeRules
}

func (m *Manager) ExtractSummary() (outbounds []map[string]any, rules []RuleSpec, finalOutbound string, err error) {
	cfg, err := m.LoadRaw()
	if err != nil {
		return nil, nil, "", err
	}
	if rawObs, ok := cfg["outbounds"].([]any); ok {
		for _, item := range rawObs {
			if ob, ok := item.(map[string]any); ok {
				outbounds = append(outbounds, ob)
			}
		}
	}
	activeRules, finalOutbound := extractRouteRules(cfg)
	ms := m.LoadMeta()
	if len(ms.Rules) == 0 {
		return outbounds, activeRules, finalOutbound, nil
	}
	var enabledInMeta []RuleSpec
	for _, r := range ms.Rules {
		if r.IsEnabled() {
			enabledInMeta = append(enabledInMeta, r)
		}
	}
	if rulesEqual(enabledInMeta, activeRules) {
		normalized := make([]RuleSpec, len(ms.Rules))
		for i, r := range ms.Rules {
			normalized[i] = r
			normalized[i].Enabled = boolPtr(r.IsEnabled())
		}
		return outbounds, normalized, finalOutbound, nil
	}
	merged := append([]RuleSpec(nil), activeRules...)
	for _, r := range ms.Rules {
		if !r.IsEnabled() {
			r.Enabled = boolPtr(false)
			merged = append(merged, r)
		}
	}
	return outbounds, merged, finalOutbound, nil
}

func (m *Manager) UpsertOutbounds(newObs []map[string]any, replace bool) error {
	nodes := make([]uri.ParsedNode, 0, len(newObs))
	for _, ob := range newObs {
		nodes = append(nodes, uri.ParsedNode{Outbound: ob})
	}
	return m.UpsertNodesEx(nodes, nil, replace, false)
}

// SaveOutbound creates or edits a single outbound JSON. When replace is true and oldTag is set,
// it updates the existing outbound in-place (even if "tag" was renamed) and migrates all references
// (multi-port mapping, probe cache, proxy groups, route rules, MAC bindings, and chained detours)
// instead of duplicating a second node.
func (m *Manager) SaveOutbound(ob map[string]any, replace bool, oldTag string) error {
	oldTag = strings.TrimSpace(oldTag)
	if !replace || oldTag == "" {
		return m.UpsertOutbounds([]map[string]any{ob}, replace)
	}
	newTag, _ := ob["tag"].(string)
	newTag = strings.TrimSpace(newTag)
	if newTag == "" {
		return fmt.Errorf("节点缺少 tag")
	}
	ob["tag"] = newTag

	m.mu.Lock()
	defer m.mu.Unlock()
	cfg, err := m.loadRawUnlocked()
	if err != nil {
		return err
	}
	ms := m.loadMetaUnlocked()
	existing := extractOutboundList(cfg)
	normalizeVMessOutbounds([]map[string]any{ob})

	oldIdx := -1
	for i, item := range existing {
		if t, _ := item["tag"].(string); t == oldTag {
			oldIdx = i
			break
		}
	}
	if oldIdx < 0 {
		return fmt.Errorf("未找到原节点: %s", oldTag)
	}
	if newTag != oldTag {
		if oldTag == "direct" || oldTag == CellularOutboundTag || oldTag == "auto-select" || oldTag == "manual-select" {
			return fmt.Errorf("内置出站 %s 不支持重命名", oldTag)
		}
		for i, item := range existing {
			if i != oldIdx {
				if t, _ := item["tag"].(string); t == newTag {
					return fmt.Errorf("节点名称 %q 已存在，请换一个名称", newTag)
				}
			}
		}
	}

	existing[oldIdx] = ob
	if newTag != oldTag {
		if p, ok := ms.Ports[oldTag]; ok {
			delete(ms.Ports, oldTag)
			ms.Ports[newTag] = p
		}
		if tr, ok := ms.TestResults[oldTag]; ok {
			delete(ms.TestResults, oldTag)
			tr.Tag = newTag
			ms.TestResults[newTag] = tr
		}
		if xs, ok := ms.XrayNodes[oldTag]; ok {
			delete(ms.XrayNodes, oldTag)
			ms.XrayNodes[newTag] = xs
		}
		for i := range ms.Groups {
			for j, mem := range ms.Groups[i].Members {
				if mem == oldTag {
					ms.Groups[i].Members[j] = newTag
				}
			}
			if ms.Groups[i].Current == oldTag {
				ms.Groups[i].Current = newTag
			}
		}
		for i := range ms.Rules {
			if ms.Rules[i].Outbound == oldTag {
				ms.Rules[i].Outbound = newTag
			}
		}
		for mac, b := range ms.MACBindings {
			if b.Outbound == oldTag {
				b.Outbound = newTag
				ms.MACBindings[mac] = b
			}
		}
		if routeMap, ok := cfg["route"].(map[string]any); ok {
			if f, _ := routeMap["final"].(string); f == oldTag {
				routeMap["final"] = newTag
			}
			for _, rm := range extractMapSlice(routeMap["rules"]) {
				if rOb, _ := rm["outbound"].(string); rOb == oldTag {
					rm["outbound"] = newTag
				}
			}
		}
		for _, item := range existing {
			if d, _ := item["detour"].(string); strings.TrimSpace(d) == oldTag {
				item["detour"] = newTag
			}
		}
	}
	cfg["outbounds"] = existing
	return m.applyConfigWithSyncUnlocked(cfg, ms)
}

// UpsertNodesEx adds or updates sing-box / xray-xhttp nodes with optional explicit ports or auto-port allocation.
func (m *Manager) UpsertNodesEx(newNodes []uri.ParsedNode, reqPorts []int, replace bool, autoPort bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	cfg, err := m.loadRawUnlocked()
	if err != nil {
		return err
	}
	ms := m.loadMetaUnlocked()
	existing := extractOutboundList(cfg)
	indexByTag := map[string]int{}
	for i, ob := range existing {
		if t, _ := ob["tag"].(string); t != "" {
			indexByTag[t] = i
		}
	}
	usedPorts := map[int]string{}
	for tag, p := range ms.Ports {
		if p > 0 {
			usedPorts[p] = tag
		}
	}
	nextFreePort := func() int {
		for p := 20001; p <= 29999; p++ {
			if !isReservedPort(p) && usedPorts[p] == "" {
				return p
			}
		}
		return 0
	}

	seenInBatch := map[string]bool{}
	for i, n := range newNodes {
		ob := n.Outbound
		normalizeVMessOutbounds([]map[string]any{ob})
		tag, _ := ob["tag"].(string)
		if tag == "" {
			return fmt.Errorf("节点缺少 tag")
		}
		if idx, ok := indexByTag[tag]; ok && replace && !seenInBatch[tag] {
			existing[idx] = ob
		} else {
			if _, exists := indexByTag[tag]; exists || seenInBatch[tag] {
				base := tag
				num := 2
				for {
					candidate := fmt.Sprintf("%s-%d", base, num)
					if _, used := indexByTag[candidate]; !used && !seenInBatch[candidate] {
						tag = candidate
						ob["tag"] = tag
						break
					}
					num++
				}
			}
			indexByTag[tag] = len(existing)
			existing = append(existing, ob)
		}
		seenInBatch[tag] = true

		if n.XrayOutbound != nil {
			ms.XrayNodes[tag] = XrayNodeSpec{
				Protocol: n.Protocol,
				Server:   n.Server,
				Port:     n.ServerPort,
				Outbound: n.XrayOutbound,
			}
		} else {
			delete(ms.XrayNodes, tag)
		}

		wantPort := 0
		if i < len(reqPorts) && reqPorts[i] > 0 {
			wantPort = reqPorts[i]
		} else if autoPort && ms.Ports[tag] == 0 {
			wantPort = nextFreePort()
		}
		if wantPort > 0 {
			if isReservedPort(wantPort) || wantPort < 1024 || wantPort > 65535 {
				return fmt.Errorf("节点 %s 端口 %d 无效或为保留端口", tag, wantPort)
			}
			if owner := usedPorts[wantPort]; owner != "" && owner != tag {
				return fmt.Errorf("端口 %d 已被节点 %s 占用", wantPort, owner)
			}
			if oldP := ms.Ports[tag]; oldP > 0 && oldP != wantPort {
				delete(usedPorts, oldP)
			}
			ms.Ports[tag] = wantPort
			usedPorts[wantPort] = tag
		}
	}
	cfg["outbounds"] = existing
	return m.applyConfigWithSyncUnlocked(cfg, ms)
}

func (m *Manager) DeleteOutbound(tag string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if tag == "direct" || tag == CellularOutboundTag || tag == "auto-select" || tag == "manual-select" {
		return fmt.Errorf("内置出站 %s 不可删除", tag)
	}
	cfg, err := m.loadRawUnlocked()
	if err != nil {
		return err
	}
	ms := m.loadMetaUnlocked()
	existing := extractOutboundList(cfg)
	var filtered []map[string]any
	removed := false
	for _, ob := range existing {
		if t, _ := ob["tag"].(string); t == tag {
			removed = true
			continue
		}
		filtered = append(filtered, ob)
	}
	if !removed {
		return fmt.Errorf("未找到节点: %s", tag)
	}
	delete(ms.Ports, tag)
	delete(ms.XrayNodes, tag)
	fallback := "direct"
	for _, ob := range filtered {
		t, _ := ob["tag"].(string)
		tp, _ := ob["type"].(string)
		if t != "" && tp != "direct" && tp != "block" && tp != "selector" && tp != "urltest" {
			fallback = t
			break
		}
	}
	if routeMap, ok := cfg["route"].(map[string]any); ok {
		if f, _ := routeMap["final"].(string); f == tag {
			routeMap["final"] = fallback
		}
		if rawRules, ok := routeMap["rules"].([]any); ok {
			for _, item := range rawRules {
				if rm, ok := item.(map[string]any); ok {
					if ob, _ := rm["outbound"].(string); ob == tag {
						rm["outbound"] = fallback
					}
				}
			}
		}
	}
	for i := range ms.Rules {
		if ms.Rules[i].Outbound == tag {
			ms.Rules[i].Outbound = fallback
		}
	}
	for mac, b := range ms.MACBindings {
		if b.Outbound == tag {
			b.Outbound = fallback
			ms.MACBindings[mac] = b
		}
	}
	for i := range ms.Groups {
		var kept []string
		for _, mem := range ms.Groups[i].Members {
			if mem != tag {
				kept = append(kept, mem)
			}
		}
		ms.Groups[i].Members = kept
		if ms.Groups[i].Current == tag {
			if len(kept) > 0 {
				ms.Groups[i].Current = kept[0]
			} else {
				ms.Groups[i].Current = "direct"
			}
		}
	}
	for _, ob := range filtered {
		if d, _ := ob["detour"].(string); strings.TrimSpace(d) == tag {
			delete(ob, "detour")
		}
	}
	cfg["outbounds"] = filtered
	return m.applyConfigWithSyncUnlocked(cfg, ms)
}

// SetOutboundDetour sets or clears the dialer proxy ("detour") on a single outbound for chained proxying.
func (m *Manager) SetOutboundDetour(tag, detour string) error {
	tag = strings.TrimSpace(tag)
	detour = strings.TrimSpace(detour)
	if tag == "" {
		return fmt.Errorf("节点名称不能为空")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	cfg, err := m.loadRawUnlocked()
	if err != nil {
		return err
	}
	ms := m.loadMetaUnlocked()
	obs := extractOutboundList(cfg)
	var target map[string]any
	for _, ob := range obs {
		if t, _ := ob["tag"].(string); t == tag {
			target = ob
			break
		}
	}
	if target == nil {
		return fmt.Errorf("未找到节点: %s", tag)
	}
	tp, _ := target["type"].(string)
	if tag == "direct" || tag == CellularOutboundTag || tp == "direct" || tp == "block" || tp == "dns" || tp == "selector" || tp == "urltest" {
		return fmt.Errorf("节点 %s（%s）不支持设置前置代理", tag, tp)
	}
	if _, isXray := ms.XrayNodes[tag]; isXray {
		return fmt.Errorf("Xray 承载节点 %s 暂不支持作为链式落地节点（可作为前置节点使用）", tag)
	}
	if detour == "" {
		delete(target, "detour")
	} else {
		target["detour"] = detour
		delete(target, "bind_interface")
	}
	cfg["outbounds"] = obs
	return m.applyConfigWithSyncUnlocked(cfg, ms)
}

// validateAndSanitizeDetours verifies all outbound detour references exist, are allowed, have no cycles,
// and never conflict with bind_interface (which sing-box rejects alongside detour).
func validateAndSanitizeDetours(obs []map[string]any, xrayNodes map[string]XrayNodeSpec) error {
	byTag := map[string]map[string]any{}
	for _, ob := range obs {
		if t, _ := ob["tag"].(string); t != "" {
			byTag[t] = ob
		}
	}
	for _, ob := range obs {
		tag, _ := ob["tag"].(string)
		rawDetour, hasDetour := ob["detour"]
		if !hasDetour {
			continue
		}
		detour, _ := rawDetour.(string)
		detour = strings.TrimSpace(detour)
		if detour == "" {
			delete(ob, "detour")
			continue
		}
		ob["detour"] = detour
		tp, _ := ob["type"].(string)
		if tag == "direct" || tag == CellularOutboundTag || tp == "direct" || tp == "block" || tp == "dns" || tp == "selector" || tp == "urltest" {
			return fmt.Errorf("节点 %s（%s）不支持配置 detour 前置代理", tag, tp)
		}
		if _, isXray := xrayNodes[tag]; isXray {
			return fmt.Errorf("Xray 节点 %s 暂不支持配置 detour 前置代理（可作为其他节点的前置代理）", tag)
		}
		if detour == tag {
			return fmt.Errorf("节点 %s 的前置代理不能指向自身", tag)
		}
		up, ok := byTag[detour]
		if !ok {
			return fmt.Errorf("节点 %s 指向的前置代理 %q 不存在", tag, detour)
		}
		upType, _ := up["type"].(string)
		if upType == "block" || upType == "dns" {
			return fmt.Errorf("节点 %s 的前置代理不能为 %s（%s）", tag, detour, upType)
		}
		// sing-box forbids bind_interface together with detour on the same outbound.
		delete(ob, "bind_interface")
	}

	// Cycle detection (following both direct detour edges and selector/urltest member edges).
	const (
		unvisited = 0
		visiting  = 1
		visited   = 2
	)
	color := map[string]int{}
	var dfs func(cur string) error
	dfs = func(cur string) error {
		color[cur] = visiting
		ob := byTag[cur]
		if ob != nil {
			if d, _ := ob["detour"].(string); d != "" {
				if color[d] == visiting {
					return fmt.Errorf("检测到链式代理循环引用: %s -> %s", cur, d)
				}
				if color[d] == unvisited {
					if err := dfs(d); err != nil {
						return err
					}
				}
			}
			tp, _ := ob["type"].(string)
			if tp == "selector" || tp == "urltest" {
				for _, mem := range extractStringSlice(ob["outbounds"]) {
					if byTag[mem] == nil {
						continue
					}
					if color[mem] == visiting {
						return fmt.Errorf("检测到链式代理与代理组循环引用: %s -> %s", cur, mem)
					}
					if color[mem] == unvisited {
						if err := dfs(mem); err != nil {
							return err
						}
					}
				}
			}
		}
		color[cur] = visited
		return nil
	}
	for _, ob := range obs {
		tag, _ := ob["tag"].(string)
		if tag == "" || color[tag] != unvisited {
			continue
		}
		if err := dfs(tag); err != nil {
			return err
		}
	}
	return nil
}

// SaveGroup creates or updates a custom selector proxy group and syncs it into sing-box outbounds.
func (m *Manager) SaveGroup(spec ProxyGroupSpec, oldTag string) error {
	spec.Tag = strings.TrimSpace(spec.Tag)
	if spec.Tag == "" {
		return fmt.Errorf("代理组名称不能为空")
	}
	if spec.Tag == "direct" || spec.Tag == "block" || spec.Tag == "manual-select" || spec.Tag == "auto-select" {
		return fmt.Errorf("代理组名称不能使用保留名 %q", spec.Tag)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	cfg, err := m.loadRawUnlocked()
	if err != nil {
		return err
	}
	ms := m.loadMetaUnlocked()
	validNode := map[string]bool{}
	existingOutbounds := extractOutboundList(cfg)
	customGroupTags := map[string]bool{}
	for _, g := range ms.Groups {
		customGroupTags[g.Tag] = true
	}
	for _, ob := range existingOutbounds {
		t, _ := ob["tag"].(string)
		tp, _ := ob["type"].(string)
		if t == "" {
			continue
		}
		if t == spec.Tag && t != oldTag && !customGroupTags[t] {
			return fmt.Errorf("名称 %q 已被普通节点占用", spec.Tag)
		}
		if tp != "selector" && tp != "urltest" && tp != "block" {
			validNode[t] = true
		}
	}
	var members []string
	seen := map[string]bool{}
	for _, mem := range spec.Members {
		mem = strings.TrimSpace(mem)
		if mem != "" && validNode[mem] && !seen[mem] {
			seen[mem] = true
			members = append(members, mem)
		}
	}
	if len(members) == 0 {
		return fmt.Errorf("代理组至少需要包含 1 个有效节点")
	}
	spec.Members = members
	spec = spec.Normalized()
	if spec.Current == "" || !seen[spec.Current] {
		spec.Current = members[0]
	}

	idx := -1
	for i, g := range ms.Groups {
		if g.Tag == spec.Tag || (oldTag != "" && g.Tag == oldTag) {
			idx = i
			break
		}
	}
	if idx >= 0 {
		ms.Groups[idx] = spec
	} else {
		ms.Groups = append(ms.Groups, spec)
	}

	// Rename references if oldTag changed
	if oldTag != "" && oldTag != spec.Tag {
		if p, ok := ms.Ports[oldTag]; ok && p > 0 {
			ms.Ports[spec.Tag] = p
			delete(ms.Ports, oldTag)
		}
		if tr, ok := ms.TestResults[oldTag]; ok {
			tr.Tag = spec.Tag
			ms.TestResults[spec.Tag] = tr
			delete(ms.TestResults, oldTag)
		}
		for i := range ms.Rules {
			if ms.Rules[i].Outbound == oldTag {
				ms.Rules[i].Outbound = spec.Tag
			}
		}
		if routeMap, ok := cfg["route"].(map[string]any); ok {
			if f, _ := routeMap["final"].(string); f == oldTag {
				routeMap["final"] = spec.Tag
			}
			for _, rm := range extractMapSlice(routeMap["rules"]) {
				if ob, _ := rm["outbound"].(string); ob == oldTag {
					rm["outbound"] = spec.Tag
				}
			}
		}
		var cleanedObs []map[string]any
		for _, ob := range existingOutbounds {
			if t, _ := ob["tag"].(string); t == oldTag {
				continue
			}
			cleanedObs = append(cleanedObs, ob)
		}
		cfg["outbounds"] = cleanedObs
	}
	return m.applyConfigWithSyncUnlocked(cfg, ms)
}

// DeleteGroup removes a custom proxy group and falls back any rules/final referencing it.
func (m *Manager) DeleteGroup(tag string) error {
	tag = strings.TrimSpace(tag)
	m.mu.Lock()
	defer m.mu.Unlock()
	cfg, err := m.loadRawUnlocked()
	if err != nil {
		return err
	}
	ms := m.loadMetaUnlocked()
	var nextGroups []ProxyGroupSpec
	found := false
	for _, g := range ms.Groups {
		if g.Tag == tag {
			found = true
			continue
		}
		nextGroups = append(nextGroups, g)
	}
	if !found {
		return fmt.Errorf("未找到代理组: %s", tag)
	}
	ms.Groups = nextGroups

	existing := extractOutboundList(cfg)
	var filtered []map[string]any
	fallback := "direct"
	for _, ob := range existing {
		t, _ := ob["tag"].(string)
		tp, _ := ob["type"].(string)
		if t == tag {
			continue
		}
		filtered = append(filtered, ob)
		if fallback == "direct" && t != "" && tp != "direct" && tp != "block" && tp != "selector" && tp != "urltest" {
			fallback = t
		}
	}
	for i := range ms.Rules {
		if ms.Rules[i].Outbound == tag {
			ms.Rules[i].Outbound = fallback
		}
	}
	for mac, b := range ms.MACBindings {
		if b.Outbound == tag {
			b.Outbound = fallback
			ms.MACBindings[mac] = b
		}
	}
	if routeMap, ok := cfg["route"].(map[string]any); ok {
		if f, _ := routeMap["final"].(string); f == tag {
			routeMap["final"] = fallback
		}
		for _, rm := range extractMapSlice(routeMap["rules"]) {
			if ob, _ := rm["outbound"].(string); ob == tag {
				rm["outbound"] = fallback
			}
		}
	}
	for _, ob := range filtered {
		if d, _ := ob["detour"].(string); strings.TrimSpace(d) == tag {
			delete(ob, "detour")
		}
	}
	cfg["outbounds"] = filtered
	return m.applyConfigWithSyncUnlocked(cfg, ms)
}

// SetGroupCurrent updates a group's persisted active member in metadata and sing-box default (without restarting).
func (m *Manager) SetGroupCurrent(tag, member string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	ms := m.loadMetaUnlocked()
	updated := false
	for i := range ms.Groups {
		if ms.Groups[i].Tag == tag {
			ms.Groups[i].Current = member
			updated = true
			break
		}
	}
	if !updated {
		return fmt.Errorf("未找到代理组: %s", tag)
	}
	return m.saveMetaUnlocked(ms)
}

// SetNodePort assigns or clears (port=0) a mixed (SOCKS5+HTTP) listen port for an outbound tag.
func (m *Manager) SetNodePort(tag string, port int) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	cfg, err := m.loadRawUnlocked()
	if err != nil {
		return err
	}
	ms := m.loadMetaUnlocked()
	found := false
	for _, ob := range extractOutboundList(cfg) {
		if t, _ := ob["tag"].(string); t == tag {
			found = true
			break
		}
	}
	if !found {
		return fmt.Errorf("未找到节点: %s", tag)
	}
	if port == 0 {
		delete(ms.Ports, tag)
		return m.applyConfigWithSyncUnlocked(cfg, ms)
	}
	if port < 1024 || port > 65535 || isReservedPort(port) {
		return fmt.Errorf("端口 %d 无效或为系统保留端口 (支持 1024-65535)", port)
	}
	for otherTag, p := range ms.Ports {
		if otherTag != tag && p == port {
			return fmt.Errorf("端口 %d 已被节点 %q 占用", port, otherTag)
		}
	}
	ms.Ports[tag] = port
	return m.applyConfigWithSyncUnlocked(cfg, ms)
}

// AssignNextFreePort allocates the first available port >= basePort for tag (or returns its existing port).
func (m *Manager) AssignNextFreePort(tag string, basePort int) (int, error) {
	if basePort < 1024 || basePort > 60000 {
		basePort = 20001
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	cfg, err := m.loadRawUnlocked()
	if err != nil {
		return 0, err
	}
	ms := m.loadMetaUnlocked()
	found := false
	for _, ob := range extractOutboundList(cfg) {
		if t, _ := ob["tag"].(string); t == tag {
			found = true
			break
		}
	}
	if !found {
		return 0, fmt.Errorf("未找到节点: %s", tag)
	}
	if existing := ms.Ports[tag]; existing > 0 {
		return existing, nil
	}
	used := map[int]bool{}
	for _, p := range ms.Ports {
		if p > 0 {
			used[p] = true
		}
	}
	for p := basePort; p <= 65535; p++ {
		if !isReservedPort(p) && !used[p] {
			ms.Ports[tag] = p
			if err := m.applyConfigWithSyncUnlocked(cfg, ms); err != nil {
				return 0, err
			}
			return p, nil
		}
	}
	return 0, fmt.Errorf("可用端口不足")
}

// AutoAssignPorts assigns sequential mixed ports starting at basePort to proxy nodes.
func (m *Manager) AutoAssignPorts(basePort int, reassignAll bool) error {
	if basePort < 1024 || basePort > 60000 {
		basePort = 20001
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	cfg, err := m.loadRawUnlocked()
	if err != nil {
		return err
	}
	ms := m.loadMetaUnlocked()
	if reassignAll {
		ms.Ports = map[string]int{}
	}
	used := map[int]bool{}
	for _, p := range ms.Ports {
		if p > 0 {
			used[p] = true
		}
	}
	cur := basePort
	nextPort := func() int {
		for cur <= 65535 {
			p := cur
			cur++
			if !isReservedPort(p) && !used[p] {
				used[p] = true
				return p
			}
		}
		return 0
	}
	for _, ob := range extractOutboundList(cfg) {
		tag, _ := ob["tag"].(string)
		tp, _ := ob["type"].(string)
		if tag == "" || tp == "direct" || tp == "block" || tp == "urltest" || tag == "auto-select" || tag == "manual-select" {
			continue
		}
		if ms.Ports[tag] > 0 {
			continue
		}
		p := nextPort()
		if p == 0 {
			return fmt.Errorf("可用端口不足")
		}
		ms.Ports[tag] = p
	}
	return m.applyConfigWithSyncUnlocked(cfg, ms)
}

func retainedRouteRules(route map[string]any) []map[string]any {
	var retained []map[string]any
	for _, rule := range extractMapSlice(route["rules"]) {
		outbound, _ := rule["outbound"].(string)
		if outbound == "" || (rule["source_ip_cidr"] == nil && rule["ip_cidr"] == nil && rule["domain_suffix"] == nil && rule["rule_set"] == nil) {
			retained = append(retained, rule)
		}
	}
	return retained
}

func (m *Manager) SaveRules(rules []RuleSpec, finalOutbound string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	cfg, err := m.loadRawUnlocked()
	if err != nil {
		return err
	}
	obs := extractOutboundList(cfg)
	validTags := map[string]bool{}
	for _, ob := range obs {
		if t, _ := ob["tag"].(string); t != "" {
			validTags[t] = true
		}
	}
	if !validTags[finalOutbound] {
		return fmt.Errorf("默认出口 %q 不存在", finalOutbound)
	}
	routeMap, ok := cfg["route"].(map[string]any)
	if !ok {
		routeMap = map[string]any{"auto_detect_interface": true}
	}
	// Preserve system rules (e.g. hijack-dns, sniff, mixed-*, s8-local-tproxy) that are not user IP/domain rules.
	built := retainedRouteRules(routeMap)
	var savedMetaRules []RuleSpec
	for _, r := range rules {
		if !validTags[r.Outbound] {
			return fmt.Errorf("规则引用了不存在的出口 %q", r.Outbound)
		}
		cleanedSrc, err := cleanCIDRs(r.SourceIPCIDR)
		if err != nil {
			return err
		}
		cleanedDst, err := cleanCIDRs(r.IPCIDR)
		if err != nil {
			return err
		}
		cleanedDom, err := cleanDomainSuffixes(r.DomainSuffix)
		if err != nil {
			return err
		}
		cleanedRS, err := cleanRuleSets(r.RuleSet)
		if err != nil {
			return err
		}
		if len(cleanedSrc) == 0 && len(cleanedDst) == 0 && len(cleanedDom) == 0 && len(cleanedRS) == 0 {
			continue
		}
		enabled := r.IsEnabled()
		savedMetaRules = append(savedMetaRules, RuleSpec{
			SourceIPCIDR: cleanedSrc,
			IPCIDR:       cleanedDst,
			DomainSuffix: cleanedDom,
			RuleSet:      cleanedRS,
			Outbound:     r.Outbound,
			Enabled:      boolPtr(enabled),
			Note:         strings.TrimSpace(r.Note),
		})
		if !enabled {
			continue
		}
		entry := map[string]any{
			"action":   "route",
			"outbound": r.Outbound,
		}
		if len(cleanedSrc) > 0 {
			entry["source_ip_cidr"] = cleanedSrc
		}
		if len(cleanedDst) > 0 {
			entry["ip_cidr"] = cleanedDst
		}
		if len(cleanedDom) > 0 {
			entry["domain_suffix"] = cleanedDom
		}
		if len(cleanedRS) > 0 {
			entry["rule_set"] = cleanedRS
		}
		built = append(built, entry)
	}
	routeMap["rules"] = built
	routeMap["final"] = finalOutbound
	cfg["route"] = routeMap
	ms := m.loadMetaUnlocked()
	ms.Rules = savedMetaRules
	return m.applyConfigWithSyncUnlocked(cfg, ms)
}

func extractStringSlice(v any) []string {
	raw, ok := v.([]any)
	if !ok {
		if s, ok2 := v.([]string); ok2 {
			return append([]string(nil), s...)
		}
		return nil
	}
	var out []string
	for _, item := range raw {
		if s, ok := item.(string); ok {
			out = append(out, s)
		}
	}
	return out
}

func cleanCIDRs(raw []string) ([]string, error) {
	var cleaned []string
	for _, c := range raw {
		c = strings.TrimSpace(c)
		if c == "" {
			continue
		}
		if !strings.Contains(c, "/") {
			c += "/32"
		}
		if _, _, err := net.ParseCIDR(c); err != nil {
			return nil, fmt.Errorf("无效 IP/CIDR: %q", c)
		}
		cleaned = append(cleaned, c)
	}
	return cleaned, nil
}

func cleanDomainSuffixes(raw []string) ([]string, error) {
	var cleaned []string
	for _, d := range raw {
		d = strings.ToLower(strings.TrimSpace(d))
		if d == "" {
			continue
		}
		d = strings.TrimPrefix(d, "*.")
		d = strings.TrimPrefix(d, ".")
		d = strings.TrimSuffix(d, ".")
		if d == "" || strings.ContainsAny(d, " \t\r\n/:*") || !strings.Contains(d, ".") {
			return nil, fmt.Errorf("无效域名后缀: %q", d)
		}
		cleaned = append(cleaned, d)
	}
	return cleaned, nil
}

var validRuleSetTagRe = regexp.MustCompile(`^[a-zA-Z0-9_-]+$`)

func cleanRuleSets(raw []string) ([]string, error) {
	var cleaned []string
	seen := map[string]bool{}
	for _, s := range raw {
		s = strings.TrimSpace(s)
		s = strings.TrimSuffix(s, ".srs")
		if s == "" {
			continue
		}
		if !validRuleSetTagRe.MatchString(s) {
			return nil, fmt.Errorf("无效规则集名称: %q (仅支持字母、数字、-、_)", s)
		}
		if !seen[s] {
			seen[s] = true
			cleaned = append(cleaned, s)
		}
	}
	return cleaned, nil
}

// AssignDevice routes a single client IP (/32) to the chosen outbound, updating or inserting after destination rules.
func (m *Manager) AssignDevice(ipStr, outbound string) error {
	return m.AssignDeviceWithNote(ipStr, outbound, "")
}

// AssignDeviceWithNote routes a single client IP (/32) to the chosen outbound and fills defaultNote if the rule has no note yet.
func (m *Manager) AssignDeviceWithNote(ipStr, outbound, defaultNote string) error {
	ipStr = strings.TrimSpace(ipStr)
	defaultNote = strings.TrimSpace(defaultNote)
	if net.ParseIP(ipStr) == nil {
		return fmt.Errorf("无效 IP 地址: %q", ipStr)
	}
	if defaultNote == "" {
		ms := m.LoadMeta()
		if dm, ok := ms.Devices[ipStr]; ok && strings.TrimSpace(dm.Alias) != "" {
			defaultNote = strings.TrimSpace(dm.Alias)
		} else {
			for _, b := range ms.MACBindings {
				if b.LastIP == ipStr {
					defaultNote = firstNonEmpty(b.Alias, b.Hostname)
					break
				}
			}
		}
	}
	cidr := ipStr + "/32"
	_, rules, finalOb, err := m.ExtractSummary()
	if err != nil {
		return err
	}
	updated := false
	var nextRules []RuleSpec
	for _, r := range rules {
		if len(r.SourceIPCIDR) == 1 && len(r.IPCIDR) == 0 && len(r.DomainSuffix) == 0 && len(r.RuleSet) == 0 && r.SourceIPCIDR[0] == cidr {
			if !updated {
				note := r.Note
				if strings.TrimSpace(note) == "" {
					note = defaultNote
				}
				nextRules = append(nextRules, RuleSpec{SourceIPCIDR: []string{cidr}, Outbound: outbound, Enabled: boolPtr(true), Note: note})
				updated = true
			}
			continue
		}
		nextRules = append(nextRules, r)
	}
	if !updated {
		insertIdx := 0
		for insertIdx < len(nextRules) && (len(nextRules[insertIdx].IPCIDR) > 0 || len(nextRules[insertIdx].DomainSuffix) > 0 || len(nextRules[insertIdx].RuleSet) > 0) && len(nextRules[insertIdx].SourceIPCIDR) == 0 {
			insertIdx++
		}
		newRule := RuleSpec{SourceIPCIDR: []string{cidr}, Outbound: outbound, Enabled: boolPtr(true), Note: defaultNote}
		withInserted := make([]RuleSpec, 0, len(nextRules)+1)
		withInserted = append(withInserted, nextRules[:insertIdx]...)
		withInserted = append(withInserted, newRule)
		withInserted = append(withInserted, nextRules[insertIdx:]...)
		nextRules = withInserted
	}
	return m.SaveRules(nextRules, finalOb)
}

// RemoveDevice deletes a device's dedicated /32 source_ip_cidr rule, saved alias, and any MAC binding for ipStr.
func (m *Manager) RemoveDevice(ipStr string) error {
	ipStr = strings.TrimSpace(ipStr)
	if net.ParseIP(ipStr) == nil {
		return fmt.Errorf("无效 IP 地址: %q", ipStr)
	}
	cidr := ipStr + "/32"
	m.mu.Lock()
	defer m.mu.Unlock()
	cfg, err := m.loadRawUnlocked()
	if err != nil {
		return err
	}
	ms := m.loadMetaUnlocked()
	activeRules, finalOb := extractRouteRules(cfg)
	rules := mergeMetaRules(ms.Rules, activeRules)

	rulesChanged := false
	var kept []RuleSpec
	for _, r := range rules {
		if len(r.SourceIPCIDR) == 1 && len(r.IPCIDR) == 0 && len(r.DomainSuffix) == 0 && len(r.RuleSet) == 0 && r.SourceIPCIDR[0] == cidr {
			rulesChanged = true
			continue
		}
		kept = append(kept, r)
	}

	metaChanged := false
	if _, ok := ms.Devices[ipStr]; ok {
		delete(ms.Devices, ipStr)
		metaChanged = true
	}
	for mac, b := range ms.MACBindings {
		if b.LastIP == ipStr {
			delete(ms.MACBindings, mac)
			metaChanged = true
		}
	}

	if rulesChanged {
		routeMap, ok := cfg["route"].(map[string]any)
		if !ok {
			routeMap = map[string]any{"auto_detect_interface": true}
		}
		built := retainedRouteRules(routeMap)
		var savedMetaRules []RuleSpec
		for _, r := range kept {
			enabled := r.IsEnabled()
			savedMetaRules = append(savedMetaRules, RuleSpec{
				SourceIPCIDR: r.SourceIPCIDR,
				IPCIDR:       r.IPCIDR,
				DomainSuffix: r.DomainSuffix,
				RuleSet:      r.RuleSet,
				Outbound:     r.Outbound,
				Enabled:      boolPtr(enabled),
				Note:         r.Note,
			})
			if !enabled {
				continue
			}
			entry := map[string]any{
				"action":   "route",
				"outbound": r.Outbound,
			}
			if len(r.SourceIPCIDR) > 0 {
				entry["source_ip_cidr"] = r.SourceIPCIDR
			}
			if len(r.IPCIDR) > 0 {
				entry["ip_cidr"] = r.IPCIDR
			}
			if len(r.DomainSuffix) > 0 {
				entry["domain_suffix"] = r.DomainSuffix
			}
			if len(r.RuleSet) > 0 {
				entry["rule_set"] = r.RuleSet
			}
			built = append(built, entry)
		}
		routeMap["rules"] = built
		if finalOb != "" {
			routeMap["final"] = finalOb
		}
		cfg["route"] = routeMap
		ms.Rules = savedMetaRules
		return m.applyConfigWithSyncUnlocked(cfg, ms)
	}
	if metaChanged {
		return m.saveMetaUnlocked(ms)
	}
	return nil
}

// ListBlockedMACs returns all blocked hotspot MAC entries sorted by MAC.
func (m *Manager) ListBlockedMACs() []BlockedMAC {
	ms := m.LoadMeta()
	out := make([]BlockedMAC, 0, len(ms.BlockedMACs))
	for _, b := range ms.BlockedMACs {
		out = append(out, b)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].MAC < out[j].MAC })
	return out
}

func (m *Manager) writeBlockedMACsFileUnlocked(ms MetaStore) {
	if m.ConfigPath == "" {
		return
	}
	p := filepath.Join(filepath.Dir(m.ConfigPath), "s8-blocked-macs.txt")
	var macs []string
	for mac := range ms.BlockedMACs {
		if nm := normalizeMAC(mac); nm != "" {
			macs = append(macs, nm)
		}
	}
	sort.Strings(macs)
	if len(macs) == 0 {
		_ = os.Remove(p)
		return
	}
	_ = os.WriteFile(p, []byte(strings.Join(macs, "\n")+"\n"), 0644)
}

// BlockMAC persists a hotspot client MAC to the blacklist and updates s8-blocked-macs.txt.
func (m *Manager) BlockMAC(mac, lastIP, name string) (BlockedMAC, error) {
	nm := normalizeMAC(mac)
	if nm == "" {
		return BlockedMAC{}, fmt.Errorf("无效 MAC 地址: %q", mac)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	ms := m.loadMetaUnlocked()
	if ms.BlockedMACs == nil {
		ms.BlockedMACs = map[string]BlockedMAC{}
	}
	entry := BlockedMAC{
		MAC:       nm,
		LastIP:    strings.TrimSpace(lastIP),
		Name:      strings.TrimSpace(name),
		BlockedAt: time.Now().Format("2006-01-02 15:04:05"),
	}
	ms.BlockedMACs[nm] = entry
	m.writeBlockedMACsFileUnlocked(ms)
	if err := m.saveMetaUnlocked(ms); err != nil {
		return BlockedMAC{}, err
	}
	return entry, nil
}

// UnblockMAC removes a MAC from the hotspot blacklist and updates s8-blocked-macs.txt.
func (m *Manager) UnblockMAC(mac string) error {
	nm := normalizeMAC(mac)
	if nm == "" {
		return fmt.Errorf("无效 MAC 地址: %q", mac)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	ms := m.loadMetaUnlocked()
	if ms.BlockedMACs != nil {
		delete(ms.BlockedMACs, nm)
	}
	m.writeBlockedMACsFileUnlocked(ms)
	return m.saveMetaUnlocked(ms)
}

func normalizeMAC(mac string) string {
	mac = strings.ToLower(strings.TrimSpace(mac))
	if mac == "" || mac == "00:00:00:00:00:00" {
		return ""
	}
	if _, err := net.ParseMAC(mac); err != nil {
		return ""
	}
	return mac
}

// BindDeviceMAC persists a MAC -> (LastIP, Outbound, Alias, Hostname) association so IP changes can be tracked automatically.
func (m *Manager) BindDeviceMAC(mac, ipStr, outbound, alias, hostname string) error {
	mac = normalizeMAC(mac)
	ipStr = strings.TrimSpace(ipStr)
	if mac == "" || net.ParseIP(ipStr) == nil {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	ms := m.loadMetaUnlocked()
	if ms.MACBindings == nil {
		ms.MACBindings = map[string]MACBinding{}
	}
	b := ms.MACBindings[mac]
	b.MAC = mac
	b.LastIP = ipStr
	if strings.TrimSpace(outbound) != "" {
		b.Outbound = strings.TrimSpace(outbound)
	}
	if strings.TrimSpace(alias) != "" {
		b.Alias = strings.TrimSpace(alias)
	}
	if strings.TrimSpace(hostname) != "" {
		b.Hostname = strings.TrimSpace(hostname)
	}
	ms.MACBindings[mac] = b
	return m.saveMetaUnlocked(ms)
}

// SyncObservedDevices reconciles observed (MAC, IP) pairs with persisted MAC bindings.
// If a MAC with an assigned /32 rule reappears at a new IP (e.g. after DHCP lease change or hotspot restart),
// its /32 route rule, DNS detour, and device alias are atomically migrated to the new IP.
func (m *Manager) SyncObservedDevices(observed []ObservedDevice) ([]string, error) {
	if len(observed) == 0 {
		return nil, nil
	}
	activeIPsByMAC := map[string]map[string]bool{}
	activeMACByIP := map[string]string{}
	obsByMAC := map[string]ObservedDevice{}
	for _, o := range observed {
		mac := normalizeMAC(o.MAC)
		ip := strings.TrimSpace(o.IP)
		if mac == "" || net.ParseIP(ip) == nil {
			continue
		}
		o.MAC = mac
		o.IP = ip
		if o.Active {
			if activeIPsByMAC[mac] == nil {
				activeIPsByMAC[mac] = map[string]bool{}
			}
			activeIPsByMAC[mac][ip] = true
			activeMACByIP[ip] = mac
		}
		if prev, exists := obsByMAC[mac]; !exists || (!prev.Active && o.Active) {
			obsByMAC[mac] = o
		}
	}
	if len(obsByMAC) == 0 {
		return nil, nil
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	cfg, err := m.loadRawUnlocked()
	if err != nil {
		return nil, err
	}
	ms := m.loadMetaUnlocked()
	if ms.MACBindings == nil {
		ms.MACBindings = map[string]MACBinding{}
	}
	if ms.Devices == nil {
		ms.Devices = map[string]DeviceMeta{}
	}

	activeRules, finalOb := extractRouteRules(cfg)
	rules := mergeMetaRules(ms.Rules, activeRules)

	ruleIdxByIP := map[string]int{}
	for i, r := range rules {
		if len(r.SourceIPCIDR) == 1 && len(r.IPCIDR) == 0 && len(r.DomainSuffix) == 0 && len(r.RuleSet) == 0 && strings.HasSuffix(r.SourceIPCIDR[0], "/32") {
			ip := strings.TrimSuffix(r.SourceIPCIDR[0], "/32")
			if _, exists := ruleIdxByIP[ip]; !exists {
				ruleIdxByIP[ip] = i
			}
		}
	}

	metaChanged := false
	rulesChanged := false
	var migrated []string

	for mac, obs := range obsByMAC {
		if len(activeIPsByMAC[mac]) > 1 {
			continue
		}
		b, bound := ms.MACBindings[mac]
		if !bound {
			rIdx, hasRule := ruleIdxByIP[obs.IP]
			dm, hasAlias := ms.Devices[obs.IP]
			if hasRule || (hasAlias && dm.Alias != "") {
				nb := MACBinding{
					MAC:      mac,
					LastIP:   obs.IP,
					Source:   obs.Source,
					Alias:    dm.Alias,
					Hostname: obs.Hostname,
				}
				if hasRule {
					nb.Outbound = rules[rIdx].Outbound
				}
				ms.MACBindings[mac] = nb
				metaChanged = true
			}
			continue
		}

		if obs.Hostname != "" && b.Hostname != obs.Hostname {
			b.Hostname = obs.Hostname
			ms.MACBindings[mac] = b
			metaChanged = true
		}
		if obs.Source != "" && b.Source != obs.Source {
			b.Source = obs.Source
			ms.MACBindings[mac] = b
			metaChanged = true
		}

		if b.LastIP == obs.IP {
			if rIdx, hasRule := ruleIdxByIP[obs.IP]; hasRule {
				if b.Outbound != rules[rIdx].Outbound {
					b.Outbound = rules[rIdx].Outbound
					ms.MACBindings[mac] = b
					metaChanged = true
				}
			} else if b.Outbound != "" {
				b.Outbound = ""
				ms.MACBindings[mac] = b
				metaChanged = true
			}
			if dm, ok := ms.Devices[obs.IP]; ok && dm.Alias != "" && b.Alias != dm.Alias {
				b.Alias = dm.Alias
				ms.MACBindings[mac] = b
				metaChanged = true
			}
			continue
		}

		if !obs.Active {
			continue
		}
		if activeMACByIP[b.LastIP] == mac {
			continue
		}

		oldIP := b.LastIP
		newIP := obs.IP
		oldRuleIdx, hasOldRule := ruleIdxByIP[oldIP]
		if hasOldRule {
			if newRuleIdx, hasNewRule := ruleIdxByIP[newIP]; hasNewRule {
				rules[newRuleIdx].Outbound = rules[oldRuleIdx].Outbound
				rules[newRuleIdx].Enabled = boolPtr(true)
				rules = append(rules[:oldRuleIdx], rules[oldRuleIdx+1:]...)
			} else {
				rules[oldRuleIdx].SourceIPCIDR = []string{newIP + "/32"}
			}
			ruleIdxByIP = map[string]int{}
			for i, r := range rules {
				if len(r.SourceIPCIDR) == 1 && len(r.IPCIDR) == 0 && len(r.DomainSuffix) == 0 && len(r.RuleSet) == 0 && strings.HasSuffix(r.SourceIPCIDR[0], "/32") {
					ruleIdxByIP[strings.TrimSuffix(r.SourceIPCIDR[0], "/32")] = i
				}
			}
			rulesChanged = true
		}

		alias := b.Alias
		if dm, ok := ms.Devices[oldIP]; ok {
			if dm.Alias != "" {
				alias = dm.Alias
			}
			delete(ms.Devices, oldIP)
			metaChanged = true
		}
		if alias != "" {
			ms.Devices[newIP] = DeviceMeta{Alias: alias}
			b.Alias = alias
			metaChanged = true
		}
		b.LastIP = newIP
		if obs.Hostname != "" {
			b.Hostname = obs.Hostname
		}
		ms.MACBindings[mac] = b
		metaChanged = true
		if hasOldRule {
			migrated = append(migrated, fmt.Sprintf("%s (%s): %s -> %s (%s)", mac, firstNonEmpty(b.Alias, b.Hostname, "device"), oldIP, newIP, b.Outbound))
		}
	}

	if rulesChanged {
		routeMap, ok := cfg["route"].(map[string]any)
		if !ok {
			routeMap = map[string]any{"auto_detect_interface": true}
		}
		built := retainedRouteRules(routeMap)
		var savedMetaRules []RuleSpec
		for _, r := range rules {
			enabled := r.IsEnabled()
			savedMetaRules = append(savedMetaRules, RuleSpec{
				SourceIPCIDR: r.SourceIPCIDR,
				IPCIDR:       r.IPCIDR,
				DomainSuffix: r.DomainSuffix,
				RuleSet:      r.RuleSet,
				Outbound:     r.Outbound,
				Enabled:      boolPtr(enabled),
				Note:         r.Note,
			})
			if !enabled {
				continue
			}
			entry := map[string]any{
				"action":   "route",
				"outbound": r.Outbound,
			}
			if len(r.SourceIPCIDR) > 0 {
				entry["source_ip_cidr"] = r.SourceIPCIDR
			}
			if len(r.IPCIDR) > 0 {
				entry["ip_cidr"] = r.IPCIDR
			}
			if len(r.DomainSuffix) > 0 {
				entry["domain_suffix"] = r.DomainSuffix
			}
			if len(r.RuleSet) > 0 {
				entry["rule_set"] = r.RuleSet
			}
			built = append(built, entry)
		}
		routeMap["rules"] = built
		if finalOb != "" {
			routeMap["final"] = finalOb
		}
		cfg["route"] = routeMap
		ms.Rules = savedMetaRules
		if err := m.applyConfigWithSyncUnlocked(cfg, ms); err != nil {
			return migrated, err
		}
		return migrated, nil
	}
	if metaChanged {
		if err := m.saveMetaUnlocked(ms); err != nil {
			return migrated, err
		}
	}
	return migrated, nil
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

func hasInboundTag(rule map[string]any, tag string) bool {
	for _, s := range extractStringSlice(rule["inbound"]) {
		if s == tag {
			return true
		}
	}
	return false
}

// GetLocalOutbound returns the outbound assigned to S8 phone's own desktop apps (s8-local-tproxy).
func (m *Manager) GetLocalOutbound() (string, error) {
	cfg, err := m.LoadRaw()
	if err != nil {
		return "direct", err
	}
	if routeMap, ok := cfg["route"].(map[string]any); ok {
		if rawRules, ok := routeMap["rules"].([]any); ok {
			for _, item := range rawRules {
				if rm, ok := item.(map[string]any); ok && hasInboundTag(rm, "s8-local-tproxy") {
					if ob, _ := rm["outbound"].(string); ob != "" {
						return ob, nil
					}
				}
			}
		}
	}
	return "direct", nil
}

// SetLocalOutbound updates the outbound for S8 phone's own desktop apps (s8-local-tproxy) and hot-reloads.
func (m *Manager) SetLocalOutbound(outbound string) error {
	outbound = strings.TrimSpace(outbound)
	if outbound == "" {
		return fmt.Errorf("未指定出口节点")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	cfg, err := m.loadRawUnlocked()
	if err != nil {
		return err
	}
	obs := extractOutboundList(cfg)
	foundOb := false
	for _, ob := range obs {
		if t, _ := ob["tag"].(string); t == outbound {
			foundOb = true
			break
		}
	}
	if !foundOb {
		return fmt.Errorf("出口节点 %q 不存在", outbound)
	}
	routeMap, ok := cfg["route"].(map[string]any)
	if !ok {
		routeMap = map[string]any{"auto_detect_interface": true}
	}
	var nextRules []any
	updated := false
	if rawRules, ok := routeMap["rules"].([]any); ok {
		for _, item := range rawRules {
			if rm, ok := item.(map[string]any); ok && hasInboundTag(rm, "s8-local-tproxy") {
				rm["action"] = "route"
				rm["outbound"] = outbound
				updated = true
			}
			nextRules = append(nextRules, item)
		}
	}
	if !updated {
		nextRules = append(nextRules, map[string]any{
			"inbound":  []string{"s8-local-tproxy"},
			"action":   "route",
			"outbound": outbound,
		})
	}
	routeMap["rules"] = nextRules
	cfg["route"] = routeMap
	ms := m.loadMetaUnlocked()
	return m.applyConfigWithSyncUnlocked(cfg, ms)
}

// GetHotspotOutbound returns the outbound assigned to S8 Wi-Fi Sharing / SoftAP hotspot clients (s8-hotspot-tproxy).
// If no explicit hotspot rule exists, it falls back to route.final (or "direct").
func (m *Manager) GetHotspotOutbound() (string, error) {
	cfg, err := m.LoadRaw()
	if err != nil {
		return "direct", err
	}
	fallback := "direct"
	if routeMap, ok := cfg["route"].(map[string]any); ok {
		if f, _ := routeMap["final"].(string); f != "" {
			fallback = f
		}
		if rawRules, ok := routeMap["rules"].([]any); ok {
			for _, item := range rawRules {
				if rm, ok := item.(map[string]any); ok && hasInboundTag(rm, "s8-hotspot-tproxy") {
					if ob, _ := rm["outbound"].(string); ob != "" {
						return ob, nil
					}
				}
			}
		}
	}
	return fallback, nil
}

// SetHotspotOutbound updates the default outbound for S8 Wi-Fi hotspot clients (s8-hotspot-tproxy) and hot-reloads.
func (m *Manager) SetHotspotOutbound(outbound string) error {
	outbound = strings.TrimSpace(outbound)
	if outbound == "" {
		return fmt.Errorf("未指定出口节点")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	cfg, err := m.loadRawUnlocked()
	if err != nil {
		return err
	}
	obs := extractOutboundList(cfg)
	foundOb := false
	for _, ob := range obs {
		if t, _ := ob["tag"].(string); t == outbound {
			foundOb = true
			break
		}
	}
	if !foundOb {
		return fmt.Errorf("出口节点 %q 不存在", outbound)
	}
	routeMap, ok := cfg["route"].(map[string]any)
	if !ok {
		routeMap = map[string]any{"auto_detect_interface": true}
	}
	var nextRules []any
	updated := false
	if rawRules, ok := routeMap["rules"].([]any); ok {
		for _, item := range rawRules {
			if rm, ok := item.(map[string]any); ok && hasInboundTag(rm, "s8-hotspot-tproxy") {
				rm["action"] = "route"
				rm["outbound"] = outbound
				updated = true
			}
			nextRules = append(nextRules, item)
		}
	}
	if !updated {
		nextRules = append(nextRules, map[string]any{
			"inbound":  []string{"s8-hotspot-tproxy"},
			"action":   "route",
			"outbound": outbound,
		})
	}
	routeMap["rules"] = nextRules
	cfg["route"] = routeMap
	ms := m.loadMetaUnlocked()
	return m.applyConfigWithSyncUnlocked(cfg, ms)
}

// GetCellularConfig returns the persisted dual-WAN cellular settings.
func (m *Manager) GetCellularConfig() CellularConfig {
	return m.LoadMeta().Cellular
}

// SetCellularConfig enables or disables the cellular-direct outbound and optional Wi-Fi anti-leak lock.
func (m *Manager) SetCellularConfig(enabled, lockHostToWiFi bool, iface string) error {
	iface = strings.TrimSpace(iface)
	if enabled && iface == "" {
		iface = "rmnet_data0"
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	cfg, err := m.loadRawUnlocked()
	if err != nil {
		return err
	}
	ms := m.loadMetaUnlocked()
	ms.Cellular = CellularConfig{
		Enabled:        enabled,
		LockHostToWiFi: lockHostToWiFi,
		Iface:          iface,
	}
	if !enabled {
		delete(ms.Ports, CellularOutboundTag)
	}
	return m.applyConfigWithSyncUnlocked(cfg, ms)
}

// SyncCellularIface updates cellular-direct's bind_interface when Android reassigns rmnet_dataX.
func (m *Manager) SyncCellularIface(iface string) (bool, error) {
	iface = strings.TrimSpace(iface)
	if iface == "" {
		return false, nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	ms := m.loadMetaUnlocked()
	if !ms.Cellular.Enabled || ms.Cellular.Iface == iface {
		return false, nil
	}
	cfg, err := m.loadRawUnlocked()
	if err != nil {
		return false, err
	}
	ms.Cellular.Iface = iface
	if err := m.applyConfigWithSyncUnlocked(cfg, ms); err != nil {
		return false, err
	}
	return true, nil
}

func (m *Manager) writeCellularConfUnlocked(cc CellularConfig) {
	if m.ConfigPath == "" {
		return
	}
	confPath := filepath.Join(filepath.Dir(m.ConfigPath), "s8-cellular.conf")
	en := "0"
	if cc.Enabled {
		en = "1"
	}
	lk := "0"
	if cc.Enabled && cc.LockHostToWiFi {
		lk = "1"
	}
	content := fmt.Sprintf("ENABLED=%s\nLOCK_WIFI=%s\nIFACE=%s\n", en, lk, cc.Iface)
	_ = os.WriteFile(confPath, []byte(content), 0644)
}

func isLoopbackHost(s string) bool {
	s = strings.TrimSpace(strings.ToLower(s))
	return s == "127.0.0.1" || s == "::1" || s == "localhost"
}

func syncCellularOutbounds(cfg map[string]any, ms *MetaStore) {
	obs := extractOutboundList(cfg)
	var next []map[string]any
	hasCell := false
	cellIf := strings.TrimSpace(ms.Cellular.Iface)
	if cellIf == "" {
		cellIf = "rmnet_data0"
	}
	lockWiFi := ms.Cellular.Enabled && ms.Cellular.LockHostToWiFi

	for _, ob := range obs {
		tag, _ := ob["tag"].(string)
		tp, _ := ob["type"].(string)
		if tag == CellularOutboundTag {
			// Always rebuild the single managed cellular-direct entry right after "direct" below.
			continue
		}
		// Never bind local/meta outbounds, Xray loopback socks bridges, or chained (detour) outbounds to wlan0.
		if tp != "selector" && tp != "urltest" && tp != "block" && tp != "dns" {
			srv, _ := ob["server"].(string)
			detourVal, _ := ob["detour"].(string)
			if !ms.Cellular.Enabled && strings.TrimSpace(detourVal) == CellularOutboundTag {
				delete(ob, "detour")
				detourVal = ""
			}
			_, isXrayBridge := ms.XrayNodes[tag]
			if strings.TrimSpace(detourVal) != "" {
				delete(ob, "bind_interface")
			} else if tp == "socks" && (isLoopbackHost(srv) || isXrayBridge) {
				delete(ob, "bind_interface")
			} else if lockWiFi {
				ob["bind_interface"] = "wlan0"
			} else {
				delete(ob, "bind_interface")
			}
		}
		next = append(next, ob)
		if tag == "direct" && ms.Cellular.Enabled && !hasCell {
			next = append(next, map[string]any{
				"type":           "direct",
				"tag":            CellularOutboundTag,
				"bind_interface": cellIf,
			})
			hasCell = true
		}
	}
	if ms.Cellular.Enabled && !hasCell {
		next = append(next, map[string]any{
			"type":           "direct",
			"tag":            CellularOutboundTag,
			"bind_interface": cellIf,
		})
	}
	cfg["outbounds"] = next

	if !ms.Cellular.Enabled {
		delete(ms.Ports, CellularOutboundTag)
		if routeMap, ok := cfg["route"].(map[string]any); ok {
			if f, _ := routeMap["final"].(string); f == CellularOutboundTag {
				routeMap["final"] = "direct"
			}
			for _, rm := range extractMapSlice(routeMap["rules"]) {
				if ob, _ := rm["outbound"].(string); ob == CellularOutboundTag {
					rm["outbound"] = "direct"
				}
			}
		}
		for i := range ms.Rules {
			if ms.Rules[i].Outbound == CellularOutboundTag {
				ms.Rules[i].Outbound = "direct"
			}
		}
		for mac, b := range ms.MACBindings {
			if b.Outbound == CellularOutboundTag {
				b.Outbound = "direct"
				ms.MACBindings[mac] = b
			}
		}
	}
}

func isReservedPort(p int) bool {
	switch p {
	case 53, 5353, 8090, 9090, 12345, 12346, 12347, 15353, 15354:
		return true
	}
	return p >= 30000 && p <= 32999
}

// ensureHotspotInbounds makes sure s8-hotspot-tproxy (12347) and dns-hotspot (15354) exist
// whenever the config already uses transparent proxy inbounds, so upgrades require zero manual migration.
func ensureHotspotInbounds(cfg map[string]any) bool {
	inbs := extractMapSlice(cfg["inbounds"])
	if len(inbs) == 0 {
		return false
	}
	hasTproxy := false
	hasHotspotTproxy := false
	hasHotspotDNS := false
	next := make([]any, 0, len(inbs)+2)
	for _, im := range inbs {
		tag, _ := im["tag"].(string)
		tp, _ := im["type"].(string)
		if tp == "tproxy" || tag == "s8-tproxy" {
			hasTproxy = true
		}
		if tag == "s8-hotspot-tproxy" {
			hasHotspotTproxy = true
		}
		if tag == "dns-hotspot" {
			hasHotspotDNS = true
		}
		next = append(next, im)
	}
	if !hasTproxy {
		return false
	}
	changed := false
	if !hasHotspotTproxy {
		next = append(next, map[string]any{
			"type":          "tproxy",
			"tag":           "s8-hotspot-tproxy",
			"listen":        "0.0.0.0",
			"listen_port":   12347,
			"tcp_fast_open": false,
			"udp_fragment":  true,
		})
		changed = true
	}
	if !hasHotspotDNS {
		next = append(next, map[string]any{
			"type":        "direct",
			"tag":         "dns-hotspot",
			"listen":      "0.0.0.0",
			"listen_port": 15354,
		})
		changed = true
	}
	if changed {
		cfg["inbounds"] = next
	}
	return changed
}

func isDedicatedDNSRule(rule map[string]any, dnsTags []string) bool {
	if rule["action"] != "hijack-dns" || len(rule) != 2 {
		return false
	}
	if tag, ok := rule["inbound"].(string); ok {
		return slices.Contains(dnsTags, tag)
	}
	tags := extractStringSlice(rule["inbound"])
	for _, tag := range tags {
		if !slices.Contains(dnsTags, tag) {
			return false
		}
	}
	return len(tags) > 0
}

func ensureGatewayListenerRules(cfg map[string]any) bool {
	var dnsTags []string
	var proxyPorts []int
	for _, inbound := range extractMapSlice(cfg["inbounds"]) {
		tag, _ := inbound["tag"].(string)
		switch tag {
		case "dns-in", "dns-hotspot":
			if inbound["type"] == "direct" {
				dnsTags = append(dnsTags, tag)
			}
		case "s8-tproxy", "s8-local-tproxy", "s8-hotspot-tproxy":
			if inbound["type"] == "tproxy" {
				port, err := strconv.Atoi(fmt.Sprint(inbound["listen_port"]))
				if err == nil && port > 0 && port <= 65535 {
					proxyPorts = append(proxyPorts, port)
				}
			}
		}
	}
	if len(dnsTags) == 0 && len(proxyPorts) == 0 {
		return false
	}
	route, ok := cfg["route"].(map[string]any)
	if !ok {
		route = map[string]any{"auto_detect_interface": true}
		cfg["route"] = route
	}
	changed := false
	if _, exists := route["default_mark"]; !exists {
		route["default_mark"] = 255
		changed = true
	}
	var ordered []any
	if len(dnsTags) != 0 {
		ordered = append(ordered, map[string]any{"inbound": dnsTags, "action": "hijack-dns"})
	}
	var rejectJSON []byte
	if len(proxyPorts) != 0 {
		sort.Ints(proxyPorts)
		reject := map[string]any{
			"ip_cidr": []string{"127.0.0.0/8", "0.0.0.0/32", "::1/128", "::/128"},
			"port":    proxyPorts,
			"action":  "reject",
		}
		rejectJSON, _ = json.Marshal(reject)
		ordered = append(ordered, reject)
	}
	for _, rule := range extractMapSlice(route["rules"]) {
		if isDedicatedDNSRule(rule, dnsTags) {
			continue
		}
		if rejectJSON != nil && rule["action"] == "reject" {
			if encoded, err := json.Marshal(rule); err == nil && string(encoded) == string(rejectJSON) {
				continue
			}
		}
		ordered = append(ordered, rule)
	}
	before, _ := json.Marshal(route["rules"])
	after, _ := json.Marshal(ordered)
	route["rules"] = ordered
	return changed || string(before) != string(after)
}

// NormalizeStoredConfig upgrades stored VMess outbounds using "auto"/empty security to "aes-128-gcm",
// ensures per-source DNS servers/rules match route rules, and syncs sing-box only when changes are detected.
func (m *Manager) NormalizeStoredConfig() (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	cfg, err := m.loadRawUnlocked()
	if err != nil {
		return false, err
	}
	obs := extractOutboundList(cfg)
	changed := normalizeVMessOutbounds(obs)
	if changed {
		cfg["outbounds"] = obs
	}
	if ensureHotspotInbounds(cfg) {
		changed = true
	}
	if ensureGatewayListenerRules(cfg) {
		changed = true
	}
	beforeDNS, _ := json.Marshal(cfg["dns"])
	msNorm := m.loadMetaUnlocked()
	m.writeCellularConfUnlocked(msNorm.Cellular)
	m.writeBlockedMACsFileUnlocked(msNorm)
	syncDNSDetour(cfg, obs, msNorm.Cellular, msNorm.Ports)
	afterDNS, _ := json.Marshal(cfg["dns"])
	if string(beforeDNS) != string(afterDNS) {
		changed = true
	}
	if !changed {
		return false, nil
	}
	ms := m.loadMetaUnlocked()
	if err := m.applyConfigWithSyncUnlocked(cfg, ms); err != nil {
		return false, err
	}
	return true, nil
}

func normalizeVMessOutbounds(obs []map[string]any) bool {
	changed := false
	for _, ob := range obs {
		if ob == nil {
			continue
		}
		if tp, _ := ob["type"].(string); !strings.EqualFold(tp, "vmess") {
			continue
		}
		rawSec, _ := ob["security"].(string)
		normSec := uri.NormalizeVMessSecurity(rawSec)
		if rawSec != normSec {
			ob["security"] = normSec
			changed = true
		}
	}
	return changed
}

// applyConfigWithSyncUnlocked ensures rules, multi-port mixed inbounds, xray-xhttp bridge, DNS detour,
// validates both configs, restarts xray first if needed, reloads sing-box, and persists metadata.
func (m *Manager) applyConfigWithSyncUnlocked(cfg map[string]any, ms MetaStore) error {
	obs := extractOutboundList(cfg)
	if normalizeVMessOutbounds(obs) {
		cfg["outbounds"] = obs
	}
	syncCellularOutbounds(cfg, &ms)
	syncProxyGroups(cfg, &ms)
	obs = extractOutboundList(cfg)
	if err := validateAndSanitizeDetours(obs, ms.XrayNodes); err != nil {
		return err
	}
	cfg["outbounds"] = obs
	obByTag := map[string]map[string]any{}
	for _, ob := range obs {
		if t, _ := ob["tag"].(string); t != "" {
			obByTag[t] = ob
		}
	}
	for tag := range ms.Ports {
		if obByTag[tag] == nil {
			delete(ms.Ports, tag)
		}
	}
	for tag := range ms.XrayNodes {
		if obByTag[tag] == nil {
			delete(ms.XrayNodes, tag)
		}
	}
	for tag := range ms.TestResults {
		if obByTag[tag] == nil {
			delete(ms.TestResults, tag)
		}
	}

	// 1. Build Xray bridge config for xhttp nodes and point corresponding sing-box socks outbounds to it
	xrayCfg, hasXray := m.buildXrayConfig(obs, &ms)
	if m.XrayConfigPath != "" {
		if hasXray {
			xRaw, err := json.MarshalIndent(xrayCfg, "", "  ")
			if err != nil {
				return err
			}
			xRaw = append(xRaw, '\n')
			xTmp := strings.TrimSuffix(m.XrayConfigPath, ".json") + ".tmp.json"
			if err := os.WriteFile(xTmp, xRaw, 0600); err != nil {
				return err
			}
			defer os.Remove(xTmp)
			if m.XrayBin != "" {
				cmd := exec.Command(m.XrayBin, "run", "-test", "-format", "json", "-c", xTmp)
				if out, err := cmd.CombinedOutput(); err != nil {
					return fmt.Errorf("xray 配置校验失败: %v (%s)", err, strings.TrimSpace(string(out)))
				}
			}
			if err := os.Rename(xTmp, m.XrayConfigPath); err != nil {
				return err
			}
			_ = os.Chmod(m.XrayConfigPath, 0600)
			if err := m.reloadXrayUnlocked(true); err != nil {
				return err
			}
		} else {
			_ = m.reloadXrayUnlocked(false)
			_ = os.Remove(m.XrayConfigPath)
		}
	}

	// 2. Sync sing-box mixed inbounds (keep core inbounds, replace mixed-*)
	type portBinding struct {
		tag  string
		port int
	}
	var bindings []portBinding
	for tag, p := range ms.Ports {
		if p > 0 && obByTag[tag] != nil {
			bindings = append(bindings, portBinding{tag: tag, port: p})
		}
	}
	sort.Slice(bindings, func(i, j int) bool {
		if bindings[i].port != bindings[j].port {
			return bindings[i].port < bindings[j].port
		}
		return bindings[i].tag < bindings[j].tag
	})

	var nextInbounds []any
	for _, im := range extractMapSlice(cfg["inbounds"]) {
		itag, _ := im["tag"].(string)
		if strings.HasPrefix(itag, "mixed-") {
			continue
		}
		nextInbounds = append(nextInbounds, im)
	}
	for _, b := range bindings {
		nextInbounds = append(nextInbounds, map[string]any{
			"type":        "mixed",
			"tag":         fmt.Sprintf("mixed-%d", b.port),
			"listen":      "0.0.0.0",
			"listen_port": b.port,
		})
	}
	cfg["inbounds"] = nextInbounds
	ensureHotspotInbounds(cfg)

	// 3. Reorder route rules: hijack-dns -> sniff -> dns -> mixed-<port> rules -> ip_cidr / source_ip_cidr -> s8-hotspot-tproxy -> s8-local-tproxy
	routeMap, ok := cfg["route"].(map[string]any)
	if !ok {
		routeMap = map[string]any{"auto_detect_interface": true}
	}
	var headSysRules []any
	var userRules []any
	var hotspotRule any
	var localRule any
	for _, rm := range extractMapSlice(routeMap["rules"]) {
		_, hasSrc := rm["source_ip_cidr"]
		_, hasDst := rm["ip_cidr"]
		_, hasDom := rm["domain_suffix"]
		_, hasRS := rm["rule_set"]
		if hasSrc || hasDst || hasDom || hasRS {
			userRules = append(userRules, rm)
			continue
		}
		if hasInboundPrefix(rm, "mixed-") {
			continue
		}
		if hasInboundTag(rm, "s8-hotspot-tproxy") {
			hotspotRule = rm
			continue
		}
		if hasInboundTag(rm, "s8-local-tproxy") {
			localRule = rm
			continue
		}
		headSysRules = append(headSysRules, rm)
	}
	var orderedRules []any
	orderedRules = append(orderedRules, headSysRules...)
	for _, b := range bindings {
		orderedRules = append(orderedRules, map[string]any{
			"inbound":  []string{fmt.Sprintf("mixed-%d", b.port)},
			"action":   "route",
			"outbound": b.tag,
		})
	}
	orderedRules = append(orderedRules, userRules...)
	if hotspotRule != nil {
		orderedRules = append(orderedRules, hotspotRule)
	}
	if localRule != nil {
		orderedRules = append(orderedRules, localRule)
	}
	routeMap["rules"] = orderedRules
	cfg["route"] = routeMap
	ensureGatewayListenerRules(cfg)

	syncSelectorGroup(cfg, obs, ms.Groups)
	syncDNSDetour(cfg, obs, ms.Cellular, ms.Ports)
	if err := syncRouteRuleSets(cfg, m.ConfigPath); err != nil {
		return err
	}
	if err := m.validateWriteReloadUnlocked(cfg); err != nil {
		return err
	}
	m.writeCellularConfUnlocked(ms.Cellular)
	m.writeBlockedMACsFileUnlocked(ms)
	if err := m.saveMetaUnlocked(ms); err != nil {
		return err
	}
	if !m.suppressNotify {
		go m.notifyChange("config_updated")
	}
	return nil
}

func syncRouteRuleSets(cfg map[string]any, configPath string) error {
	routeMap, ok := cfg["route"].(map[string]any)
	if !ok {
		return nil
	}
	var tags []string
	seen := map[string]bool{}
	for _, rm := range extractMapSlice(routeMap["rules"]) {
		for _, tag := range extractStringSlice(rm["rule_set"]) {
			tag = strings.TrimSpace(tag)
			if tag != "" && !seen[tag] {
				seen[tag] = true
				tags = append(tags, tag)
			}
		}
	}
	if len(tags) == 0 {
		delete(routeMap, "rule_set")
		return nil
	}
	baseDir := filepath.Dir(configPath)
	defs := make([]map[string]any, 0, len(tags))
	for _, tag := range tags {
		srsPath := filepath.Join(baseDir, tag+".srs")
		if _, err := os.Stat(srsPath); err != nil {
			return fmt.Errorf("缺少规则集文件 %s: %w", srsPath, err)
		}
		defs = append(defs, map[string]any{
			"tag":    tag,
			"type":   "local",
			"format": "binary",
			"path":   filepath.ToSlash(srsPath),
		})
	}
	routeMap["rule_set"] = defs
	return nil
}

func hasInboundPrefix(rule map[string]any, prefix string) bool {
	inb, ok := rule["inbound"].([]any)
	if !ok {
		if inbS, ok2 := rule["inbound"].([]string); ok2 {
			for _, s := range inbS {
				if strings.HasPrefix(s, prefix) {
					return true
				}
			}
		}
		return false
	}
	for _, item := range inb {
		if s, _ := item.(string); strings.HasPrefix(s, prefix) {
			return true
		}
	}
	return false
}

func (m *Manager) buildXrayConfig(obs []map[string]any, ms *MetaStore) (map[string]any, bool) {
	usedBridge := map[int]bool{}
	type xItem struct {
		tag        string
		ob         map[string]any
		spec       XrayNodeSpec
		bridgePort int
	}
	var items []xItem
	for _, ob := range obs {
		tag, _ := ob["tag"].(string)
		spec, ok := ms.XrayNodes[tag]
		if !ok || spec.Outbound == nil {
			continue
		}
		bp := 0
		if extPort := ms.Ports[tag]; extPort >= 20000 && extPort <= 29999 {
			cand := extPort + 10000
			if !usedBridge[cand] {
				bp = cand
				usedBridge[bp] = true
			}
		}
		items = append(items, xItem{tag: tag, ob: ob, spec: spec, bridgePort: bp})
	}
	if len(items) == 0 {
		return nil, false
	}
	nextFallback := 31000
	for i := range items {
		if items[i].bridgePort == 0 {
			for usedBridge[nextFallback] {
				nextFallback++
			}
			items[i].bridgePort = nextFallback
			usedBridge[nextFallback] = true
		}
		items[i].ob["type"] = "socks"
		items[i].ob["server"] = "127.0.0.1"
		items[i].ob["server_port"] = items[i].bridgePort
	}

	var xInbounds []map[string]any
	var xOutbounds []map[string]any
	var xRules []map[string]any
	for i, it := range items {
		inTag := fmt.Sprintf("xin-%d", it.bridgePort)
		outTag := fmt.Sprintf("xout-%d", i+1)
		xInbounds = append(xInbounds, map[string]any{
			"tag":      inTag,
			"listen":   "127.0.0.1",
			"port":     it.bridgePort,
			"protocol": "socks",
			"settings": map[string]any{"auth": "noauth", "udp": true},
		})
		xob := map[string]any{}
		for k, v := range it.spec.Outbound {
			xob[k] = v
		}
		xob["tag"] = outTag
		if ms.Cellular.Enabled && ms.Cellular.LockHostToWiFi {
			ss := map[string]any{}
			if origSS, ok := xob["streamSettings"].(map[string]any); ok {
				for k, v := range origSS {
					ss[k] = v
				}
			}
			so := map[string]any{}
			if origSO, ok := ss["sockopt"].(map[string]any); ok {
				for k, v := range origSO {
					so[k] = v
				}
			}
			so["interface"] = "wlan0"
			ss["sockopt"] = so
			xob["streamSettings"] = ss
		}
		xOutbounds = append(xOutbounds, xob)
		xRules = append(xRules, map[string]any{
			"type":        "field",
			"inboundTag":  []string{inTag},
			"outboundTag": outTag,
		})
	}
	xRules = append([]map[string]any{
		{"type": "field", "inboundTag": []string{"xray-dns"}, "outboundTag": "xray-direct"},
	}, xRules...)
	xOutbounds = append(xOutbounds, map[string]any{
		"tag":      "xray-direct",
		"protocol": "freedom",
	})
	return map[string]any{
		"log": map[string]any{"loglevel": "warning"},
		"dns": map[string]any{
			"tag":           "xray-dns",
			"queryStrategy": "UseIPv4",
			"servers":       []map[string]any{{"address": "127.0.0.1", "port": 15353}},
		},
		"inbounds":  xInbounds,
		"outbounds": xOutbounds,
		"routing": map[string]any{
			"domainStrategy": "AsIs",
			"rules":          xRules,
		},
	}, true
}

func (m *Manager) reloadXrayUnlocked(start bool) error {
	if m.XrayBin == "" {
		return nil
	}
	if m.XrayPIDFile != "" {
		if b, err := os.ReadFile(m.XrayPIDFile); err == nil {
			if pid, err := strconv.Atoi(strings.TrimSpace(string(b))); err == nil && pid > 1 {
				if p, err := os.FindProcess(pid); err == nil {
					_ = p.Signal(syscall.SIGTERM)
					time.Sleep(150 * time.Millisecond)
					_ = p.Kill()
				}
			}
		}
		_ = os.Remove(m.XrayPIDFile)
	}
	_ = exec.Command("killall", filepath.Base(m.XrayBin)).Run()
	if !start {
		return nil
	}
	time.Sleep(150 * time.Millisecond)
	logPath := m.XrayLogPath
	if logPath == "" {
		logPath = "/data/local/tmp/s8-xray.log"
	}
	logWriter, closeLog, err := m.openProcessLogWriter(logPath)
	if err != nil {
		return fmt.Errorf("无法打开 xray 日志文件: %w", err)
	}
	devNull, _ := os.Open(os.DevNull)
	if devNull != nil {
		defer devNull.Close()
	}
	cmd := exec.Command(m.XrayBin, "run", "-c", m.XrayConfigPath)
	cmd.Stdin = devNull
	cmd.Stdout = logWriter
	cmd.Stderr = logWriter
	if err := cmd.Start(); err != nil {
		_ = closeLog()
		return fmt.Errorf("启动 xray 失败: %w", err)
	}
	pid := cmd.Process.Pid
	go func() {
		_ = cmd.Wait()
		_ = closeLog()
	}()
	if m.XrayPIDFile != "" {
		_ = os.WriteFile(m.XrayPIDFile, []byte(strconv.Itoa(pid)+"\n"), 0644)
	}
	time.Sleep(350 * time.Millisecond)
	return nil
}

func extractMapSlice(v any) []map[string]any {
	var res []map[string]any
	switch raw := v.(type) {
	case []any:
		for _, item := range raw {
			if m, ok := item.(map[string]any); ok {
				res = append(res, m)
			}
		}
	case []map[string]any:
		res = append(res, raw...)
	}
	return res
}

func extractOutboundList(cfg map[string]any) []map[string]any {
	return extractMapSlice(cfg["outbounds"])
}

func syncProxyGroups(cfg map[string]any, ms *MetaStore) {
	obs := extractOutboundList(cfg)
	validNode := map[string]bool{}
	indexByTag := map[string]int{}
	for i, ob := range obs {
		t, _ := ob["tag"].(string)
		tp, _ := ob["type"].(string)
		if t == "" {
			continue
		}
		indexByTag[t] = i
		if tp != "selector" && tp != "urltest" && tp != "block" {
			validNode[t] = true
		}
	}
	for i := range ms.Groups {
		g := ms.Groups[i].Normalized()
		var members []string
		seen := map[string]bool{}
		for _, mem := range g.Members {
			if validNode[mem] && !seen[mem] {
				seen[mem] = true
				members = append(members, mem)
			}
		}
		if len(members) == 0 {
			members = []string{"direct"}
		}
		g.Members = members
		if g.Current == "" || !seen[g.Current] {
			g.Current = members[0]
		}
		ms.Groups[i] = g

		selOb := map[string]any{
			"type":                        "selector",
			"tag":                         g.Tag,
			"outbounds":                   members,
			"default":                     g.Current,
			"interrupt_exist_connections": false,
		}
		if idx, ok := indexByTag[g.Tag]; ok {
			obs[idx] = selOb
		} else {
			indexByTag[g.Tag] = len(obs)
			obs = append(obs, selOb)
		}
	}
	cfg["outbounds"] = obs
}

// syncSelectorGroup keeps built-in "manual-select" or "auto-select" groups synchronized while preserving custom groups.
func syncSelectorGroup(cfg map[string]any, obs []map[string]any, customGroups []ProxyGroupSpec) {
	customTags := map[string]bool{}
	for _, g := range customGroups {
		customTags[g.Tag] = true
	}
	var proxyTags []string
	for _, ob := range obs {
		tp, _ := ob["type"].(string)
		tag, _ := ob["tag"].(string)
		if tag != "" && tp != "direct" && tp != "block" && tp != "selector" && tp != "urltest" {
			proxyTags = append(proxyTags, tag)
		}
	}
	if len(proxyTags) == 0 {
		proxyTags = []string{"direct"}
	}
	for _, ob := range obs {
		tp, _ := ob["type"].(string)
		tag, _ := ob["tag"].(string)
		if customTags[tag] {
			continue
		}
		if tp == "urltest" {
			ob["outbounds"] = proxyTags
		} else if tp == "selector" {
			var sel []string
			for _, o := range obs {
				if ot, _ := o["type"].(string); ot == "urltest" {
					if t, _ := o["tag"].(string); t != "" {
						sel = append(sel, t)
					}
				}
			}
			sel = append(sel, proxyTags...)
			sel = append(sel, "direct")
			ob["outbounds"] = sel
		}
	}
	cfg["outbounds"] = obs
}

const managedDNSServerPrefix = "dns-ob-"

// syncDNSDetour ensures remote DNS servers keep pointing to an existing outbound after node/rule edits,
// and creates per-outbound DNS servers/rules so each source_ip_cidr device resolves DNS via its own outbound.
func syncDNSDetour(cfg map[string]any, obs []map[string]any, cell CellularConfig, ports map[string]int) {
	dnsMap, ok := cfg["dns"].(map[string]any)
	if !ok {
		return
	}
	origServers := extractMapSlice(dnsMap["servers"])
	if len(origServers) == 0 {
		return
	}
	validTags := map[string]bool{}
	obTypeByTag := map[string]string{}
	firstProxy := ""
	for _, ob := range obs {
		tag, _ := ob["tag"].(string)
		tp, _ := ob["type"].(string)
		if tag == "" {
			continue
		}
		validTags[tag] = true
		obTypeByTag[tag] = tp
		if firstProxy == "" && tp != "direct" && tp != "block" && tp != "selector" && tp != "urltest" {
			firstProxy = tag
		}
	}
	fallback := firstProxy
	if routeMap, ok := cfg["route"].(map[string]any); ok {
		if f, _ := routeMap["final"].(string); f != "" && f != "direct" && f != CellularOutboundTag && f != "block" && validTags[f] {
			fallback = f
		}
	}

	hasDirectDNS := false
	hasCellularDNS := false
	var remoteSrv map[string]any
	remoteDetour := ""
	var nextServers []any
	for _, srv := range origServers {
		tag, _ := srv["tag"].(string)
		if strings.HasPrefix(tag, managedDNSServerPrefix) || tag == ManagedCellularDNSTag {
			// Rebuild managed per-outbound & cellular DNS servers below.
			continue
		}
		if tag == "dns-direct" {
			hasDirectDNS = true
			if cell.Enabled && cell.LockHostToWiFi {
				srv["bind_interface"] = "wlan0"
			} else {
				delete(srv, "bind_interface")
			}
		}
		detour, hasDetour := srv["detour"].(string)
		if hasDetour || tag == "dns-remote" {
			if detour == "" || !validTags[detour] {
				if fallback != "" {
					srv["detour"] = fallback
					detour = fallback
				} else {
					delete(srv, "detour")
					detour = ""
				}
			}
		}
		if tag == "dns-remote" {
			remoteSrv = srv
			remoteDetour = detour
		}
		nextServers = append(nextServers, srv)
	}

	if cell.Enabled && validTags[CellularOutboundTag] {
		nextServers = append(nextServers, map[string]any{
			"tag":    ManagedCellularDNSTag,
			"type":   "udp",
			"server": "223.5.5.5",
			"detour": CellularOutboundTag,
		})
		hasCellularDNS = true
	}

	dnsFinal, _ := dnsMap["final"].(string)
	addedByOutbound := map[string]string{}
	ensureServerForOutbound := func(ob string) string {
		if ob == "direct" {
			if hasDirectDNS {
				return "dns-direct"
			}
			return ""
		}
		if ob == CellularOutboundTag {
			if hasCellularDNS {
				return ManagedCellularDNSTag
			}
			return ""
		}
		if ob == "" || ob == "block" || !validTags[ob] {
			return ""
		}
		if remoteSrv != nil && remoteDetour == ob {
			return "dns-remote"
		}
		if existing, ok := addedByOutbound[ob]; ok {
			return existing
		}
		srvTag := managedDNSServerPrefix + ob
		var clone map[string]any
		if obTypeByTag[ob] == "http" {
			// Many residential HTTP proxies block TCP CONNECT on port 53; use DoH over TCP 443 instead.
			clone = map[string]any{
				"type":        "https",
				"server":      "1.1.1.1",
				"server_port": 443,
			}
		} else {
			clone = map[string]any{
				"type":   "tcp",
				"server": "8.8.8.8",
			}
			if remoteSrv != nil {
				clone = map[string]any{}
				for k, v := range remoteSrv {
					clone[k] = v
				}
			}
		}
		clone["tag"] = srvTag
		clone["detour"] = ob
		nextServers = append(nextServers, clone)
		addedByOutbound[ob] = srvTag
		return srvTag
	}
	targetTagForOutbound := func(ob string) string {
		if ob == "direct" {
			if hasDirectDNS {
				return "dns-direct"
			}
			return ""
		}
		if ob == CellularOutboundTag {
			if hasCellularDNS {
				return ManagedCellularDNSTag
			}
			return ""
		}
		if ob == "" || ob == "block" || !validTags[ob] {
			return ""
		}
		if remoteSrv != nil && remoteDetour == ob {
			return "dns-remote"
		}
		return managedDNSServerPrefix + ob
	}

	var dnsRules []map[string]any
	var directDomains []string
	seenDom := map[string]bool{}
	type srcDNSRule struct {
		cidrs     []string
		outbound  string
		targetTag string
	}
	var srcRules []srcDNSRule
	hotspotOutbound := ""
	hotspotTargetTag := ""
	localOutbound := ""
	localTargetTag := ""

	if routeMap, ok := cfg["route"].(map[string]any); ok {
		for _, rm := range extractMapSlice(routeMap["rules"]) {
			ob, _ := rm["outbound"].(string)
			if hasInboundTag(rm, "s8-hotspot-tproxy") {
				if tgt := targetTagForOutbound(ob); tgt != "" {
					hotspotOutbound = ob
					hotspotTargetTag = tgt
				}
				continue
			}
			if hasInboundTag(rm, "s8-local-tproxy") {
				if tgt := targetTagForOutbound(ob); tgt != "" {
					localOutbound = ob
					localTargetTag = tgt
				}
				continue
			}
			doms := extractStringSlice(rm["domain_suffix"])
			if hasDirectDNS && ob == "direct" {
				for _, d := range doms {
					if d != "" && !seenDom[d] {
						seenDom[d] = true
						directDomains = append(directDomains, d)
					}
				}
			}
			srcs := extractStringSlice(rm["source_ip_cidr"])
			dsts := extractStringSlice(rm["ip_cidr"])
			rsets := extractStringSlice(rm["rule_set"])
			if len(srcs) > 0 && len(dsts) == 0 && len(doms) == 0 && len(rsets) == 0 {
				if tgt := targetTagForOutbound(ob); tgt != "" {
					srcRules = append(srcRules, srcDNSRule{
						cidrs:     srcs,
						outbound:  ob,
						targetTag: tgt,
					})
				}
			}
		}
	}

	// Trim trailing source_ip_cidr rules that already match dns.final only when no distinct
	// hotspot DNS inbound rule follows them (avoiding shadowing per-device hotspot overrides).
	hasDistinctHotspotDNS := hotspotTargetTag != "" && hotspotTargetTag != dnsFinal
	hasDistinctLocalDNS := localTargetTag != "" && localTargetTag != dnsFinal
	if !hasDistinctHotspotDNS {
		for len(srcRules) > 0 && dnsFinal != "" && srcRules[len(srcRules)-1].targetTag == dnsFinal {
			srcRules = srcRules[:len(srcRules)-1]
		}
	}

	if hasDirectDNS && len(directDomains) > 0 {
		dnsRules = append(dnsRules, map[string]any{
			"domain_suffix": directDomains,
			"server":        "dns-direct",
		})
	}
	for _, sr := range srcRules {
		srvTag := ensureServerForOutbound(sr.outbound)
		if srvTag == "" {
			continue
		}
		dnsRules = append(dnsRules, map[string]any{
			"source_ip_cidr": sr.cidrs,
			"server":         srvTag,
		})
	}
	if ports != nil {
		if hasDirectDNS {
			if p := ports["direct"]; p > 0 {
				dnsRules = append([]map[string]any{{
					"inbound": []string{fmt.Sprintf("mixed-%d", p)},
					"server":  "dns-direct",
				}}, dnsRules...)
			}
		}
		if hasCellularDNS {
			if p := ports[CellularOutboundTag]; p > 0 {
				dnsRules = append([]map[string]any{{
					"inbound": []string{fmt.Sprintf("mixed-%d", p)},
					"server":  ManagedCellularDNSTag,
				}}, dnsRules...)
			}
		}
	}
	if hasDistinctHotspotDNS {
		if srvTag := ensureServerForOutbound(hotspotOutbound); srvTag != "" {
			dnsRules = append(dnsRules, map[string]any{
				"inbound": []string{"dns-hotspot", "s8-hotspot-tproxy"},
				"server":  srvTag,
			})
		}
	}
	if hasDistinctLocalDNS {
		if srvTag := ensureServerForOutbound(localOutbound); srvTag != "" {
			dnsRules = append(dnsRules, map[string]any{
				"inbound": []string{"s8-local-tproxy"},
				"server":  srvTag,
			})
		}
	}

	dnsMap["servers"] = nextServers
	// Isolate DNS cache per upstream server so domestic/direct answers never pollute proxy DNS caches.
	dnsMap["independent_cache"] = true
	if len(dnsRules) > 0 {
		dnsMap["rules"] = dnsRules
	} else {
		delete(dnsMap, "rules")
	}
}

func (m *Manager) validateWriteReloadUnlocked(cfg map[string]any) error {
	raw, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	tmpPath := m.ConfigPath + ".tmp"
	if err := os.WriteFile(tmpPath, raw, 0600); err != nil {
		return err
	}
	defer os.Remove(tmpPath)

	if m.SingBoxBin != "" {
		cmd := exec.Command(m.SingBoxBin, "check", "-c", tmpPath)
		if out, err := cmd.CombinedOutput(); err != nil {
			return fmt.Errorf("sing-box 配置校验失败: %v (%s)", err, strings.TrimSpace(string(out)))
		}
	}

	bakPath := m.ConfigPath + ".bak"
	if cur, err := os.ReadFile(m.ConfigPath); err == nil {
		_ = os.WriteFile(bakPath, cur, 0600)
	}
	if err := os.Rename(tmpPath, m.ConfigPath); err != nil {
		return err
	}
	_ = os.Chmod(m.ConfigPath, 0600)
	return m.reloadSingBoxUnlocked()
}

func (m *Manager) reloadSingBoxUnlocked() error {
	if m.SingBoxBin == "" {
		return nil
	}
	if m.PIDFile != "" {
		if b, err := os.ReadFile(m.PIDFile); err == nil {
			if pid, err := strconv.Atoi(strings.TrimSpace(string(b))); err == nil && pid > 1 {
				if p, err := os.FindProcess(pid); err == nil {
					_ = p.Signal(syscall.SIGTERM)
					time.Sleep(250 * time.Millisecond)
					_ = p.Kill()
				}
			}
		}
	}
	binName := filepath.Base(m.SingBoxBin)
	_ = exec.Command("killall", binName).Run()
	time.Sleep(300 * time.Millisecond)

	logPath := m.LogPath
	if logPath == "" {
		logPath = "/data/local/tmp/s8-gateway.log"
	}
	logWriter, closeLog, err := m.openProcessLogWriter(logPath)
	if err != nil {
		return fmt.Errorf("无法打开 sing-box 日志文件: %w", err)
	}

	devNull, _ := os.Open(os.DevNull)
	if devNull != nil {
		defer devNull.Close()
	}

	cmd := exec.Command(m.SingBoxBin, "run", "-c", m.ConfigPath)
	cmd.Stdin = devNull
	cmd.Stdout = logWriter
	cmd.Stderr = logWriter
	if err := cmd.Start(); err != nil {
		_ = closeLog()
		return fmt.Errorf("重启 sing-box 失败: %w", err)
	}
	pid := cmd.Process.Pid
	go func() {
		_ = cmd.Wait()
		_ = closeLog()
	}()
	if m.PIDFile != "" {
		_ = os.WriteFile(m.PIDFile, []byte(strconv.Itoa(pid)+"\n"), 0644)
	}
	time.Sleep(500 * time.Millisecond)
	return nil
}

type TestResult struct {
	Tag            string   `json:"tag"`
	OK             bool     `json:"ok"`
	LatencyMs      int64    `json:"latency_ms"`
	ExitIP         string   `json:"exit_ip,omitempty"`
	CountryCode    string   `json:"country_code,omitempty"`
	Country        string   `json:"country,omitempty"`
	City           string   `json:"city,omitempty"`
	Org            string   `json:"org,omitempty"`
	SeenCountries  []string `json:"seen_countries,omitempty"`
	UnstableRegion bool     `json:"unstable_region,omitempty"`
	Error          string   `json:"error,omitempty"`
	TestedAt       string   `json:"tested_at,omitempty"`
}

func mergeSeenCountries(lists ...[]string) []string {
	set := map[string]bool{}
	for _, list := range lists {
		for _, raw := range list {
			cc := strings.ToUpper(strings.TrimSpace(raw))
			if len(cc) == 2 && cc[0] >= 'A' && cc[0] <= 'Z' && cc[1] >= 'A' && cc[1] <= 'Z' {
				set[cc] = true
			}
		}
	}
	if len(set) == 0 {
		return nil
	}
	out := make([]string, 0, len(set))
	for cc := range set {
		out = append(out, cc)
	}
	sort.Strings(out)
	return out
}

func isLikelyRotatingTag(tag string) bool {
	lower := strings.ToLower(strings.TrimSpace(tag))
	for _, kw := range []string{"balancer", "fast-b", "random", "rotate", "pool", "dynamic"} {
		if strings.Contains(lower, kw) {
			return true
		}
	}
	cc, _ := InferNodeRegion(tag, nil)
	return cc == ""
}

func (m *Manager) SaveTestResult(res TestResult) TestResult {
	if res.Tag == "" {
		return res
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	ms := m.loadMetaUnlocked()
	prev := ms.TestResults[res.Tag]
	var prevCC, curCC []string
	if prev.OK && prev.CountryCode != "" {
		prevCC = []string{prev.CountryCode}
	}
	if res.OK && res.CountryCode != "" {
		curCC = []string{res.CountryCode}
	}
	res.SeenCountries = mergeSeenCountries(prev.SeenCountries, prevCC, res.SeenCountries, curCC)
	res.UnstableRegion = len(res.SeenCountries) >= 2
	ms.TestResults[res.Tag] = res
	_ = m.saveMetaUnlocked(ms)
	return res
}

// RecordMemberGeoObservation propagates a GeoIP observation made through a proxy group
// back onto its currently active member so rotating/drifted members are flagged immediately.
func (m *Manager) RecordMemberGeoObservation(memberTag string, obs TestResult) (TestResult, bool) {
	if memberTag == "" || !obs.OK || strings.TrimSpace(obs.CountryCode) == "" {
		return TestResult{}, false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	ms := m.loadMetaUnlocked()
	cur := ms.TestResults[memberTag]
	var prevCC []string
	if cur.OK && cur.CountryCode != "" {
		prevCC = []string{cur.CountryCode}
	}
	cur.Tag = memberTag
	cur.OK = true
	cur.LatencyMs = obs.LatencyMs
	cur.ExitIP = obs.ExitIP
	cur.CountryCode = strings.ToUpper(strings.TrimSpace(obs.CountryCode))
	cur.Country = obs.Country
	cur.City = obs.City
	cur.Org = obs.Org
	cur.Error = ""
	if obs.TestedAt != "" {
		cur.TestedAt = obs.TestedAt
	}
	cur.SeenCountries = mergeSeenCountries(cur.SeenCountries, prevCC, obs.SeenCountries, []string{cur.CountryCode})
	cur.UnstableRegion = len(cur.SeenCountries) >= 2
	ms.TestResults[memberTag] = cur
	_ = m.saveMetaUnlocked(ms)
	return cur, true
}

// TestOutbound starts an ephemeral sing-box SOCKS5 instance and fetches GeoIP + exit IP through the target outbound.
func (m *Manager) TestOutbound(tag string) (res TestResult) {
	res = TestResult{Tag: tag}
	defer func() {
		if res.TestedAt == "" {
			res.TestedAt = time.Now().Format("01-02 15:04:05")
		}
		res = m.SaveTestResult(res)
	}()
	cfg, err := m.LoadRaw()
	if err != nil {
		res.Error = err.Error()
		return res
	}
	obs := extractOutboundList(cfg)
	if normalizeVMessOutbounds(obs) {
		cfg["outbounds"] = obs
	}
	var target map[string]any
	for _, ob := range obs {
		if t, _ := ob["tag"].(string); t == tag {
			target = ob
			break
		}
	}
	if target == nil {
		res.Error = "未找到节点: " + tag
		return res
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		res.Error = err.Error()
		return res
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()

	targetType, _ := target["type"].(string)
	remoteSrv := map[string]any{"type": "tcp", "tag": "dns-probe", "server": "8.8.8.8"}
	if targetType == "http" {
		// Residential HTTP proxies commonly allow CONNECT on 443 but block port 53.
		remoteSrv = map[string]any{"type": "https", "tag": "dns-probe", "server": "1.1.1.1", "server_port": 443}
	}
	dnsFinal := "dns-probe"
	if tag == "direct" {
		dnsFinal = "dns-direct"
	} else {
		remoteSrv["detour"] = tag
	}
	testCfg := map[string]any{
		"log": map[string]any{"level": "error"},
		"dns": map[string]any{
			"servers": []map[string]any{
				{"type": "udp", "tag": "dns-direct", "server": "223.5.5.5"},
				remoteSrv,
			},
			"final": dnsFinal,
		},
		"inbounds": []map[string]any{
			{"type": "socks", "tag": "probe-in", "listen": "127.0.0.1", "listen_port": port},
		},
		"outbounds": []map[string]any{target},
		"route": map[string]any{
			"auto_detect_interface":   true,
			"default_mark":            255,
			"default_domain_resolver": "dns-direct",
			"final":                   tag,
		},
	}
	detourTag, _ := target["detour"].(string)
	if targetType == "selector" || targetType == "urltest" || strings.TrimSpace(detourTag) != "" {
		ms := m.LoadMeta()
		for _, ob := range obs {
			if obType, _ := ob["type"].(string); obType == "selector" {
				obTag, _ := ob["tag"].(string)
				for _, g := range ms.Groups {
					if g.Tag == obTag && g.Current != "" {
						ob["default"] = g.Current
						break
					}
				}
			}
		}
		testCfg["outbounds"] = obs
	}

	tmpDir := os.TempDir()
	if _, err := os.Stat(tmpDir); err != nil {
		if m.LogPath != "" {
			tmpDir = filepath.Dir(m.LogPath)
		} else {
			tmpDir = filepath.Dir(m.ConfigPath)
		}
	}
	tmpFile, err := os.CreateTemp(tmpDir, "s8-probe-*.json")
	if err != nil {
		res.Error = err.Error()
		return res
	}
	tmpPath := tmpFile.Name()
	_ = tmpFile.Close()
	defer os.Remove(tmpPath)

	raw, _ := json.Marshal(testCfg)
	if err := os.WriteFile(tmpPath, raw, 0600); err != nil {
		res.Error = err.Error()
		return res
	}

	cmd := exec.Command(m.SingBoxBin, "run", "-c", tmpPath)
	if err := cmd.Start(); err != nil {
		res.Error = err.Error()
		return res
	}
	defer func() {
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
			_, _ = cmd.Process.Wait()
		}
	}()

	proxyAddr := fmt.Sprintf("127.0.0.1:%d", port)
	deadline := time.Now().Add(2500 * time.Millisecond)
	for time.Now().Before(deadline) {
		c, err := net.DialTimeout("tcp", proxyAddr, 150*time.Millisecond)
		if err == nil {
			_ = c.Close()
			break
		}
		time.Sleep(100 * time.Millisecond)
	}

	start := time.Now()
	client := &http.Client{
		Timeout: 5 * time.Second,
		Transport: &http.Transport{
			DisableKeepAlives: true,
			Dial: func(network, addr string) (net.Conn, error) {
				return dialSOCKS5(proxyAddr, addr, 5*time.Second)
			},
		},
	}
	probeURLs := []string{
		"http://ip-api.com/json/?fields=status,query,countryCode,country,city,isp",
		"http://ipinfo.io/json",
		"http://api.ipify.org",
		"http://api64.ipify.org",
	}
	if tag == "direct" {
		probeURLs = []string{
			"http://ip-api.com/json/?lang=zh-CN&fields=status,query,countryCode,country,city,isp",
			"http://ip.3322.net",
			"http://myip.ipip.net",
			"http://api.ipify.org",
		}
	}
	var resp *http.Response
	var body []byte
	for idx, u := range probeURLs {
		req, reqErr := http.NewRequest(http.MethodGet, u, nil)
		if reqErr != nil {
			continue
		}
		req.Header.Set("User-Agent", "curl/8.5.0")
		resp, err = client.Do(req)
		if err != nil {
			continue
		}
		body, _ = io.ReadAll(io.LimitReader(resp.Body, 4096))
		_ = resp.Body.Close()
		if resp.StatusCode == 200 {
			if parsed, ok := parseGeoProbeBody(body); ok {
				res.LatencyMs = time.Since(start).Milliseconds()
				res.OK = true
				res.ExitIP = parsed.ExitIP
				res.CountryCode = parsed.CountryCode
				res.Country = parsed.Country
				res.City = parsed.City
				res.Org = parsed.Org
				if parsed.CountryCode != "" {
					res.SeenCountries = []string{parsed.CountryCode}
				}
				// For anonymous or balancer-like single nodes, send one fast confirmation probe over a fresh
				// TCP connection to a different GeoIP host on the same ephemeral sing-box to immediately catch
				// upstream multi-country rotating pools (e.g. GLaDOS Balancer-B1 / Fast-B1).
				if parsed.CountryCode != "" && tag != "direct" && targetType != "selector" && targetType != "urltest" && isLikelyRotatingTag(tag) {
					confirmURL := "http://ipinfo.io/json"
					if idx > 0 {
						confirmURL = "http://ip-api.com/json/?fields=status,query,countryCode,country,city,isp"
					}
					confirmClient := &http.Client{
						Timeout:   4 * time.Second,
						Transport: client.Transport,
					}
					if cReq, cErr := http.NewRequest(http.MethodGet, confirmURL, nil); cErr == nil {
						cReq.Header.Set("User-Agent", "curl/8.5.0")
						if cResp, cErr := confirmClient.Do(cReq); cErr == nil {
							cBody, _ := io.ReadAll(io.LimitReader(cResp.Body, 4096))
							_ = cResp.Body.Close()
							if cResp.StatusCode == 200 {
								if cParsed, cOK := parseGeoProbeBody(cBody); cOK && cParsed.CountryCode != "" {
									res.SeenCountries = mergeSeenCountries(res.SeenCountries, []string{cParsed.CountryCode})
									res.UnstableRegion = len(res.SeenCountries) >= 2
								}
							}
						}
					}
				}
				return res
			}
		}
	}
	res.LatencyMs = time.Since(start).Milliseconds()
	if err != nil {
		res.Error = err.Error()
	} else if resp != nil {
		res.Error = fmt.Sprintf("HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	} else {
		res.Error = "探测失败"
	}
	return res
}

type geoProbeInfo struct {
	ExitIP      string
	CountryCode string
	Country     string
	City        string
	Org         string
}

func parseGeoProbeBody(raw []byte) (geoProbeInfo, bool) {
	s := strings.TrimSpace(string(raw))
	if s == "" {
		return geoProbeInfo{}, false
	}
	if strings.HasPrefix(s, "{") {
		var m map[string]any
		if err := json.Unmarshal([]byte(s), &m); err == nil {
			if st, ok := m["status"].(string); ok && strings.EqualFold(st, "fail") {
				return geoProbeInfo{}, false
			}
			ip := ""
			for _, k := range []string{"query", "ip"} {
				if v, _ := m[k].(string); net.ParseIP(strings.TrimSpace(v)) != nil {
					ip = strings.TrimSpace(v)
					break
				}
			}
			if ip != "" {
				cc := ""
				for _, k := range []string{"countryCode", "country_code"} {
					if v, _ := m[k].(string); len(strings.TrimSpace(v)) == 2 {
						cc = strings.ToUpper(strings.TrimSpace(v))
						break
					}
				}
				country, _ := m["country"].(string)
				country = strings.TrimSpace(country)
				if cc == "" && len(country) == 2 {
					cc = strings.ToUpper(country)
				}
				city, _ := m["city"].(string)
				org := ""
				for _, k := range []string{"isp", "org", "organization"} {
					if v, _ := m[k].(string); strings.TrimSpace(v) != "" {
						org = strings.TrimSpace(v)
						break
					}
				}
				return geoProbeInfo{
					ExitIP:      ip,
					CountryCode: cc,
					Country:     country,
					City:        strings.TrimSpace(city),
					Org:         org,
				}, true
			}
		}
	}
	if ipStr := extractProbeIP(s); ipStr != "" {
		return geoProbeInfo{ExitIP: ipStr}, true
	}
	return geoProbeInfo{}, false
}

var ipv4TokenRe = regexp.MustCompile(`\b(?:\d{1,3}\.){3}\d{1,3}\b`)

func extractProbeIP(raw string) string {
	s := strings.TrimSpace(raw)
	if net.ParseIP(s) != nil {
		return s
	}
	if m := ipv4TokenRe.FindString(s); m != "" && net.ParseIP(m) != nil {
		return m
	}
	return ""
}

func dialSOCKS5(proxyAddr, targetAddr string, timeout time.Duration) (net.Conn, error) {
	conn, err := net.DialTimeout("tcp", proxyAddr, timeout)
	if err != nil {
		return nil, err
	}
	_ = conn.SetDeadline(time.Now().Add(timeout))
	host, portStr, err := net.SplitHostPort(targetAddr)
	if err != nil {
		_ = conn.Close()
		return nil, err
	}
	port, err := strconv.Atoi(portStr)
	if err != nil {
		_ = conn.Close()
		return nil, err
	}
	// Greeting: VER=5, NMETHODS=1, NO AUTH=0
	if _, err := conn.Write([]byte{0x05, 0x01, 0x00}); err != nil {
		_ = conn.Close()
		return nil, err
	}
	var authResp [2]byte
	if _, err := io.ReadFull(conn, authResp[:]); err != nil || authResp[0] != 0x05 || authResp[1] != 0x00 {
		_ = conn.Close()
		return nil, fmt.Errorf("SOCKS5 握手失败")
	}
	// Connect with domain name (ATYP=0x03) so DNS resolves inside sing-box outbound
	req := make([]byte, 0, 7+len(host))
	req = append(req, 0x05, 0x01, 0x00, 0x03, byte(len(host)))
	req = append(req, host...)
	req = append(req, byte(port>>8), byte(port))
	if _, err := conn.Write(req); err != nil {
		_ = conn.Close()
		return nil, err
	}
	r := bufio.NewReader(conn)
	var hdr [4]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil || hdr[1] != 0x00 {
		_ = conn.Close()
		return nil, fmt.Errorf("SOCKS5 连接目标失败 (rep=%d)", hdr[1])
	}
	switch hdr[3] {
	case 0x01:
		var skip [6]byte
		_, _ = io.ReadFull(r, skip[:])
	case 0x03:
		l, _ := r.ReadByte()
		skip := make([]byte, int(l)+2)
		_, _ = io.ReadFull(r, skip)
	case 0x04:
		var skip [18]byte
		_, _ = io.ReadFull(r, skip[:])
	}
	_ = conn.SetDeadline(time.Time{})
	return conn, nil
}
