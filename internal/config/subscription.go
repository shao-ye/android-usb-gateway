package config

import (
	"crypto/rand"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"s8-panel/internal/uri"
)

// SubscriptionSpec stores a managed proxy subscription definition and its latest sync metadata.
type SubscriptionSpec struct {
	ID            string                 `json:"id"`
	Name          string                 `json:"name"`
	URL           string                 `json:"url"`
	ProxyTag      string                 `json:"proxy_tag,omitempty"`       // "" = direct, or existing outbound/group tag
	TagPrefix     string                 `json:"tag_prefix,omitempty"`      // optional prefix prepended to imported node tags
	IncludeFilter string                 `json:"include_filter,omitempty"`  // comma/pipe separated keywords to keep
	ExcludeFilter string                 `json:"exclude_filter,omitempty"`  // comma/pipe separated keywords to drop
	Detour        string                 `json:"detour,omitempty"`          // optional chained relay for imported nodes
	AutoPort      bool                   `json:"auto_port,omitempty"`       // auto allocate 20001+ mixed ports
	GroupTag      string                 `json:"group_tag,omitempty"`       // optional Smart Proxy Group synced with subscription members
	AutoUpdateMin int                    `json:"auto_update_min,omitempty"` // 0 = manual only
	Enabled       bool                   `json:"enabled"`
	Format        string                 `json:"format,omitempty"`
	NodeTags      []string               `json:"node_tags,omitempty"`
	NodeCount     int                    `json:"node_count,omitempty"`
	LastUpdated   string                 `json:"last_updated,omitempty"`
	LastError     string                 `json:"last_error,omitempty"`
	Userinfo      *uri.SubscriptionUsage `json:"userinfo,omitempty"`
}

// SubscriptionSyncResult summarizes a single subscription fetch & sync execution.
type SubscriptionSyncResult struct {
	Subscription SubscriptionSpec `json:"subscription"`
	Format       string           `json:"format"`
	TotalParsed  int              `json:"total_parsed"`
	Added        int              `json:"added"`
	Updated      int              `json:"updated"`
	Removed      int              `json:"removed"`
	NodeCount    int              `json:"node_count"`
	Warnings     []string         `json:"warnings,omitempty"`
}

func newSubID() string {
	var b [6]byte
	_, _ = rand.Read(b[:])
	return "sub-" + hex.EncodeToString(b[:])
}

func (m *Manager) ListSubscriptions() []SubscriptionSpec {
	ms := m.LoadMeta()
	out := make([]SubscriptionSpec, len(ms.Subscriptions))
	copy(out, ms.Subscriptions)
	return out
}

// SaveSubscription creates or updates a subscription definition in metadata (without fetching yet).
func (m *Manager) SaveSubscription(spec SubscriptionSpec) (SubscriptionSpec, error) {
	spec.Name = strings.TrimSpace(spec.Name)
	spec.URL = strings.TrimSpace(spec.URL)
	spec.ProxyTag = strings.TrimSpace(spec.ProxyTag)
	spec.TagPrefix = strings.TrimSpace(spec.TagPrefix)
	spec.IncludeFilter = strings.TrimSpace(spec.IncludeFilter)
	spec.ExcludeFilter = strings.TrimSpace(spec.ExcludeFilter)
	spec.Detour = strings.TrimSpace(spec.Detour)
	spec.GroupTag = strings.TrimSpace(spec.GroupTag)
	if spec.Name == "" {
		return spec, fmt.Errorf("订阅名称不能为空")
	}
	if spec.URL == "" {
		return spec, fmt.Errorf("订阅链接不能为空")
	}
	u, err := url.Parse(spec.URL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" {
		return spec, fmt.Errorf("订阅链接必须是有效的 http:// 或 https:// URL")
	}
	if spec.AutoUpdateMin < 0 {
		spec.AutoUpdateMin = 0
	}
	if spec.GroupTag == "direct" || spec.GroupTag == "block" || spec.GroupTag == "manual-select" || spec.GroupTag == "auto-select" || spec.GroupTag == CellularOutboundTag {
		return spec, fmt.Errorf("代理组名称不能使用保留名 %q", spec.GroupTag)
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	ms := m.loadMetaUnlocked()
	found := -1
	if spec.ID != "" {
		for i, s := range ms.Subscriptions {
			if s.ID == spec.ID {
				found = i
				break
			}
		}
	}
	if found >= 0 {
		prev := ms.Subscriptions[found]
		spec.NodeTags = prev.NodeTags
		spec.NodeCount = prev.NodeCount
		spec.Format = prev.Format
		spec.LastUpdated = prev.LastUpdated
		spec.LastError = prev.LastError
		spec.Userinfo = prev.Userinfo
		ms.Subscriptions[found] = spec
	} else {
		spec.ID = newSubID()
		ms.Subscriptions = append(ms.Subscriptions, spec)
	}
	if err := m.saveMetaUnlocked(ms); err != nil {
		return spec, err
	}
	if !m.suppressNotify {
		go m.notifyChange("subscription_saved")
	}
	return spec, nil
}

// DeleteSubscription removes a subscription and optionally deletes all nodes owned by it.
func (m *Manager) DeleteSubscription(id string, removeNodes bool) error {
	id = strings.TrimSpace(id)
	if id == "" {
		return fmt.Errorf("缺少订阅 ID")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	ms := m.loadMetaUnlocked()
	idx := -1
	for i, s := range ms.Subscriptions {
		if s.ID == id {
			idx = i
			break
		}
	}
	if idx < 0 {
		return fmt.Errorf("未找到订阅: %s", id)
	}
	sub := ms.Subscriptions[idx]
	ms.Subscriptions = append(ms.Subscriptions[:idx], ms.Subscriptions[idx+1:]...)

	if !removeNodes || len(sub.NodeTags) == 0 {
		if err := m.saveMetaUnlocked(ms); err != nil {
			return err
		}
		if !m.suppressNotify {
			go m.notifyChange("subscription_deleted")
		}
		return nil
	}

	cfg, err := m.loadRawUnlocked()
	if err != nil {
		return err
	}
	toRemove := map[string]bool{}
	for _, t := range sub.NodeTags {
		if t != "" && t != "direct" && t != CellularOutboundTag {
			toRemove[t] = true
		}
	}
	existing := extractOutboundList(cfg)
	var filtered []map[string]any
	for _, ob := range existing {
		t, _ := ob["tag"].(string)
		if toRemove[t] {
			delete(ms.Ports, t)
			delete(ms.XrayNodes, t)
			delete(ms.TestResults, t)
			continue
		}
		filtered = append(filtered, ob)
	}
	cleanDanglingOutboundRefs(cfg, &ms, filtered, toRemove)
	cfg["outbounds"] = filtered
	return m.applyConfigWithSyncUnlocked(cfg, ms)
}

func cleanDanglingOutboundRefs(cfg map[string]any, ms *MetaStore, keptObs []map[string]any, removed map[string]bool) {
	if len(removed) == 0 {
		return
	}
	fallback := "direct"
	for _, ob := range keptObs {
		t, _ := ob["tag"].(string)
		tp, _ := ob["type"].(string)
		if t != "" && tp != "direct" && tp != "block" && tp != "selector" && tp != "urltest" {
			fallback = t
			break
		}
	}
	if routeMap, ok := cfg["route"].(map[string]any); ok {
		if f, _ := routeMap["final"].(string); removed[f] {
			routeMap["final"] = fallback
		}
		for _, rm := range extractMapSlice(routeMap["rules"]) {
			if ob, _ := rm["outbound"].(string); removed[ob] {
				rm["outbound"] = fallback
			}
		}
	}
	for i := range ms.Rules {
		if removed[ms.Rules[i].Outbound] {
			ms.Rules[i].Outbound = fallback
		}
	}
	for mac, b := range ms.MACBindings {
		if removed[b.Outbound] {
			b.Outbound = fallback
			ms.MACBindings[mac] = b
		}
	}
	for i := range ms.Groups {
		var kept []string
		for _, mem := range ms.Groups[i].Members {
			if !removed[mem] {
				kept = append(kept, mem)
			}
		}
		ms.Groups[i].Members = kept
		if removed[ms.Groups[i].Current] {
			if len(kept) > 0 {
				ms.Groups[i].Current = kept[0]
			} else {
				ms.Groups[i].Current = "direct"
			}
		}
	}
	for _, ob := range keptObs {
		if d, _ := ob["detour"].(string); removed[strings.TrimSpace(d)] {
			delete(ob, "detour")
		}
	}
}

func splitFilterTerms(raw string) []string {
	var out []string
	for _, f := range strings.FieldsFunc(raw, func(r rune) bool {
		return r == ',' || r == '，' || r == '|' || r == '\n' || r == ';'
	}) {
		f = strings.ToLower(strings.TrimSpace(f))
		if f != "" {
			out = append(out, f)
		}
	}
	return out
}

func matchesSubscriptionFilter(tag, includeRaw, excludeRaw string) bool {
	lower := strings.ToLower(tag)
	if inc := splitFilterTerms(includeRaw); len(inc) > 0 {
		ok := false
		for _, kw := range inc {
			if strings.Contains(lower, kw) {
				ok = true
				break
			}
		}
		if !ok {
			return false
		}
	}
	if exc := splitFilterTerms(excludeRaw); len(exc) > 0 {
		for _, kw := range exc {
			if strings.Contains(lower, kw) {
				return false
			}
		}
	}
	return true
}

// SyncSubscriptionNodes reconciles a subscription's parsed nodes into sing-box outbounds
// without modifying or overwriting any manual nodes or other subscriptions' nodes.
func (m *Manager) SyncSubscriptionNodes(subID string, parsed []uri.ParsedNode, format string, usage *uri.SubscriptionUsage, warns []string) (SubscriptionSyncResult, error) {
	var res SubscriptionSyncResult
	res.Format = format
	res.TotalParsed = len(parsed)
	res.Warnings = warns

	m.mu.Lock()
	defer m.mu.Unlock()
	cfg, err := m.loadRawUnlocked()
	if err != nil {
		return res, err
	}
	ms := m.loadMetaUnlocked()
	subIdx := -1
	for i, s := range ms.Subscriptions {
		if s.ID == subID {
			subIdx = i
			break
		}
	}
	if subIdx < 0 {
		return res, fmt.Errorf("未找到订阅: %s", subID)
	}
	sub := ms.Subscriptions[subIdx]

	// Filter nodes by IncludeFilter / ExcludeFilter
	var filtered []uri.ParsedNode
	for _, n := range parsed {
		tag, _ := n.Outbound["tag"].(string)
		if !matchesSubscriptionFilter(tag, sub.IncludeFilter, sub.ExcludeFilter) {
			continue
		}
		filtered = append(filtered, n)
	}
	if len(filtered) == 0 {
		sub.LastError = fmt.Sprintf("解析到 %d 个节点，但全部被关键词过滤条件排除了", len(parsed))
		ms.Subscriptions[subIdx] = sub
		_ = m.saveMetaUnlocked(ms)
		return res, fmt.Errorf("%s", sub.LastError)
	}

	prevOwned := map[string]bool{}
	for _, t := range sub.NodeTags {
		if t != "" {
			prevOwned[t] = true
		}
	}

	existing := extractOutboundList(cfg)
	// Build map of tags owned by manual nodes or other subscriptions (never overwritten!)
	externalTags := map[string]bool{}
	var keptObs []map[string]any
	for _, ob := range existing {
		t, _ := ob["tag"].(string)
		if prevOwned[t] {
			continue
		}
		if t != "" {
			externalTags[t] = true
		}
		keptObs = append(keptObs, ob)
	}

	usedPorts := map[int]string{}
	for tag, p := range ms.Ports {
		if p > 0 && !prevOwned[tag] {
			usedPorts[p] = tag
		}
	}
	prevPorts := map[string]int{}
	for tag := range prevOwned {
		if p := ms.Ports[tag]; p > 0 {
			prevPorts[tag] = p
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

	seenNew := map[string]bool{}
	var newTags []string
	var newObs []map[string]any
	for _, n := range filtered {
		ob := n.Outbound
		normalizeVMessOutbounds([]map[string]any{ob})
		rawTag, _ := ob["tag"].(string)
		tag := strings.TrimSpace(rawTag)
		if sub.TagPrefix != "" && !strings.HasPrefix(tag, sub.TagPrefix) {
			tag = sub.TagPrefix + tag
		}
		if tag == "" {
			tag = fmt.Sprintf("%s-Node", sub.Name)
		}
		// Never collide with manual/external tags or earlier nodes in the same batch
		if externalTags[tag] || seenNew[tag] {
			base := tag
			num := 2
			for {
				cand := fmt.Sprintf("%s-%d", base, num)
				if !externalTags[cand] && !seenNew[cand] {
					tag = cand
					break
				}
				num++
			}
		}
		ob["tag"] = tag
		if sub.Detour != "" && n.XrayOutbound == nil && sub.Detour != tag {
			ob["detour"] = sub.Detour
		}
		seenNew[tag] = true
		newTags = append(newTags, tag)
		newObs = append(newObs, ob)

		if prevOwned[tag] {
			res.Updated++
		} else {
			res.Added++
		}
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
		if p := prevPorts[tag]; p > 0 && usedPorts[p] == "" {
			ms.Ports[tag] = p
			usedPorts[p] = tag
		} else if sub.AutoPort {
			if p := nextFreePort(); p > 0 {
				ms.Ports[tag] = p
				usedPorts[p] = tag
			}
		}
	}

	removedMap := map[string]bool{}
	for oldTag := range prevOwned {
		if !seenNew[oldTag] {
			removedMap[oldTag] = true
			delete(ms.Ports, oldTag)
			delete(ms.XrayNodes, oldTag)
			delete(ms.TestResults, oldTag)
			res.Removed++
		}
	}

	allObs := append(keptObs, newObs...)
	cleanDanglingOutboundRefs(cfg, &ms, allObs, removedMap)

	// Optionally sync a managed Smart Proxy Group with this subscription's nodes
	if sub.GroupTag != "" && len(newTags) > 0 {
		grpIdx := -1
		for i, g := range ms.Groups {
			if g.Tag == sub.GroupTag {
				grpIdx = i
				break
			}
		}
		if grpIdx >= 0 {
			ms.Groups[grpIdx].Members = append([]string(nil), newTags...)
			if !seenNew[ms.Groups[grpIdx].Current] {
				ms.Groups[grpIdx].Current = newTags[0]
			}
		} else {
			ms.Groups = append(ms.Groups, ProxyGroupSpec{
				Tag:               sub.GroupTag,
				Members:           append([]string(nil), newTags...),
				Current:           newTags[0],
				Strategy:          "stable",
				IntervalSec:       60,
				FailThreshold:     2,
				CooldownSec:     300,
				SwitchMarginPct: 25,
				Enabled:         boolPtr(true),
			})
		}
	}

	sub.Format = format
	sub.NodeTags = newTags
	sub.NodeCount = len(newTags)
	sub.LastUpdated = time.Now().Format("2006-01-02 15:04:05")
	sub.LastError = ""
	if usage != nil {
		sub.Userinfo = usage
	}
	ms.Subscriptions[subIdx] = sub
	cfg["outbounds"] = allObs

	if err := m.applyConfigWithSyncUnlocked(cfg, ms); err != nil {
		// Record failure message on metadata so user can inspect why sync failed
		msFail := m.loadMetaUnlocked()
		for i := range msFail.Subscriptions {
			if msFail.Subscriptions[i].ID == subID {
				msFail.Subscriptions[i].LastError = err.Error()
				break
			}
		}
		_ = m.saveMetaUnlocked(msFail)
		return res, err
	}
	res.Subscription = sub
	res.NodeCount = len(newTags)
	return res, nil
}

// RecordSubscriptionError persists the latest fetch/parse error on a subscription without modifying nodes.
func (m *Manager) RecordSubscriptionError(subID, errMsg string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	ms := m.loadMetaUnlocked()
	for i := range ms.Subscriptions {
		if ms.Subscriptions[i].ID == subID {
			ms.Subscriptions[i].LastError = strings.TrimSpace(errMsg)
			_ = m.saveMetaUnlocked(ms)
			return
		}
	}
}

// FetchURLViaOutbound downloads a subscription URL either directly or routed through an existing outbound/group.
func (m *Manager) FetchURLViaOutbound(proxyTag, rawURL string, tlsCfg *tls.Config) ([]byte, http.Header, error) {
	proxyTag = strings.TrimSpace(proxyTag)
	doHTTP := func(transport *http.Transport) ([]byte, http.Header, error) {
		if tlsCfg != nil {
			transport.TLSClientConfig = tlsCfg
		}
		client := &http.Client{
			Timeout:   25 * time.Second,
			Transport: transport,
		}
		req, err := http.NewRequest(http.MethodGet, rawURL, nil)
		if err != nil {
			return nil, nil, err
		}
		// Advertise sing-box 1.14+ so providers like GLaDOS return full modern sing-box JSON / AnyTLS nodes.
		req.Header.Set("User-Agent", "sing-box/1.14.4")
		req.Header.Set("Accept", "*/*")
		resp, err := client.Do(req)
		if err != nil {
			return nil, nil, err
		}
		defer resp.Body.Close()
		body, err := io.ReadAll(io.LimitReader(resp.Body, 8*1024*1024))
		if err != nil {
			return nil, resp.Header, err
		}
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			snippet := strings.TrimSpace(string(body))
			if len(snippet) > 160 {
				snippet = snippet[:160] + "..."
			}
			return nil, resp.Header, fmt.Errorf("订阅服务器返回 HTTP %d: %s", resp.StatusCode, snippet)
		}
		return body, resp.Header, nil
	}

	if proxyTag == "" || proxyTag == "direct" {
		return doHTTP(&http.Transport{
			DialContext: (&net.Dialer{Timeout: 10 * time.Second}).DialContext,
		})
	}

	// Fast path: if the chosen proxy/group already has a local mixed port, dial through 127.0.0.1:<port> directly.
	ms := m.LoadMeta()
	if port := ms.Ports[proxyTag]; port > 0 {
		proxyAddr := fmt.Sprintf("127.0.0.1:%d", port)
		if c, err := net.DialTimeout("tcp", proxyAddr, 300*time.Millisecond); err == nil {
			_ = c.Close()
			return doHTTP(&http.Transport{
				Dial: func(network, addr string) (net.Conn, error) {
					return dialSOCKS5(proxyAddr, addr, 15*time.Second)
				},
			})
		}
	}

	// Fallback: spawn a temporary sing-box SOCKS5 bridge targeting proxyTag (same pattern as TestOutbound).
	if m.SingBoxBin == "" {
		return nil, nil, fmt.Errorf("未配置 sing-box 路径，无法经由 %s 拉取订阅", proxyTag)
	}
	cfg, err := m.LoadRaw()
	if err != nil {
		return nil, nil, err
	}
	obs := extractOutboundList(cfg)
	var target map[string]any
	for _, ob := range obs {
		if t, _ := ob["tag"].(string); t == proxyTag {
			target = ob
			break
		}
	}
	if target == nil {
		return nil, nil, fmt.Errorf("未找到拉取代理节点: %s", proxyTag)
	}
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

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, nil, err
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()

	targetType, _ := target["type"].(string)
	remoteSrv := map[string]any{"type": "tcp", "tag": "dns-sub", "server": "8.8.8.8", "detour": proxyTag}
	if targetType == "http" {
		remoteSrv = map[string]any{"type": "https", "tag": "dns-sub", "server": "1.1.1.1", "server_port": 443, "detour": proxyTag}
	}
	tmpCfg := map[string]any{
		"log": map[string]any{"level": "error"},
		"dns": map[string]any{
			"servers": []map[string]any{
				{"type": "udp", "tag": "dns-direct", "server": "223.5.5.5"},
				remoteSrv,
			},
			"final": "dns-sub",
		},
		"inbounds": []map[string]any{
			{"type": "socks", "tag": "sub-in", "listen": "127.0.0.1", "listen_port": port},
		},
		"outbounds": obs,
		"route": map[string]any{
			"auto_detect_interface":   true,
			"default_mark":            255,
			"default_domain_resolver": "dns-direct",
			"final":                   proxyTag,
		},
	}
	tmpDir := os.TempDir()
	if _, err := os.Stat(tmpDir); err != nil {
		tmpDir = filepath.Dir(m.ConfigPath)
	}
	tmpFile, err := os.CreateTemp(tmpDir, "s8-sub-*.json")
	if err != nil {
		return nil, nil, err
	}
	tmpPath := tmpFile.Name()
	_ = tmpFile.Close()
	defer os.Remove(tmpPath)

	raw, _ := json.Marshal(tmpCfg)
	if err := os.WriteFile(tmpPath, raw, 0600); err != nil {
		return nil, nil, err
	}
	cmd := exec.Command(m.SingBoxBin, "run", "-c", tmpPath)
	if err := cmd.Start(); err != nil {
		return nil, nil, err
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
	return doHTTP(&http.Transport{
		Dial: func(network, addr string) (net.Conn, error) {
			return dialSOCKS5(proxyAddr, addr, 15*time.Second)
		},
	})
}
