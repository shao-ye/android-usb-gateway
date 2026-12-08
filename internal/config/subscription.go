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
	"sort"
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
	GroupTag        string                 `json:"group_tag,omitempty"`        // optional Smart Proxy Group (or prefix in "region" mode)
	GroupMode       string                 `json:"group_mode,omitempty"`       // "" / "single" = one group; "region" = split into <GroupTag>-<CC> with LockedRegion
	SelectedRegions []string               `json:"selected_regions,omitempty"` // optional ISO-2 allowlist in "region" mode; empty = all stable detected regions
	ExcludeUnstable *bool                  `json:"exclude_unstable,omitempty"` // default true: auto-isolate dynamic multi-country rotating nodes from region groups
	ManagedGroups   []string               `json:"managed_groups,omitempty"`   // auto-managed region group tags owned by this subscription
	AutoUpdateMin   int                    `json:"auto_update_min,omitempty"`  // 0 = manual only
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
	Invalidated  int              `json:"invalidated,omitempty"`
	Evicted      int              `json:"evicted,omitempty"`
	NodeCount    int              `json:"node_count"`
	NeedsProbe   []string         `json:"needs_probe,omitempty"`
	Warnings     []string         `json:"warnings,omitempty"`
}

func (s SubscriptionSpec) IsExcludeUnstable() bool {
	return s.ExcludeUnstable == nil || *s.ExcludeUnstable
}

// EffectiveGroupPrefix returns the proxy group tag (or prefix in region mode).
// When GroupMode is "region" (or explicit "single") and GroupTag is left blank,
// it falls back to the subscription Name so users don't have to type the name twice.
func (s SubscriptionSpec) EffectiveGroupPrefix() string {
	if s.GroupMode == "none" {
		return ""
	}
	if gt := strings.TrimSpace(s.GroupTag); gt != "" {
		return gt
	}
	if s.GroupMode == "region" || s.GroupMode == "single" {
		name := strings.TrimSpace(s.Name)
		if name != "" && name != "direct" && name != "block" && name != "manual-select" && name != "auto-select" && name != CellularOutboundTag {
			return name
		}
	}
	return ""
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
	spec.GroupMode = strings.ToLower(strings.TrimSpace(spec.GroupMode))
	if spec.GroupMode != "region" && spec.GroupMode != "single" && spec.GroupMode != "none" {
		spec.GroupMode = ""
	}
	spec.SelectedRegions = mergeSeenCountries(spec.SelectedRegions)
	if spec.ExcludeUnstable == nil {
		spec.ExcludeUnstable = boolPtr(true)
	}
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
		spec.ManagedGroups = prev.ManagedGroups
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
	// and snapshot endpoint signatures of previously owned nodes so server changes invalidate stale GeoIP cache.
	externalTags := map[string]bool{}
	prevObSig := map[string]string{}
	var keptObs []map[string]any
	for _, ob := range existing {
		t, _ := ob["tag"].(string)
		if prevOwned[t] {
			var xs *XrayNodeSpec
			if x, ok := ms.XrayNodes[t]; ok {
				xc := x
				xs = &xc
			}
			prevObSig[t] = outboundEndpointSig(ob, xs)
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
		var newXraySpec *XrayNodeSpec
		if n.XrayOutbound != nil {
			specCopy := XrayNodeSpec{
				Protocol: n.Protocol,
				Server:   n.Server,
				Port:     n.ServerPort,
				Outbound: n.XrayOutbound,
			}
			ms.XrayNodes[tag] = specCopy
			newXraySpec = &specCopy
		} else {
			delete(ms.XrayNodes, tag)
		}
		// If the node's endpoint (type/server/port) changed during sync, invalidate stale GeoIP cache
		// so a relocated server is never trusted with yesterday's country.
		newSig := outboundEndpointSig(ob, newXraySpec)
		if prevOwned[tag] {
			if prevSig, ok := prevObSig[tag]; ok && prevSig != newSig {
				if _, hadRes := ms.TestResults[tag]; hadRes {
					delete(ms.TestResults, tag)
					res.Invalidated++
				}
			}
		}
		if tr, ok := ms.TestResults[tag]; !ok || !tr.OK || len(strings.TrimSpace(tr.CountryCode)) != 2 {
			res.NeedsProbe = append(res.NeedsProbe, tag)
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

	// Optionally sync a managed Smart Proxy Group (single mode); region mode is reconciled below.
	singleGroupTag := sub.EffectiveGroupPrefix()
	if singleGroupTag != "" && sub.GroupMode != "region" && sub.GroupMode != "none" && len(newTags) > 0 {
		grpIdx := -1
		for i, g := range ms.Groups {
			if g.Tag == singleGroupTag {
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
				Tag:             singleGroupTag,
				Members:         append([]string(nil), newTags...),
				Current:         newTags[0],
				Strategy:        "stable",
				IntervalSec:     60,
				FailThreshold:   2,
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

	// Reconcile region-split subscription groups AND evict any drifted members from locked-region groups.
	_, evicted, _ := reconcileRegionGroupsUnlocked(cfg, &ms)
	res.Evicted = evicted
	sub = ms.Subscriptions[subIdx]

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

func outboundEndpointSig(ob map[string]any, xraySpec *XrayNodeSpec) string {
	if xraySpec != nil {
		return fmt.Sprintf("xray|%s|%s|%d", strings.ToLower(strings.TrimSpace(xraySpec.Protocol)), strings.ToLower(strings.TrimSpace(xraySpec.Server)), xraySpec.Port)
	}
	if ob == nil {
		return ""
	}
	tp, _ := ob["type"].(string)
	srv, _ := ob["server"].(string)
	var port int
	switch v := ob["server_port"].(type) {
	case float64:
		port = int(v)
	case int:
		port = v
	}
	return fmt.Sprintf("%s|%s|%d", strings.ToLower(strings.TrimSpace(tp)), strings.ToLower(strings.TrimSpace(srv)), port)
}

var flagToCountryCode = map[string]string{
	"🇺🇸": "US", "🇯🇵": "JP", "🇸🇬": "SG", "🇭🇰": "HK", "🇹🇼": "TW",
	"🇩🇪": "DE", "🇬🇧": "GB", "🇰🇷": "KR", "🇨🇦": "CA", "🇦🇺": "AU",
	"🇳🇱": "NL", "🇫🇷": "FR", "🇮🇳": "IN", "🇧🇷": "BR", "🇷🇺": "RU",
	"🇹🇷": "TR", "🇲🇾": "MY", "🇹🇭": "TH", "🇻🇳": "VN", "🇵🇭": "PH",
	"🇮🇩": "ID", "🇮🇹": "IT", "🇪🇸": "ES", "🇨🇭": "CH", "🇸🇪": "SE",
	"🇮🇪": "IE", "🇫🇮": "FI", "🇳🇴": "NO", "🇵🇱": "PL", "🇦🇷": "AR",
	"🇲🇽": "MX", "🇿🇦": "ZA", "🇦🇪": "AE",
}

var regionKeywordPairs = []struct {
	kw string
	cc string
}{
	{"美国", "US"}, {"洛杉矶", "US"}, {"硅谷", "US"}, {"圣何塞", "US"}, {"西雅图", "US"},
	{"纽约", "US"}, {"芝加哥", "US"}, {"达拉斯", "US"}, {"亚特兰大", "US"}, {"迈阿密", "US"},
	{"united states", "US"}, {"america", "US"}, {"los angeles", "US"}, {"san jose", "US"},
	{"silicon valley", "US"}, {"seattle", "US"}, {"new york", "US"}, {"dallas", "US"},
	{"chicago", "US"}, {"miami", "US"}, {"ashburn", "US"}, {"oklahoma", "US"},
	{"日本", "JP"}, {"东京", "JP"}, {"大阪", "JP"}, {"japan", "JP"}, {"tokyo", "JP"}, {"osaka", "JP"},
	{"新加坡", "SG"}, {"狮城", "SG"}, {"singapore", "SG"},
	{"香港", "HK"}, {"hong kong", "HK"}, {"hongkong", "HK"},
	{"台湾", "TW"}, {"台北", "TW"}, {"taiwan", "TW"}, {"taipei", "TW"},
	{"德国", "DE"}, {"法兰克福", "DE"}, {"germany", "DE"}, {"frankfurt", "DE"},
	{"英国", "GB"}, {"伦敦", "GB"}, {"united kingdom", "GB"}, {"london", "GB"}, {"britain", "GB"},
	{"韩国", "KR"}, {"首尔", "KR"}, {"korea", "KR"}, {"seoul", "KR"},
	{"加拿大", "CA"}, {"多伦多", "CA"}, {"温哥华", "CA"}, {"canada", "CA"}, {"toronto", "CA"}, {"vancouver", "CA"},
	{"澳大利亚", "AU"}, {"澳洲", "AU"}, {"悉尼", "AU"}, {"australia", "AU"}, {"sydney", "AU"}, {"melbourne", "AU"},
	{"荷兰", "NL"}, {"阿姆斯特丹", "NL"}, {"netherlands", "NL"}, {"amsterdam", "NL"},
	{"法国", "FR"}, {"巴黎", "FR"}, {"france", "FR"}, {"paris", "FR"},
	{"印度", "IN"}, {"孟买", "IN"}, {"india", "IN"}, {"mumbai", "IN"},
	{"土耳其", "TR"}, {"turkey", "TR"}, {"istanbul", "TR"},
	{"俄罗斯", "RU"}, {"莫斯科", "RU"}, {"russia", "RU"}, {"moscow", "RU"},
	{"马来西亚", "MY"}, {"malaysia", "MY"},
	{"瑞士", "CH"}, {"苏黎世", "CH"}, {"switzerland", "CH"}, {"zurich", "CH"},
	{"泰国", "TH"}, {"曼谷", "TH"}, {"thailand", "TH"}, {"bangkok", "TH"},
	{"越南", "VN"}, {"vietnam", "VN"},
	{"菲律宾", "PH"}, {"philippines", "PH"},
	{"印尼", "ID"}, {"印度尼西亚", "ID"}, {"indonesia", "ID"},
	{"意大利", "IT"}, {"米兰", "IT"}, {"italy", "IT"}, {"milan", "IT"},
	{"西班牙", "ES"}, {"马德里", "ES"}, {"spain", "ES"}, {"madrid", "ES"},
	{"巴西", "BR"}, {"圣保罗", "BR"}, {"brazil", "BR"},
	{"瑞典", "SE"}, {"sweden", "SE"},
	{"爱尔兰", "IE"}, {"ireland", "IE"},
	{"波兰", "PL"}, {"poland", "PL"},
	{"阿联酋", "AE"}, {"迪拜", "AE"}, {"dubai", "AE"},
}

var regionTokenMap = map[string]string{
	"US": "US", "USA": "US",
	"JP": "JP", "JPN": "JP",
	"SG": "SG", "SGP": "SG",
	"HK": "HK", "HKG": "HK",
	"TW": "TW", "TWN": "TW",
	"DE": "DE", "DEU": "DE",
	"GB": "GB", "UK": "GB", "GBR": "GB",
	"KR": "KR", "KOR": "KR",
	"CA": "CA", "CAN": "CA",
	"AU": "AU", "AUS": "AU",
	"NL": "NL", "NLD": "NL",
	"FR": "FR", "FRA": "FR",
	"IND": "IN",
	"TR": "TR", "TUR": "TR",
	"RU": "RU", "RUS": "RU",
	"MY": "MY", "MYS": "MY",
	"CH": "CH", "CHE": "CH",
	"SE": "SE", "SWE": "SE",
	"IE": "IE", "IRL": "IE",
	"BR": "BR", "BRA": "BR",
	"PL": "PL", "POL": "PL",
	"FI": "FI", "NO": "NO", "MX": "MX", "AR": "AR",
	"TH": "TH", "VN": "VN", "PH": "PH", "ID": "ID", "ZA": "ZA", "AE": "AE",
}

// InferNodeRegion determines a node's ISO-2 country code.
// Priority 1: verified GeoIP TestResult.CountryCode (verified=true).
// Priority 2: conservative flag/keyword/token match on tag name (verified=false).
// Anonymous tags like "Fast-B1-1" return ("", false) so they are never mixed into a country group before probing.
func InferNodeRegion(tag string, tr *TestResult) (string, bool) {
	if tr != nil && tr.OK {
		cc := strings.ToUpper(strings.TrimSpace(tr.CountryCode))
		if len(cc) == 2 && cc[0] >= 'A' && cc[0] <= 'Z' && cc[1] >= 'A' && cc[1] <= 'Z' {
			return cc, true
		}
	}
	for flag, cc := range flagToCountryCode {
		if strings.Contains(tag, flag) {
			return cc, false
		}
	}
	lower := strings.ToLower(tag)
	for _, p := range regionKeywordPairs {
		if strings.Contains(lower, p.kw) {
			return p.cc, false
		}
	}
	tokens := strings.FieldsFunc(strings.ToUpper(tag), func(r rune) bool {
		return !((r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9'))
	})
	for _, tok := range tokens {
		if cc, ok := regionTokenMap[tok]; ok {
			return cc, false
		}
	}
	return "", false
}

func stringSlicesEqual(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func isGroupReferenced(cfg map[string]any, ms *MetaStore, groupTag string) bool {
	if ms.Ports[groupTag] > 0 {
		return true
	}
	if routeMap, ok := cfg["route"].(map[string]any); ok {
		if f, _ := routeMap["final"].(string); f == groupTag {
			return true
		}
		for _, rm := range extractMapSlice(routeMap["rules"]) {
			if ob, _ := rm["outbound"].(string); ob == groupTag {
				return true
			}
		}
	}
	for _, r := range ms.Rules {
		if r.Outbound == groupTag {
			return true
		}
	}
	for _, b := range ms.MACBindings {
		if b.Outbound == groupTag {
			return true
		}
	}
	for _, ob := range extractOutboundList(cfg) {
		if d, _ := ob["detour"].(string); strings.TrimSpace(d) == groupTag {
			return true
		}
	}
	return false
}

func removeSelectorOutbound(cfg map[string]any, tag string) {
	obs := extractOutboundList(cfg)
	var kept []map[string]any
	for _, ob := range obs {
		t, _ := ob["tag"].(string)
		tp, _ := ob["type"].(string)
		if t == tag && tp == "selector" {
			continue
		}
		kept = append(kept, ob)
	}
	cfg["outbounds"] = kept
}

// reconcileRegionGroupsUnlocked updates region-split subscription groups (<GroupTag>-<CC>)
// and evicts any node whose verified GeoIP CountryCode contradicts a group's LockedRegion.
func reconcileRegionGroupsUnlocked(cfg map[string]any, ms *MetaStore) (updatedGroups int, evicted int, changed bool) {
	obs := extractOutboundList(cfg)
	validNode := map[string]bool{}
	nonGroupTag := map[string]bool{}
	for _, ob := range obs {
		t, _ := ob["tag"].(string)
		tp, _ := ob["type"].(string)
		if t == "" {
			continue
		}
		if tp != "selector" && tp != "urltest" && tp != "block" {
			validNode[t] = true
			nonGroupTag[t] = true
		}
	}
	countedGroup := map[string]bool{}
	markGroup := func(tag string) {
		if !countedGroup[tag] {
			countedGroup[tag] = true
			updatedGroups++
		}
		changed = true
	}

	// 1. Reconcile subscriptions configured with GroupMode == "region" (or clean up if switched to "none")
	for si := range ms.Subscriptions {
		sub := &ms.Subscriptions[si]
		if sub.GroupMode == "none" && len(sub.ManagedGroups) > 0 {
			for _, oldTag := range sub.ManagedGroups {
				for gi, g := range ms.Groups {
					if g.Tag == oldTag {
						ms.Groups = append(ms.Groups[:gi], ms.Groups[gi+1:]...)
						removeSelectorOutbound(cfg, oldTag)
						delete(ms.Ports, oldTag)
						delete(ms.TestResults, oldTag)
						cleanDanglingOutboundRefs(cfg, ms, extractOutboundList(cfg), map[string]bool{oldTag: true})
						markGroup(oldTag)
						break
					}
				}
			}
			sub.ManagedGroups = nil
			changed = true
			continue
		}
		prefix := sub.EffectiveGroupPrefix()
		if sub.GroupMode != "region" || prefix == "" {
			continue
		}
		excludeUnstable := sub.IsExcludeUnstable()
		selectedSet := map[string]bool{}
		for _, rawCC := range sub.SelectedRegions {
			cc := strings.ToUpper(strings.TrimSpace(rawCC))
			if len(cc) == 2 {
				selectedSet[cc] = true
			}
		}
		verifiedBuckets := map[string][]string{}
		inferredBuckets := map[string][]string{}
		allCCs := map[string]bool{}
		for _, tag := range sub.NodeTags {
			if !validNode[tag] {
				continue
			}
			var trPtr *TestResult
			if tr, ok := ms.TestResults[tag]; ok {
				if excludeUnstable && tr.UnstableRegion {
					continue
				}
				// Do not include nodes already probed as unreachable via name-only fallback
				if !tr.OK && tr.TestedAt != "" {
					continue
				}
				tc := tr
				trPtr = &tc
			}
			cc, verified := InferNodeRegion(tag, trPtr)
			if cc == "" {
				continue
			}
			if len(selectedSet) > 0 && !selectedSet[cc] {
				continue
			}
			allCCs[cc] = true
			if verified {
				verifiedBuckets[cc] = append(verifiedBuckets[cc], tag)
			} else {
				inferredBuckets[cc] = append(inferredBuckets[cc], tag)
			}
		}
		ccs := make([]string, 0, len(allCCs))
		for cc := range allCCs {
			ccs = append(ccs, cc)
		}
		sort.Strings(ccs)

		desiredSet := map[string]bool{}
		var nextManaged []string
		for _, cc := range ccs {
			gTag := fmt.Sprintf("%s-%s", prefix, cc)
			if nonGroupTag[gTag] {
				continue
			}
			members := append([]string(nil), verifiedBuckets[cc]...)
			members = append(members, inferredBuckets[cc]...)
			if len(members) == 0 {
				continue
			}
			desiredSet[gTag] = true
			nextManaged = append(nextManaged, gTag)

			memSet := map[string]bool{}
			for _, m := range members {
				memSet[m] = true
			}
			grpIdx := -1
			for gi, g := range ms.Groups {
				if g.Tag == gTag {
					grpIdx = gi
					break
				}
			}
			if grpIdx >= 0 {
				g := &ms.Groups[grpIdx]
				gChanged := !stringSlicesEqual(g.Members, members) || !strings.EqualFold(g.LockedRegion, cc)
				if !memSet[g.Current] {
					g.Current = members[0]
					gChanged = true
				}
				if gChanged {
					g.Members = append([]string(nil), members...)
					g.LockedRegion = cc
					markGroup(gTag)
				}
			} else {
				ms.Groups = append(ms.Groups, ProxyGroupSpec{
					Tag:             gTag,
					Members:         append([]string(nil), members...),
					Current:         members[0],
					Strategy:        "stable",
					IntervalSec:     60,
					FailThreshold:   2,
					CooldownSec:     300,
					SwitchMarginPct: 25,
					LockedRegion:    cc,
					Enabled:         boolPtr(true),
				})
				markGroup(gTag)
			}
		}

		// Clean up previously managed (or matching <prefix>-<CC> locked) region groups that are no longer desired
		cleanupSet := map[string]bool{}
		var cleanupTags []string
		for _, oldTag := range sub.ManagedGroups {
			if !desiredSet[oldTag] && !cleanupSet[oldTag] {
				cleanupSet[oldTag] = true
				cleanupTags = append(cleanupTags, oldTag)
			}
		}
		for _, g := range ms.Groups {
			lr := strings.ToUpper(strings.TrimSpace(g.LockedRegion))
			if lr != "" && g.Tag == fmt.Sprintf("%s-%s", prefix, lr) && !desiredSet[g.Tag] && !cleanupSet[g.Tag] {
				cleanupSet[g.Tag] = true
				cleanupTags = append(cleanupTags, g.Tag)
			}
		}
		for _, oldTag := range cleanupTags {
			grpIdx := -1
			for gi, g := range ms.Groups {
				if g.Tag == oldTag {
					grpIdx = gi
					break
				}
			}
			if grpIdx < 0 {
				continue
			}
			oldCC := strings.ToUpper(strings.TrimSpace(ms.Groups[grpIdx].LockedRegion))
			if oldCC == "" && strings.HasPrefix(oldTag, prefix+"-") {
				oldCC = strings.ToUpper(strings.TrimPrefix(oldTag, prefix+"-"))
			}
			explicitlyUnselected := len(selectedSet) > 0 && !selectedSet[oldCC]
			if explicitlyUnselected || !isGroupReferenced(cfg, ms, oldTag) {
				ms.Groups = append(ms.Groups[:grpIdx], ms.Groups[grpIdx+1:]...)
				removeSelectorOutbound(cfg, oldTag)
				delete(ms.Ports, oldTag)
				delete(ms.TestResults, oldTag)
				cleanDanglingOutboundRefs(cfg, ms, extractOutboundList(cfg), map[string]bool{oldTag: true})
				markGroup(oldTag)
			} else {
				// Region is still desired and referenced (e.g., temporary outage): keep placeholder alive
				nextManaged = append(nextManaged, oldTag)
				if len(ms.Groups[grpIdx].Members) > 0 && !(len(ms.Groups[grpIdx].Members) == 1 && ms.Groups[grpIdx].Members[0] == "direct") {
					ms.Groups[grpIdx].Members = nil
					ms.Groups[grpIdx].Current = "direct"
					markGroup(oldTag)
				}
			}
		}
		sort.Strings(nextManaged)
		if !stringSlicesEqual(sub.ManagedGroups, nextManaged) {
			sub.ManagedGroups = nextManaged
			changed = true
		}
	}

	// 2. Universal LockedRegion drift eviction (covers both auto-region groups and manual locked groups!)
	for gi := range ms.Groups {
		g := &ms.Groups[gi]
		locked := strings.ToUpper(strings.TrimSpace(g.LockedRegion))
		if locked == "" {
			continue
		}
		var kept []string
		gEvicted := false
		for _, mem := range g.Members {
			if tr, ok := ms.TestResults[mem]; ok {
				if tr.UnstableRegion {
					evicted++
					gEvicted = true
					continue
				}
				if tr.OK {
					cc := strings.ToUpper(strings.TrimSpace(tr.CountryCode))
					if len(cc) == 2 && cc != locked {
						evicted++
						gEvicted = true
						continue
					}
				}
			}
			kept = append(kept, mem)
		}
		if gEvicted {
			g.Members = kept
			curOK := false
			for _, m := range kept {
				if m == g.Current {
					curOK = true
					break
				}
			}
			if !curOK {
				if len(kept) > 0 {
					g.Current = kept[0]
				} else {
					g.Current = "direct"
				}
			}
			markGroup(g.Tag)
		}
	}
	return updatedGroups, evicted, changed
}

// ReconcileRegionGroups recalculates region-split subscription groups and evicts any nodes
// whose verified exit CountryCode violates a group's LockedRegion, reloading sing-box only if changes occurred.
func (m *Manager) ReconcileRegionGroups() (updatedGroups int, evicted int, err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	cfg, err := m.loadRawUnlocked()
	if err != nil {
		return 0, 0, err
	}
	ms := m.loadMetaUnlocked()
	updatedGroups, evicted, changed := reconcileRegionGroupsUnlocked(cfg, &ms)
	if !changed {
		return 0, 0, nil
	}
	if err := m.applyConfigWithSyncUnlocked(cfg, ms); err != nil {
		return 0, 0, err
	}
	return updatedGroups, evicted, nil
}

// HasLockedRegionMismatch reports whether tag is currently a member of any LockedRegion group
// whose locked country differs from countryCode (or if tag has been flagged UnstableRegion).
func (m *Manager) HasLockedRegionMismatch(tag, countryCode string) bool {
	cc := strings.ToUpper(strings.TrimSpace(countryCode))
	if tag == "" {
		return false
	}
	ms := m.LoadMeta()
	unstable := ms.TestResults[tag].UnstableRegion
	if !unstable && len(cc) != 2 {
		return false
	}
	for _, g := range ms.Groups {
		locked := strings.ToUpper(strings.TrimSpace(g.LockedRegion))
		if locked == "" || (!unstable && locked == cc) {
			continue
		}
		for _, mem := range g.Members {
			if mem == tag {
				return true
			}
		}
	}
	return false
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
