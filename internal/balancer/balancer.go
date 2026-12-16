package balancer

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"math"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"s8-panel/internal/config"
)

const (
	windowSize            = 10
	probeTimeout          = 5000 * time.Millisecond
	probeURL              = "http://www.gstatic.com/generate_204"
	healthyMinSucc        = 0.90
	healthyMaxLatMs       = 2000.0
	degradedMinScoreDelta = 8.0
	maxProbeParallel      = 8
	idleGracePeriod       = 5 * time.Minute
	idleMinInterval       = 300 * time.Second
	idleIntervalMult      = 5
)

type ProbeSample struct {
	OK        bool      `json:"ok"`
	LatencyMs int64     `json:"latency_ms"`
	Error     string    `json:"error,omitempty"`
	At        time.Time `json:"at"`
}

type MemberMetrics struct {
	Tag            string  `json:"tag"`
	Score          float64 `json:"score"`
	SuccessRate    float64 `json:"success_rate"`
	AvgLatencyMs   int64   `json:"avg_latency_ms"`
	JitterMs       int64   `json:"jitter_ms"`
	ConsecFails    int     `json:"consec_fails"`
	LastLatencyMs  int64   `json:"last_latency_ms"`
	LastOK         bool    `json:"last_ok"`
	LastError      string  `json:"last_error,omitempty"`
	SampleCount    int     `json:"sample_count"`
	CountryCode    string   `json:"country_code,omitempty"`
	Country        string   `json:"country,omitempty"`
	City           string   `json:"city,omitempty"`
	ExitIP         string   `json:"exit_ip,omitempty"`
	Org            string   `json:"org,omitempty"`
	SeenCountries  []string `json:"seen_countries,omitempty"`
	UnstableRegion bool     `json:"unstable_region,omitempty"`
	RegionMismatch bool     `json:"region_mismatch,omitempty"`
}

func applyMemberGeo(mm *MemberMetrics, lockedRegion string, testResults map[string]config.TestResult) {
	if mm == nil || len(testResults) == 0 {
		return
	}
	tr, ok := testResults[mm.Tag]
	if !ok {
		return
	}
	mm.ExitIP = tr.ExitIP
	mm.CountryCode = strings.ToUpper(strings.TrimSpace(tr.CountryCode))
	mm.Country = tr.Country
	mm.City = tr.City
	mm.Org = tr.Org
	mm.SeenCountries = append([]string(nil), tr.SeenCountries...)
	mm.UnstableRegion = tr.UnstableRegion
	if lockedRegion != "" {
		if tr.UnstableRegion || (mm.CountryCode != "" && !strings.EqualFold(mm.CountryCode, lockedRegion)) {
			mm.RegionMismatch = true
		}
	}
}

type SwitchEvent struct {
	At     time.Time `json:"at"`
	From   string    `json:"from"`
	To     string    `json:"to"`
	Reason string    `json:"reason"`
}

type GroupStatus struct {
	config.ProxyGroupSpec
	EffectiveCurrent     string          `json:"effective_current"`
	LastEvalAt           *time.Time      `json:"last_eval_at,omitempty"`
	LastSwitchAt         *time.Time      `json:"last_switch_at,omitempty"`
	LastSwitchReason     string          `json:"last_switch_reason,omitempty"`
	ActiveConns          int             `json:"active_conns"`
	IdleMode             bool            `json:"idle_mode"`
	EffectiveIntervalSec int             `json:"effective_interval_sec"`
	MembersMetrics       []MemberMetrics `json:"members_metrics"`
	SwitchHistory        []SwitchEvent   `json:"switch_history,omitempty"`
}

type groupRuntime struct {
	lastEvalAt       time.Time
	lastSwitchAt     time.Time
	lastSwitchReason string
	lastActiveAt     time.Time
	activeConns      int
	history          []SwitchEvent
}

// Engine periodically probes group members via Clash API, computes multi-dimensional health scores,
// and hot-switches selector outbounds without dropping active connections.
type Engine struct {
	Mgr           *config.Manager
	ClashAddr     string
	ProbeFn       func(ctx context.Context, tag string) (int64, error)
	SwitchFn      func(ctx context.Context, groupTag, memberTag string) error
	QueryNowFn    func(ctx context.Context, groupTag string) (string, error)
	QueryAllNowFn func(ctx context.Context) (map[string]string, error)
	ActiveConnsFn func(ctx context.Context) (map[string]int, error)
	NowFn         func() time.Time
	RecheckDelay  time.Duration

	evalMu          sync.Mutex
	mu              sync.Mutex
	activityTracked bool
	samples         map[string][]ProbeSample
	groups          map[string]*groupRuntime
	client          *http.Client
}

func NewEngine(mgr *config.Manager, clashAddr string) *Engine {
	e := &Engine{
		Mgr:          mgr,
		ClashAddr:    clashAddr,
		NowFn:        time.Now,
		RecheckDelay: 1500 * time.Millisecond,
		samples:      map[string][]ProbeSample{},
		groups:       map[string]*groupRuntime{},
		client:       &http.Client{Timeout: 6500 * time.Millisecond},
	}
	e.ProbeFn = e.clashProbeDelay
	e.SwitchFn = e.clashSwitchSelector
	e.QueryNowFn = e.clashQuerySelectorNow
	if clashAddr != "" {
		e.QueryAllNowFn = e.clashQueryAllSelectorsNow
		e.ActiveConnsFn = e.clashActiveGroupConns
	}
	return e
}

func (e *Engine) now() time.Time {
	if e.NowFn != nil {
		return e.NowFn()
	}
	return time.Now()
}

// refreshActivity queries live Clash connections to update each group's active connection count
// and last-active timestamp for adaptive active/idle probe throttling.
func (e *Engine) refreshActivity(ctx context.Context) {
	if e.ActiveConnsFn == nil {
		return
	}
	counts, err := e.ActiveConnsFn(ctx)
	if err != nil {
		return
	}
	now := e.now()
	e.mu.Lock()
	e.activityTracked = true
	for tag, rt := range e.groups {
		if cnt := counts[tag]; cnt > 0 {
			rt.activeConns = cnt
			rt.lastActiveAt = now
		} else {
			rt.activeConns = 0
		}
	}
	for tag, cnt := range counts {
		if cnt <= 0 {
			continue
		}
		rt := e.groups[tag]
		if rt == nil {
			rt = &groupRuntime{}
			e.groups[tag] = rt
		}
		rt.activeConns = cnt
		rt.lastActiveAt = now
	}
	e.mu.Unlock()
}

func (e *Engine) isGroupIdleLocked(rt *groupRuntime, now time.Time) bool {
	if !e.activityTracked || rt == nil || rt.lastEvalAt.IsZero() {
		return false
	}
	if rt.activeConns > 0 {
		return false
	}
	if !rt.lastActiveAt.IsZero() && now.Sub(rt.lastActiveAt) < idleGracePeriod {
		return false
	}
	return true
}

func effectiveGroupInterval(g config.ProxyGroupSpec, idle bool) time.Duration {
	base := time.Duration(g.IntervalSec) * time.Second
	if !idle {
		return base
	}
	slow := base * idleIntervalMult
	if slow < idleMinInterval {
		slow = idleMinInterval
	}
	return slow
}

// Start runs the background health evaluation loop until ctx is cancelled.
func (e *Engine) Start(ctx context.Context) {
	ticker := time.NewTicker(15 * time.Second)
	defer ticker.Stop()

	// Warm initial evaluation shortly after startup
	select {
	case <-time.After(4 * time.Second):
		e.EvaluateDue(ctx, false)
	case <-ctx.Done():
		return
	}

	for {
		select {
		case <-ticker.C:
			e.CheckActiveMembers(ctx)
			e.EvaluateDue(ctx, false)
		case <-ctx.Done():
			return
		}
	}
}

// CheckActiveMembers runs a fast-path watchdog on every 15s tick for enabled groups not yet due
// for a full member sweep. It probes only the active member of each group (~1-2s total); if an
// active member fails, it performs one quick confirmation re-probe and immediately trips failover
// without waiting for the next 60s full evaluation cycle.
func (e *Engine) CheckActiveMembers(ctx context.Context) {
	if e.Mgr == nil || e.ProbeFn == nil {
		return
	}
	e.evalMu.Lock()
	defer e.evalMu.Unlock()
	ms := e.Mgr.LoadMeta()
	if len(ms.Groups) == 0 {
		return
	}
	e.refreshActivity(ctx)
	now := e.now()

	type watchItem struct {
		group  config.ProxyGroupSpec
		active string
	}
	var items []watchItem
	activeSet := map[string]bool{}
	var activeTags []string

	e.mu.Lock()
	for _, rawG := range ms.Groups {
		g := rawG.Normalized()
		if !g.IsEnabled() || len(g.Members) < 2 {
			continue
		}
		rt := e.groups[g.Tag]
		// Skip 15s fast watchdog for idle groups (no traffic for >= 5m) to save battery/quota.
		if e.isGroupIdleLocked(rt, now) {
			continue
		}
		// If this group is already due for full EvaluateDue right now, let EvaluateDue handle it.
		if rt == nil || rt.lastEvalAt.IsZero() || now.Sub(rt.lastEvalAt) >= time.Duration(g.IntervalSec)*time.Second {
			continue
		}
		items = append(items, watchItem{group: g, active: g.Current})
	}
	e.mu.Unlock()

	if len(items) == 0 {
		return
	}

	for i := range items {
		if e.QueryNowFn != nil {
			if q, err := e.QueryNowFn(ctx, items[i].group.Tag); err == nil && q != "" {
				items[i].active = q
			}
		}
		act := items[i].active
		if act != "" && act != "direct" && !activeSet[act] {
			activeSet[act] = true
			activeTags = append(activeTags, act)
		}
	}
	if len(activeTags) == 0 {
		return
	}

	e.probeMembers(ctx, activeTags)

	// Identify active members that just failed and need immediate confirmation re-probe
	recheckSet := map[string]bool{}
	var recheckTags []string
	var failedGroups []watchItem

	e.mu.Lock()
	for _, it := range items {
		hist := e.samples[it.active]
		if len(hist) == 0 || hist[len(hist)-1].OK {
			continue
		}
		failedGroups = append(failedGroups, it)
		mm := computeMetrics(it.active, hist, it.group.Strategy, it.group.FailThreshold)
		if mm.ConsecFails < it.group.FailThreshold && !recheckSet[it.active] {
			recheckSet[it.active] = true
			recheckTags = append(recheckTags, it.active)
		}
	}
	e.mu.Unlock()

	if len(failedGroups) == 0 {
		return
	}

	if len(recheckTags) > 0 {
		if e.RecheckDelay > 0 {
			select {
			case <-time.After(e.RecheckDelay):
			case <-ctx.Done():
				return
			}
		}
		e.probeMembers(ctx, recheckTags)
	}

	// For any group whose active member has now reached FailThreshold, ensure backups have fresh
	// samples if needed and immediately fail over without waiting for the 60s cycle.
	for _, it := range failedGroups {
		e.mu.Lock()
		mm := computeMetrics(it.active, e.samples[it.active], it.group.Strategy, it.group.FailThreshold)
		hasHealthyBackup := false
		for _, m := range it.group.Members {
			if m == it.active {
				continue
			}
			bm := computeMetrics(m, e.samples[m], it.group.Strategy, it.group.FailThreshold)
			if bm.Score > 0 {
				hasHealthyBackup = true
				break
			}
		}
		e.mu.Unlock()
		if mm.ConsecFails >= it.group.FailThreshold {
			if !hasHealthyBackup {
				var backups []string
				for _, m := range it.group.Members {
					if m != it.active {
						backups = append(backups, m)
					}
				}
				e.probeMembers(ctx, backups)
			}
			e.evaluateSingleGroup(ctx, it.group)
		}
	}
}

// EvaluateDue evaluates all enabled groups whose probe interval has elapsed (or all groups if force=true).
func (e *Engine) EvaluateDue(ctx context.Context, force bool) {
	if e.Mgr == nil {
		return
	}
	e.evalMu.Lock()
	defer e.evalMu.Unlock()
	ms := e.Mgr.LoadMeta()
	if len(ms.Groups) == 0 {
		return
	}
	if !force {
		e.refreshActivity(ctx)
	}
	now := e.now()
	var targetGroups []config.ProxyGroupSpec
	neededMembers := map[string]bool{}

	e.mu.Lock()
	for _, rawG := range ms.Groups {
		g := rawG.Normalized()
		if !force && !g.IsEnabled() {
			continue
		}
		rt := e.groups[g.Tag]
		if rt == nil {
			rt = &groupRuntime{}
			e.groups[g.Tag] = rt
		}
		dueInterval := effectiveGroupInterval(g, e.isGroupIdleLocked(rt, now))
		if !force && !rt.lastEvalAt.IsZero() && now.Sub(rt.lastEvalAt) < dueInterval {
			continue
		}
		targetGroups = append(targetGroups, g)
		for _, m := range g.Members {
			neededMembers[m] = true
		}
	}
	e.mu.Unlock()

	if len(targetGroups) == 0 {
		return
	}

	// Deduplicated parallel probing across all due group members, prioritizing active members first
	memberList := make([]string, 0, len(neededMembers))
	added := map[string]bool{}
	for _, g := range targetGroups {
		if g.Current != "" && neededMembers[g.Current] && !added[g.Current] {
			added[g.Current] = true
			memberList = append(memberList, g.Current)
		}
	}
	for m := range neededMembers {
		if !added[m] {
			added[m] = true
			memberList = append(memberList, m)
		}
	}
	e.probeMembers(ctx, memberList)

	for _, g := range targetGroups {
		e.evaluateSingleGroup(ctx, g)
	}
}

// EvaluateGroup forces an immediate probe and evaluation for a specific group.
func (e *Engine) EvaluateGroup(ctx context.Context, groupTag string) error {
	e.evalMu.Lock()
	defer e.evalMu.Unlock()
	ms := e.Mgr.LoadMeta()
	for _, rawG := range ms.Groups {
		if rawG.Tag == groupTag {
			g := rawG.Normalized()
			e.probeMembers(ctx, g.Members)
			e.evaluateSingleGroup(ctx, g)
			return nil
		}
	}
	return fmt.Errorf("未找到代理组: %s", groupTag)
}

// SelectManual immediately switches a group's active member via Clash API and records the switch.
func (e *Engine) SelectManual(ctx context.Context, groupTag, memberTag string) error {
	ms := e.Mgr.LoadMeta()
	var found *config.ProxyGroupSpec
	for _, rawG := range ms.Groups {
		if rawG.Tag == groupTag {
			g := rawG.Normalized()
			found = &g
			break
		}
	}
	if found == nil {
		return fmt.Errorf("未找到代理组: %s", groupTag)
	}
	hasMember := false
	for _, m := range found.Members {
		if m == memberTag {
			hasMember = true
			break
		}
	}
	if !hasMember {
		return fmt.Errorf("节点 %q 不在代理组 %q 中", memberTag, groupTag)
	}
	if e.SwitchFn != nil {
		if err := e.SwitchFn(ctx, groupTag, memberTag); err != nil {
			return err
		}
	}
	_ = e.Mgr.SetGroupCurrent(groupTag, memberTag)

	now := e.now()
	e.mu.Lock()
	rt := e.groups[groupTag]
	if rt == nil {
		rt = &groupRuntime{}
		e.groups[groupTag] = rt
	}
	prev := found.Current
	rt.lastActiveAt = now
	rt.lastSwitchAt = now
	rt.lastSwitchReason = "手动切换"
	rt.history = appendEvent(rt.history, SwitchEvent{
		At:     now,
		From:   prev,
		To:     memberTag,
		Reason: "手动切换",
	})
	e.mu.Unlock()
	return nil
}

// Snapshot returns current evaluation metrics and switch history for all configured groups.
func (e *Engine) Snapshot(ctx context.Context) []GroupStatus {
	var allNow map[string]string
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		e.refreshActivity(ctx)
	}()
	if e.QueryAllNowFn != nil && e.ClashAddr != "" {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if m, err := e.QueryAllNowFn(ctx); err == nil {
				allNow = m
			}
		}()
	}
	wg.Wait()

	now := e.now()
	ms := e.Mgr.LoadMeta()
	out := make([]GroupStatus, 0, len(ms.Groups))
	for _, rawG := range ms.Groups {
		g := rawG.Normalized()
		eff := g.Current
		if allNow != nil {
			if liveNow := allNow[g.Tag]; liveNow != "" {
				eff = liveNow
			}
		} else if e.QueryNowFn != nil && e.ClashAddr != "" {
			if liveNow, err := e.QueryNowFn(ctx, g.Tag); err == nil && liveNow != "" {
				eff = liveNow
			}
		}

		e.mu.Lock()
		rt := e.groups[g.Tag]
		metrics := make([]MemberMetrics, 0, len(g.Members))
		for _, m := range g.Members {
			mm := computeMetrics(m, e.samples[m], g.Strategy, g.FailThreshold)
			applyMemberGeo(&mm, g.LockedRegion, ms.TestResults)
			metrics = append(metrics, mm)
		}
		idle := e.isGroupIdleLocked(rt, now)
		effIntv := int(effectiveGroupInterval(g, idle).Seconds())
		st := GroupStatus{
			ProxyGroupSpec:       g,
			EffectiveCurrent:     eff,
			IdleMode:             idle,
			EffectiveIntervalSec: effIntv,
			MembersMetrics:       metrics,
		}
		if rt != nil {
			st.ActiveConns = rt.activeConns
			if !rt.lastEvalAt.IsZero() {
				t := rt.lastEvalAt
				st.LastEvalAt = &t
			}
			if !rt.lastSwitchAt.IsZero() {
				t := rt.lastSwitchAt
				st.LastSwitchAt = &t
			}
			st.LastSwitchReason = rt.lastSwitchReason
			st.SwitchHistory = append([]SwitchEvent(nil), rt.history...)
		}
		e.mu.Unlock()
		out = append(out, st)
	}
	return out
}

func (e *Engine) probeMembers(ctx context.Context, members []string) {
	if len(members) == 0 || e.ProbeFn == nil {
		return
	}
	sem := make(chan struct{}, maxProbeParallel)
	var wg sync.WaitGroup
	for _, m := range members {
		m := m
		wg.Add(1)
		go func() {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
			case <-ctx.Done():
				return
			}
			defer func() { <-sem }()

			lat, err := e.ProbeFn(ctx, m)
			if err != nil && isLocalClashRestartErr(err) {
				// sing-box is transiently reloading Clash API on 127.0.0.1; skip recording as a node failure.
				return
			}
			s := ProbeSample{
				OK:        err == nil && lat >= 0,
				LatencyMs: lat,
				At:        e.now(),
			}
			if err != nil {
				s.Error = err.Error()
			}
			e.mu.Lock()
			hist := append(e.samples[m], s)
			if len(hist) > windowSize {
				hist = hist[len(hist)-windowSize:]
			}
			e.samples[m] = hist
			e.mu.Unlock()
		}()
	}
	wg.Wait()
}

func (e *Engine) evaluateSingleGroup(ctx context.Context, g config.ProxyGroupSpec) {
	now := e.now()
	liveNow := g.Current
	if e.QueryNowFn != nil {
		if q, err := e.QueryNowFn(ctx, g.Tag); err == nil && q != "" {
			liveNow = q
		}
	}

	ms := e.Mgr.LoadMeta()

	e.mu.Lock()
	rt := e.groups[g.Tag]
	if rt == nil {
		rt = &groupRuntime{}
		e.groups[g.Tag] = rt
	}
	rt.lastEvalAt = now
	metricsByTag := map[string]MemberMetrics{}
	var best MemberMetrics
	hasBest := false
	for _, m := range g.Members {
		mm := computeMetrics(m, e.samples[m], g.Strategy, g.FailThreshold)
		applyMemberGeo(&mm, g.LockedRegion, ms.TestResults)
		metricsByTag[m] = mm
		if !mm.RegionMismatch && mm.Score > 0 && (!hasBest || mm.Score > best.Score) {
			best = mm
			hasBest = true
		}
	}
	lastSw := rt.lastSwitchAt
	e.mu.Unlock()

	if !g.IsEnabled() || !hasBest {
		return
	}

	curMetrics, curInGroup := metricsByTag[liveNow]
	needSwitch := false
	reason := ""

	if !curInGroup {
		needSwitch = true
		reason = "当前节点已移除，切换至最优节点"
	} else if curMetrics.RegionMismatch {
		if best.Tag != liveNow {
			needSwitch = true
			reason = fmt.Sprintf("地区锁保护 (%s 归属 %s ≠ %s，立即切换至 %s)", liveNow, curMetrics.CountryCode, g.LockedRegion, best.Tag)
		}
	} else if curMetrics.ConsecFails >= g.FailThreshold || (curMetrics.SampleCount >= g.FailThreshold && curMetrics.Score == 0) {
		if best.Tag != liveNow {
			needSwitch = true
			reason = fmt.Sprintf("故障熔断 (连续失败 %d 次 → %s %.0f分)", curMetrics.ConsecFails, best.Tag, best.Score)
		}
	} else if best.Tag != liveNow && best.ConsecFails == 0 {
		// Wait out transient single-blip failures (< FailThreshold) and enforce cooldown + hysteresis
		// so normal cross-border RTT jitter does not flap between healthy members.
		cooldownDone := lastSw.IsZero() || now.Sub(lastSw) >= time.Duration(g.CooldownSec)*time.Second
		chronicFlaky := curMetrics.SampleCount >= 4 && curMetrics.SuccessRate < 0.75
		curSlow := curMetrics.SampleCount >= 3 && float64(curMetrics.AvgLatencyMs) > healthyMaxLatMs
		marginRatio := 1.0 + float64(g.SwitchMarginPct)/100.0

		if cooldownDone {
			if chronicFlaky || curSlow {
				if best.Score >= curMetrics.Score+degradedMinScoreDelta {
					needSwitch = true
					reason = fmt.Sprintf("当前节点长期波动/高延迟，切换至更稳节点 (%s %.1f分 > %.1f分)", best.Tag, best.Score, curMetrics.Score)
				}
			} else if curMetrics.ConsecFails == 0 && best.Score >= curMetrics.Score*marginRatio {
				needSwitch = true
				reason = fmt.Sprintf("综合评分显著领先 (%s %.1f分 vs %.1f分)", best.Tag, best.Score, curMetrics.Score)
			}
		}
	}

	if !needSwitch {
		return
	}
	if e.SwitchFn != nil {
		if err := e.SwitchFn(ctx, g.Tag, best.Tag); err != nil {
			log.Printf("[balancer] switch group %s -> %s failed: %v", g.Tag, best.Tag, err)
			return
		}
	}
	_ = e.Mgr.SetGroupCurrent(g.Tag, best.Tag)
	log.Printf("[balancer] group %s switched: %s -> %s (%s)", g.Tag, liveNow, best.Tag, reason)

	e.mu.Lock()
	rt.lastSwitchAt = now
	rt.lastSwitchReason = reason
	rt.history = appendEvent(rt.history, SwitchEvent{
		At:     now,
		From:   liveNow,
		To:     best.Tag,
		Reason: reason,
	})
	e.mu.Unlock()
}

func computeMetrics(tag string, samples []ProbeSample, strategy string, failThreshold int) MemberMetrics {
	mm := MemberMetrics{Tag: tag, SampleCount: len(samples)}
	if len(samples) == 0 {
		return mm
	}
	var okCount int
	var sumLat int64
	var okLats []int64
	for _, s := range samples {
		if s.OK {
			okCount++
			sumLat += s.LatencyMs
			okLats = append(okLats, s.LatencyMs)
		}
	}
	for i := len(samples) - 1; i >= 0; i-- {
		if !samples[i].OK {
			mm.ConsecFails++
		} else {
			break
		}
	}
	last := samples[len(samples)-1]
	mm.LastOK = last.OK
	mm.LastLatencyMs = last.LatencyMs
	mm.LastError = last.Error
	mm.SuccessRate = float64(okCount) / float64(len(samples))

	if okCount == 0 || mm.ConsecFails >= failThreshold {
		mm.Score = 0
		return mm
	}

	avg := float64(sumLat) / float64(okCount)
	mm.AvgLatencyMs = int64(math.Round(avg))

	var devSum float64
	for _, l := range okLats {
		devSum += math.Abs(float64(l) - avg)
	}
	jitter := devSum / float64(okCount)
	mm.JitterMs = int64(math.Round(jitter))

	if strategy == "latency" {
		succScore := mm.SuccessRate * 45.0
		latScore := 45.0 * clamp01(1.0-(avg-50.0)/2000.0)
		jitScore := 10.0 * clamp01(1.0-jitter/250.0)
		mm.Score = math.Round((succScore+latScore+jitScore)*10) / 10
	} else {
		// Default "stable": prioritize reliability + low jitter over small RTT differences
		succScore := mm.SuccessRate * 65.0
		latScore := 25.0 * clamp01(1.0-(avg-80.0)/2500.0)
		jitScore := 10.0 * clamp01(1.0-jitter/250.0)
		mm.Score = math.Round((succScore+latScore+jitScore)*10) / 10
	}
	return mm
}

func clamp01(v float64) float64 {
	if v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}

func appendEvent(hist []SwitchEvent, ev SwitchEvent) []SwitchEvent {
	hist = append([]SwitchEvent{ev}, hist...)
	if len(hist) > 12 {
		hist = hist[:12]
	}
	return hist
}

func isLocalClashRestartErr(err error) bool {
	if err == nil {
		return false
	}
	msg := err.Error()
	return (strings.Contains(msg, "127.0.0.1:") || strings.Contains(msg, "localhost:")) &&
		(strings.Contains(msg, "connection refused") || strings.Contains(msg, "EOF"))
}

func (e *Engine) clashProbeDelay(ctx context.Context, tag string) (int64, error) {
	if e.ClashAddr == "" {
		return 0, fmt.Errorf("Clash API 未启用")
	}
	u := fmt.Sprintf("http://%s/proxies/%s/delay?timeout=%d&url=%s",
		e.ClashAddr, url.PathEscape(tag), int(probeTimeout.Milliseconds()), url.QueryEscape(probeURL))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return 0, err
	}
	resp, err := e.client.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	if resp.StatusCode != 200 {
		return 0, fmt.Errorf("HTTP %d: %s", resp.StatusCode, string(bytes.TrimSpace(body)))
	}
	var out struct {
		Delay int64  `json:"delay"`
		Msg   string `json:"message"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		return 0, err
	}
	if out.Delay <= 0 {
		if out.Msg != "" {
			return 0, fmt.Errorf("%s", out.Msg)
		}
		return 0, fmt.Errorf("超时")
	}
	return out.Delay, nil
}

func (e *Engine) clashSwitchSelector(ctx context.Context, groupTag, memberTag string) error {
	if e.ClashAddr == "" {
		return nil
	}
	u := fmt.Sprintf("http://%s/proxies/%s", e.ClashAddr, url.PathEscape(groupTag))
	payload, _ := json.Marshal(map[string]string{"name": memberTag})
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, u, bytes.NewReader(payload))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := e.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
		return fmt.Errorf("Clash API 切换失败 HTTP %d: %s", resp.StatusCode, string(bytes.TrimSpace(body)))
	}
	return nil
}

func (e *Engine) clashQueryAllSelectorsNow(ctx context.Context) (map[string]string, error) {
	if e.ClashAddr == "" {
		return nil, fmt.Errorf("Clash API 未启用")
	}
	u := fmt.Sprintf("http://%s/proxies", e.ClashAddr)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	resp, err := e.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	var out struct {
		Proxies map[string]struct {
			Now string `json:"now"`
		} `json:"proxies"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&out); err != nil {
		return nil, err
	}
	res := make(map[string]string, len(out.Proxies))
	for tag, p := range out.Proxies {
		if p.Now != "" {
			res[tag] = p.Now
		}
	}
	return res, nil
}

func (e *Engine) clashQuerySelectorNow(ctx context.Context, groupTag string) (string, error) {
	if e.ClashAddr == "" {
		return "", fmt.Errorf("Clash API 未启用")
	}
	u := fmt.Sprintf("http://%s/proxies/%s", e.ClashAddr, url.PathEscape(groupTag))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return "", err
	}
	resp, err := e.client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return "", fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	var out struct {
		Now string `json:"now"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 8192)).Decode(&out); err != nil {
		return "", err
	}
	return out.Now, nil
}

func (e *Engine) clashActiveGroupConns(ctx context.Context) (map[string]int, error) {
	if e.ClashAddr == "" {
		return nil, fmt.Errorf("Clash API 未启用")
	}
	u := fmt.Sprintf("http://%s/connections", e.ClashAddr)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	resp, err := e.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	var out struct {
		Connections []struct {
			Chains []string `json:"chains"`
		} `json:"connections"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&out); err != nil {
		return nil, err
	}
	counts := make(map[string]int, 16)
	for _, c := range out.Connections {
		seen := map[string]bool{}
		for _, ch := range c.Chains {
			if ch != "" && !seen[ch] {
				seen[ch] = true
				counts[ch]++
			}
		}
	}
	return counts, nil
}
