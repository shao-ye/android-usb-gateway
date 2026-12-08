package server

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"strings"
	"sync"
	"time"

	"s8-panel/internal/config"
	"s8-panel/internal/syncer"
	"s8-panel/internal/uri"
)

func (s *Server) handleGetSubscriptions(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, 200, map[string]any{
		"ok":            true,
		"subscriptions": s.Mgr.ListSubscriptions(),
	})
}

func (s *Server) handleSaveSubscription(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, 405, "method not allowed")
		return
	}
	var req struct {
		Subscription config.SubscriptionSpec `json:"subscription"`
		SyncNow      bool                    `json:"sync_now"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 64*1024)).Decode(&req); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	saved, err := s.Mgr.SaveSubscription(req.Subscription)
	if err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	resp := map[string]any{
		"ok":           true,
		"subscription": saved,
	}
	if req.SyncNow {
		syncRes, err := s.updateSubscriptionByID(saved.ID)
		if err != nil {
			writeJSON(w, 400, map[string]any{
				"ok":           false,
				"error":        err.Error(),
				"subscription": saved,
			})
			return
		}
		resp["sync"] = syncRes
		resp["subscription"] = syncRes.Subscription
	} else if saved.GroupMode == "region" || saved.GroupMode == "none" {
		if upd, ev, err := s.Mgr.ReconcileRegionGroups(); err == nil {
			resp["reconciled"] = map[string]any{"updated_groups": upd, "evicted": ev}
		}
	}
	writeJSON(w, 200, resp)
}

func (s *Server) handleUpdateSubscription(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, 405, "method not allowed")
		return
	}
	var req struct {
		ID  string `json:"id"`
		All bool   `json:"all"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 8192)).Decode(&req); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	if req.All {
		subs := s.Mgr.ListSubscriptions()
		var results []config.SubscriptionSyncResult
		var errs []string
		for _, sub := range subs {
			if !sub.Enabled {
				continue
			}
			res, err := s.updateSubscriptionByID(sub.ID)
			if err != nil {
				errs = append(errs, fmt.Sprintf("%s: %v", sub.Name, err))
				continue
			}
			results = append(results, res)
		}
		if len(errs) > 0 && len(results) == 0 {
			writeErr(w, 400, strings.Join(errs, "; "))
			return
		}
		writeJSON(w, 200, map[string]any{
			"ok":      true,
			"results": results,
			"errors":  errs,
		})
		return
	}
	res, err := s.updateSubscriptionByID(req.ID)
	if err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{
		"ok":           true,
		"sync":         res,
		"subscription": res.Subscription,
	})
}

func (s *Server) handleDeleteSubscription(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, 405, "method not allowed")
		return
	}
	var req struct {
		ID          string `json:"id"`
		RemoveNodes bool   `json:"remove_nodes"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 8192)).Decode(&req); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	if err := s.Mgr.DeleteSubscription(req.ID, req.RemoveNodes); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

func (s *Server) handleReconcileRegions(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, 405, "method not allowed")
		return
	}
	updatedGroups, evicted, err := s.Mgr.ReconcileRegionGroups()
	if err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{
		"ok":             true,
		"updated_groups": updatedGroups,
		"evicted":        evicted,
	})
}

func (s *Server) updateSubscriptionByID(id string) (config.SubscriptionSyncResult, error) {
	var empty config.SubscriptionSyncResult
	subs := s.Mgr.ListSubscriptions()
	var target *config.SubscriptionSpec
	for i := range subs {
		if subs[i].ID == id {
			target = &subs[i]
			break
		}
	}
	if target == nil {
		return empty, fmt.Errorf("未找到订阅: %s", id)
	}

	body, hdr, err := s.Mgr.FetchURLViaOutbound(target.ProxyTag, target.URL, syncer.TLSConfig())
	if err != nil {
		s.Mgr.RecordSubscriptionError(target.ID, err.Error())
		return empty, fmt.Errorf("拉取订阅失败: %w", err)
	}
	usage := uri.ParseSubscriptionUserinfo(hdr.Get("Subscription-Userinfo"))
	nodes, fmtName, warns := uri.ParseSubscription(string(body))
	if len(nodes) == 0 {
		msg := "订阅中未解析到有效代理节点"
		if len(warns) > 0 {
			msg += ": " + strings.Join(warns, "; ")
		}
		s.Mgr.RecordSubscriptionError(target.ID, msg)
		return empty, fmt.Errorf("%s", msg)
	}
	res, err := s.Mgr.SyncSubscriptionNodes(target.ID, nodes, fmtName, usage, warns)
	if err != nil {
		return res, err
	}
	s.scheduleSubscriptionGeoProbe(res.Subscription, res)
	return res, nil
}

// scheduleSubscriptionGeoProbe runs a deduplicated, low-concurrency (3 workers) background GeoIP sweep
// for newly added/changed subscription nodes in region mode OR subscription nodes pinned inside
// LockedRegion groups, then runs one single ReconcileRegionGroups() pass to split/evict cleanly.
func (s *Server) scheduleSubscriptionGeoProbe(sub config.SubscriptionSpec, syncRes config.SubscriptionSyncResult) {
	if s.Mgr == nil || s.Mgr.SingBoxBin == "" {
		return
	}
	toProbeSet := map[string]bool{}
	var toProbe []string
	addTag := func(tag string) {
		if tag != "" && !toProbeSet[tag] {
			toProbeSet[tag] = true
			toProbe = append(toProbe, tag)
		}
	}
	if sub.GroupMode == "region" {
		for _, tag := range syncRes.NeedsProbe {
			addTag(tag)
		}
	}
	// Also re-verify any node owned by this subscription that belongs to ANY LockedRegion group
	// so backend exit-IP country changes behind the same domain are caught and evicted automatically.
	subOwned := map[string]bool{}
	for _, t := range sub.NodeTags {
		subOwned[t] = true
	}
	ms := s.Mgr.LoadMeta()
	for _, g := range ms.Groups {
		if strings.TrimSpace(g.LockedRegion) == "" {
			continue
		}
		for _, mem := range g.Members {
			if subOwned[mem] {
				addTag(mem)
			}
		}
	}
	if len(toProbe) == 0 {
		return
	}

	s.subProbeMu.Lock()
	if s.subProbing == nil {
		s.subProbing = map[string]bool{}
	}
	if s.subProbing[sub.ID] {
		s.subProbeMu.Unlock()
		return
	}
	s.subProbing[sub.ID] = true
	s.subProbeMu.Unlock()

	go func(subID, subName string, tags []string) {
		defer func() {
			s.subProbeMu.Lock()
			delete(s.subProbing, subID)
			s.subProbeMu.Unlock()
		}()
		log.Printf("[sub-geo] background GeoIP probe started for %s (%d nodes)", subName, len(tags))
		const workers = 3
		ch := make(chan string, len(tags))
		for _, t := range tags {
			ch <- t
		}
		close(ch)
		var wg sync.WaitGroup
		for i := 0; i < workers; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for t := range ch {
					_ = s.Mgr.TestOutbound(t)
				}
			}()
		}
		wg.Wait()
		upd, ev, err := s.Mgr.ReconcileRegionGroups()
		if err != nil {
			log.Printf("[sub-geo] reconcile after %s failed: %v", subName, err)
		} else {
			log.Printf("[sub-geo] background GeoIP probe finished for %s: updated_groups=%d evicted=%d", subName, upd, ev)
		}
	}(sub.ID, sub.Name, toProbe)
}

// StartSubscriptionAutoUpdater periodically checks enabled subscriptions with AutoUpdateMin > 0.
func (s *Server) StartSubscriptionAutoUpdater(ctx context.Context) {
	ticker := time.NewTicker(10 * time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			s.runDueSubscriptions()
		}
	}
}

func (s *Server) runDueSubscriptions() {
	now := time.Now()
	for _, sub := range s.Mgr.ListSubscriptions() {
		if !sub.Enabled || sub.AutoUpdateMin <= 0 {
			continue
		}
		due := true
		if sub.LastUpdated != "" {
			if ts, err := time.ParseInLocation("2006-01-02 15:04:05", sub.LastUpdated, time.Local); err == nil {
				if now.Sub(ts) < time.Duration(sub.AutoUpdateMin)*time.Minute {
					due = false
				}
			}
		}
		if !due {
			continue
		}
		if res, err := s.updateSubscriptionByID(sub.ID); err != nil {
			log.Printf("[sub-auto] %s failed: %v", sub.Name, err)
		} else {
			log.Printf("[sub-auto] %s synced (%s): +%d ~%d -%d (total=%d)", sub.Name, res.Format, res.Added, res.Updated, res.Removed, res.NodeCount)
		}
	}
}
