package server

import (
	"context"
	"embed"
	"encoding/json"
	"io"
	"io/fs"
	"log"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os/exec"
	"sort"
	"strings"
	"sync"
	"time"

	"s8-panel/internal/balancer"
	"s8-panel/internal/config"
	"s8-panel/internal/syncer"
	"s8-panel/internal/sysinfo"
	"s8-panel/internal/updater"
	"s8-panel/internal/uri"
)

//go:embed web/*
var webFS embed.FS

type Server struct {
	Mgr        *config.Manager
	Balancer   *balancer.Engine
	Syncer     *syncer.Engine
	Updater    *updater.Engine
	ClashAddr  string
	LeasePath  string
	ArpPath    string
	AllowAnyIP bool

	subProbeMu sync.Mutex
	subProbing map[string]bool
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	sub, _ := fs.Sub(webFS, "web")
	fileSrv := http.FileServer(http.FS(sub))

	mux.HandleFunc("/api/status", s.handleStatus)
	mux.HandleFunc("/api/config", s.handleGetConfig)
	mux.HandleFunc("/api/nodes/import", s.handleImportNodes)
	mux.HandleFunc("/api/nodes/save", s.handleSaveNode)
	mux.HandleFunc("/api/nodes/delete", s.handleDeleteNode)
	mux.HandleFunc("/api/nodes/test", s.handleTestNode)
	mux.HandleFunc("/api/nodes/port", s.handleNodePort)
	mux.HandleFunc("/api/nodes/detour", s.handleNodeDetour)
	mux.HandleFunc("/api/nodes/auto-ports", s.handleAutoPorts)
	mux.HandleFunc("/api/subscriptions", s.handleGetSubscriptions)
	mux.HandleFunc("/api/subscriptions/save", s.handleSaveSubscription)
	mux.HandleFunc("/api/subscriptions/update", s.handleUpdateSubscription)
	mux.HandleFunc("/api/subscriptions/delete", s.handleDeleteSubscription)
	mux.HandleFunc("/api/subscriptions/reconcile-regions", s.handleReconcileRegions)
	mux.HandleFunc("/api/groups", s.handleGetGroups)
	mux.HandleFunc("/api/groups/save", s.handleSaveGroup)
	mux.HandleFunc("/api/groups/delete", s.handleDeleteGroup)
	mux.HandleFunc("/api/groups/select", s.handleSelectGroup)
	mux.HandleFunc("/api/groups/evaluate", s.handleEvaluateGroups)
	mux.HandleFunc("/api/rules/save", s.handleSaveRules)
	mux.HandleFunc("/api/devices/assign", s.handleAssignDevice)
	mux.HandleFunc("/api/devices/delete", s.handleDeleteDevice)
	mux.HandleFunc("/api/local/assign", s.handleAssignLocal)
	mux.HandleFunc("/api/hotspot/assign", s.handleAssignHotspot)
	mux.HandleFunc("/api/hotspot/toggle", s.handleToggleHotspot)
	mux.HandleFunc("/api/hotspot/block", s.handleBlockHotspotClient)
	mux.HandleFunc("/api/hotspot/unblock", s.handleUnblockHotspotClient)
	mux.HandleFunc("/api/cellular/config", s.handleCellularConfig)
	mux.HandleFunc("/api/cellular/reconnect", s.handleCellularReconnect)
	mux.HandleFunc("/api/devices/alias", s.handleDeviceAlias)
	mux.HandleFunc("/api/sync/settings", s.handleSyncSettings)
	mux.HandleFunc("/api/sync/register", s.handleSyncRegister)
	mux.HandleFunc("/api/sync/login", s.handleSyncLogin)
	mux.HandleFunc("/api/sync/logout", s.handleSyncLogout)
	mux.HandleFunc("/api/sync/change-password", s.handleSyncChangePassword)
	mux.HandleFunc("/api/sync/test", s.handleSyncTest)
	mux.HandleFunc("/api/sync/profiles", s.handleSyncProfiles)
	mux.HandleFunc("/api/sync/snapshots", s.handleSyncSnapshots)
	mux.HandleFunc("/api/sync/upload", s.handleSyncUpload)
	mux.HandleFunc("/api/sync/restore", s.handleSyncRestore)
	mux.HandleFunc("/api/sync/delete", s.handleSyncDelete)
	mux.HandleFunc("/api/sync/export", s.handleSyncExport)
	mux.HandleFunc("/api/sync/import", s.handleSyncImport)
	mux.HandleFunc("/api/sync/admin/invites", s.handleSyncAdminInvites)
	mux.HandleFunc("/api/sync/admin/invites/toggle", s.handleSyncAdminInviteToggle)
	mux.HandleFunc("/api/sync/admin/invites/delete", s.handleSyncAdminInviteDelete)
	mux.HandleFunc("/api/sync/admin/users", s.handleSyncAdminUsers)
	mux.HandleFunc("/api/update/check", s.handleUpdateCheck)
	mux.HandleFunc("/api/update/apply", s.handleUpdateApply)
	mux.HandleFunc("/api/logging", s.handleLogging)
	mux.HandleFunc("/api/logs", s.handleLogs)
	mux.Handle("/api/clash/", s.clashProxyHandler())
	mux.Handle("/", fileSrv)

	return s.lanOnlyMiddleware(mux)
}

func (s *Server) lanOnlyMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !s.AllowAnyIP {
			host, _, err := net.SplitHostPort(r.RemoteAddr)
			if err != nil {
				host = r.RemoteAddr
			}
			ip := net.ParseIP(host)
			ipStr := ""
			if ip != nil {
				ipStr = ip.String()
			}
			if ip == nil || (!ip.IsLoopback() && !strings.HasPrefix(ipStr, "192.168.42.")) {
				http.Error(w, "forbidden: RNDIS LAN only", http.StatusForbidden)
				return
			}
		}
		w.Header().Set("Cache-Control", "no-store")
		next.ServeHTTP(w, r)
	})
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, code int, msg string) {
	writeJSON(w, code, map[string]any{"ok": false, "error": msg})
}

func (s *Server) arpAndLeasePaths() (string, string) {
	arpPath := s.ArpPath
	if arpPath == "" {
		arpPath = "/proc/net/arp"
	}
	leasePath := s.LeasePath
	if leasePath == "" {
		leasePath = "/data/local/tmp/s8-dnsmasq.leases"
	}
	return arpPath, leasePath
}

// SyncDeviceMACs reconciles observed device MACs/IPs with saved bindings, migrating /32 rules when a device's IP changes.
func (s *Server) SyncDeviceMACs() {
	arpPath, leasePath := s.arpAndLeasePaths()
	devs := sysinfo.ReadDevices(arpPath, leasePath)
	leases := sysinfo.ReadDHCPLeases("/data/misc/dhcp/dnsmasq.leases", leasePath)
	s.syncDeviceMACsWith(devs, leases)
}

func (s *Server) syncDeviceMACsWith(devs []sysinfo.Device, leases map[string]sysinfo.DHCPLease) {
	seenIP := map[string]bool{}
	var obs []config.ObservedDevice
	for _, d := range devs {
		seenIP[d.IP] = true
		active := d.State != "FAILED" && d.State != "INCOMPLETE" && d.State != "CONFIGURED"
		host := d.Hostname
		mac := d.MAC
		if l, ok := leases[d.IP]; ok {
			if mac == "" {
				mac = l.MAC
			}
			if host == "" {
				host = l.Hostname
			}
		}
		src := d.Source
		if src == "" {
			if sysinfo.IsHotspotIface(d.Iface) {
				src = "hotspot"
			} else if d.Iface != "" {
				src = "usb"
			}
		}
		if mac != "" {
			obs = append(obs, config.ObservedDevice{IP: d.IP, MAC: mac, Source: src, Hostname: host, Active: active})
		}
	}
	for ip, l := range leases {
		if seenIP[ip] || l.MAC == "" {
			continue
		}
		obs = append(obs, config.ObservedDevice{IP: ip, MAC: l.MAC, Hostname: l.Hostname, Active: false})
	}
	if migrated, err := s.Mgr.SyncObservedDevices(obs); err != nil {
		log.Printf("[mac-sync] warning: %v", err)
	} else {
		for _, msg := range migrated {
			log.Printf("[mac-sync] migrated %s", msg)
		}
	}
}

// StartDeviceSync runs a lightweight 5s background loop so MAC-bound devices automatically follow IP changes
// even when the Web panel is closed.
func (s *Server) StartDeviceSync(ctx context.Context) {
	t := time.NewTicker(5 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			s.SyncDeviceMACs()
		}
	}
}

func (s *Server) lookupMACAndHost(ip string) (string, string) {
	arpPath, leasePath := s.arpAndLeasePaths()
	for _, d := range sysinfo.ReadDevices(arpPath, leasePath) {
		if d.IP == ip && d.MAC != "" {
			return d.MAC, d.Hostname
		}
	}
	leases := sysinfo.ReadDHCPLeases("/data/misc/dhcp/dnsmasq.leases", leasePath)
	if l, ok := leases[ip]; ok {
		return l.MAC, l.Hostname
	}
	return "", ""
}

func (s *Server) handleStatus(w http.ResponseWriter, r *http.Request) {
	arpPath, leasePath := s.arpAndLeasePaths()
	devices := sysinfo.ReadDevices(arpPath, leasePath)
	leases := sysinfo.ReadDHCPLeases("/data/misc/dhcp/dnsmasq.leases", leasePath)
	s.syncDeviceMACsWith(devices, leases)
	obs, rules, finalOb, err := s.Mgr.ExtractSummary()
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	meta := s.Mgr.LoadMeta()
	bindingByLastIP := map[string]config.MACBinding{}
	for _, b := range meta.MACBindings {
		if b.LastIP != "" {
			bindingByLastIP[b.LastIP] = b
		}
	}
	// Ensure configured single-IP /32 devices show even before ARP warms
	seen := map[string]bool{}
	for i := range devices {
		seen[devices[i].IP] = true
	}
	usbIf := sysinfo.DetectUSBIface()
	wanIf := sysinfo.DetectWANIface()
	hotspot := sysinfo.DetectHotspot()
	cellular := sysinfo.DetectCellular()
	cellCfg := meta.Cellular
	if cellCfg.Enabled && cellular.Active && cellular.Iface != "" && cellCfg.Iface != cellular.Iface {
		if changed, err := s.Mgr.SyncCellularIface(cellular.Iface); err == nil && changed {
			cellCfg.Iface = cellular.Iface
		}
	}
	hotspotOb, _ := s.Mgr.GetHotspotOutbound()
	var hsNet *net.IPNet
	if hotspot.Subnet != "" {
		_, hsNet, _ = net.ParseCIDR(hotspot.Subnet)
	}
	var usbNet *net.IPNet
	if usbCIDR := sysinfo.ReadIfaceIP(usbIf); usbCIDR != "" {
		_, usbNet, _ = net.ParseCIDR(usbCIDR)
	}
	_, defaultHSNet, _ := net.ParseCIDR("192.168.43.0/24")
	var enabledRules []config.RuleSpec
	for _, r := range rules {
		if r.IsEnabled() {
			enabledRules = append(enabledRules, r)
		}
		for _, cidr := range r.SourceIPCIDR {
			if strings.HasSuffix(cidr, "/32") {
				ip := strings.TrimSuffix(cidr, "/32")
				if !seen[ip] {
					seen[ip] = true
					devIf := usbIf
					devSrc := "usb"
					ipObj := net.ParseIP(ip)
					isHS := false
					if hsNet != nil && ipObj != nil && hsNet.Contains(ipObj) {
						isHS = true
					} else if b, ok := bindingByLastIP[ip]; ok && b.Source == "hotspot" {
						isHS = true
					} else if ipObj != nil && (usbNet == nil || !usbNet.Contains(ipObj)) && defaultHSNet != nil && defaultHSNet.Contains(ipObj) {
						isHS = true
					}
					if isHS {
						devIf = hotspot.Iface
						if devIf == "" {
							devIf = "swlan0"
						}
						devSrc = "hotspot"
					}
					devices = append(devices, sysinfo.Device{IP: ip, Iface: devIf, Source: devSrc, State: "CONFIGURED"})
				}
			}
		}
	}
	for i := range devices {
		if dm, ok := meta.Devices[devices[i].IP]; ok {
			devices[i].Alias = dm.Alias
		}
		if l, ok := leases[devices[i].IP]; ok {
			if devices[i].MAC == "" {
				devices[i].MAC = l.MAC
			}
			if devices[i].Hostname == "" {
				devices[i].Hostname = l.Hostname
			}
		}
		if b, ok := bindingByLastIP[devices[i].IP]; ok {
			if devices[i].MAC == "" {
				devices[i].MAC = b.MAC
			}
			if devices[i].Hostname == "" {
				devices[i].Hostname = b.Hostname
			}
			if devices[i].Alias == "" {
				devices[i].Alias = b.Alias
			}
		}
		if devices[i].Source == "" {
			if sysinfo.IsHotspotIface(devices[i].Iface) {
				devices[i].Source = "hotspot"
			} else {
				devices[i].Source = "usb"
			}
		}
		fallbackOb := finalOb
		if devices[i].Source == "hotspot" && hotspotOb != "" {
			fallbackOb = hotspotOb
		}
		devices[i].Outbound = matchRuleForIP(devices[i].IP, enabledRules, fallbackOb)
	}
	sort.Slice(devices, func(i, j int) bool { return devices[i].IP < devices[j].IP })

	localOb, _ := s.Mgr.GetLocalOutbound()
	pid, alive := sysinfo.CheckPIDAlive(s.Mgr.PIDFile)
	xpid, xalive := sysinfo.CheckPIDAlive(s.Mgr.XrayPIDFile)
	portCount := 0
	for _, p := range meta.Ports {
		if p > 0 {
			portCount++
		}
	}
	wlanCIDR := sysinfo.ReadIfaceIP(wanIf)
	wlanIPOnly := strings.SplitN(wlanCIDR, "/", 2)[0]
	writeJSON(w, 200, map[string]any{
		"ok":               true,
		"panel_version":    s.ensureUpdater().CurrentVersion,
		"sing_box_running": alive,
		"sing_box_pid":     pid,
		"xray_running":     xalive,
		"xray_pid":         xpid,
		"xray_count":       len(meta.XrayNodes),
		"port_count":       portCount,
		"usb_iface":        usbIf,
		"wan_iface":        wanIf,
		"rndis_ip":         sysinfo.ReadIfaceIP(usbIf),
		"wlan_ip":          wlanCIDR,
		"wlan_ip_only":     wlanIPOnly,
		"hotspot":          hotspot,
		"hotspot_outbound": hotspotOb,
		"blocked_macs":     s.Mgr.ListBlockedMACs(),
		"cellular":         cellular,
		"cellular_config":  cellCfg,
		"cellular_port":    meta.Ports[config.CellularOutboundTag],
		"final_outbound":   finalOb,
		"local_outbound":   localOb,
		"node_count":       len(obs),
		"group_count":      len(meta.Groups),
		"rule_count":       len(enabledRules),
		"devices":          devices,
		"battery":          sysinfo.ReadBatteryInfo("/sys/class/power_supply/battery"),
		"clash_enabled":    s.ClashAddr != "",
	})
}

func matchRuleForIP(ipStr string, rules []config.RuleSpec, finalOb string) string {
	ip := net.ParseIP(ipStr)
	if ip == nil {
		return finalOb
	}
	for _, r := range rules {
		for _, cidr := range r.SourceIPCIDR {
			if _, ipnet, err := net.ParseCIDR(cidr); err == nil && ipnet.Contains(ip) {
				return r.Outbound
			}
		}
	}
	return finalOb
}

func (s *Server) handleGetConfig(w http.ResponseWriter, r *http.Request) {
	obs, rules, finalOb, err := s.Mgr.ExtractSummary()
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	meta := s.Mgr.LoadMeta()
	_, leasePath := s.arpAndLeasePaths()
	leases := sysinfo.ReadDHCPLeases("/data/misc/dhcp/dnsmasq.leases", leasePath)
	bindingByIP := map[string]config.MACBinding{}
	for _, b := range meta.MACBindings {
		if b.LastIP != "" {
			bindingByIP[b.LastIP] = b
		}
	}
	for i := range rules {
		r := &rules[i]
		if strings.TrimSpace(r.Note) == "" && len(r.SourceIPCIDR) == 1 && len(r.IPCIDR) == 0 && len(r.DomainSuffix) == 0 && len(r.RuleSet) == 0 && strings.HasSuffix(r.SourceIPCIDR[0], "/32") {
			ip := strings.TrimSuffix(r.SourceIPCIDR[0], "/32")
			if dm, ok := meta.Devices[ip]; ok && strings.TrimSpace(dm.Alias) != "" {
				r.Note = strings.TrimSpace(dm.Alias)
			} else if b, ok := bindingByIP[ip]; ok && (strings.TrimSpace(b.Alias) != "" || strings.TrimSpace(b.Hostname) != "") {
				if strings.TrimSpace(b.Alias) != "" {
					r.Note = strings.TrimSpace(b.Alias)
				} else {
					r.Note = strings.TrimSpace(b.Hostname)
				}
			} else if l, ok := leases[ip]; ok && strings.TrimSpace(l.Hostname) != "" {
				r.Note = strings.TrimSpace(l.Hostname)
			}
		}
	}
	writeJSON(w, 200, map[string]any{
		"ok":             true,
		"outbounds":      obs,
		"rules":          rules,
		"final_outbound": finalOb,
		"ports":          meta.Ports,
		"xray_nodes":     meta.XrayNodes,
		"subscriptions":  meta.Subscriptions,
		"test_results":   meta.TestResults,
	})
}

func (s *Server) handleImportNodes(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, 405, "method not allowed")
		return
	}
	var req struct {
		Links    string `json:"links"`
		Ports    []int  `json:"ports"`
		Apply    bool   `json:"apply"`
		Replace  bool   `json:"replace"`
		AutoPort bool   `json:"auto_port"`
		Detour   string `json:"detour"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 512*1024)).Decode(&req); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	nodes, errs := uri.ParseLinksEx(req.Links)
	if len(nodes) == 0 {
		msg := "未解析到有效节点"
		if len(errs) > 0 {
			msg = strings.Join(errs, "; ")
		}
		writeErr(w, 400, msg)
		return
	}
	if detour := strings.TrimSpace(req.Detour); detour != "" {
		for i := range nodes {
			if nodes[i].XrayOutbound == nil && nodes[i].Outbound != nil {
				nodes[i].Outbound["detour"] = detour
			}
		}
	}
	if req.Apply {
		if err := s.Mgr.UpsertNodesEx(nodes, req.Ports, req.Replace, req.AutoPort); err != nil {
			writeErr(w, 400, err.Error())
			return
		}
	}
	importedObs := make([]map[string]any, 0, len(nodes))
	for _, n := range nodes {
		importedObs = append(importedObs, n.Outbound)
	}
	writeJSON(w, 200, map[string]any{
		"ok":       true,
		"imported": importedObs,
		"warnings": errs,
		"applied":  req.Apply,
	})
}

func (s *Server) handleSaveNode(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, 405, "method not allowed")
		return
	}
	var req struct {
		Outbound map[string]any `json:"outbound"`
		Replace  bool           `json:"replace"`
		OldTag   string         `json:"old_tag"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 128*1024)).Decode(&req); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	if len(req.Outbound) == 0 {
		writeErr(w, 400, "节点数据为空")
		return
	}
	if err := s.Mgr.SaveOutbound(req.Outbound, req.Replace, req.OldTag); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

func (s *Server) handleDeleteNode(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, 405, "method not allowed")
		return
	}
	var req struct {
		Tag string `json:"tag"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 8192)).Decode(&req); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	if err := s.Mgr.DeleteOutbound(req.Tag); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

func (s *Server) handleTestNode(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, 405, "method not allowed")
		return
	}
	var req struct {
		Tag string `json:"tag"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&req); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	res := s.Mgr.TestOutbound(req.Tag)
	if res.OK && res.CountryCode != "" {
		needReconcile := res.UnstableRegion || s.Mgr.HasLockedRegionMismatch(res.Tag, res.CountryCode)
		// If the user probed a Proxy Group directly, propagate the observed exit country back onto
		// its currently active member so cross-country drift or rotating pools are caught immediately.
		ms := s.Mgr.LoadMeta()
		for _, g := range ms.Groups {
			if g.Tag == res.Tag {
				activeMem := g.Current
				if s.Balancer != nil && s.Balancer.QueryNowFn != nil && s.Balancer.ClashAddr != "" {
					qCtx, cancel := context.WithTimeout(r.Context(), 1200*time.Millisecond)
					if liveNow, err := s.Balancer.QueryNowFn(qCtx, g.Tag); err == nil && liveNow != "" {
						activeMem = liveNow
					}
					cancel()
				}
				if activeMem != "" && activeMem != "direct" {
					if merged, ok := s.Mgr.RecordMemberGeoObservation(activeMem, res); ok {
						if merged.UnstableRegion || (g.LockedRegion != "" && !strings.EqualFold(res.CountryCode, g.LockedRegion)) {
							needReconcile = true
						}
					}
				}
				break
			}
		}
		if needReconcile {
			if upd, ev, err := s.Mgr.ReconcileRegionGroups(); err == nil && (ev > 0 || upd > 0) {
				log.Printf("[geo-lock] probe %s (%s, unstable=%v) -> updated %d group(s), evicted %d", res.Tag, res.CountryCode, res.UnstableRegion, upd, ev)
			}
		}
	}
	writeJSON(w, 200, res)
}

func (s *Server) handleNodeDetour(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, 405, "method not allowed")
		return
	}
	var req struct {
		Tag    string `json:"tag"`
		Detour string `json:"detour"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&req); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	if err := s.Mgr.SetOutboundDetour(req.Tag, req.Detour); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true, "tag": req.Tag, "detour": strings.TrimSpace(req.Detour)})
}

func (s *Server) handleNodePort(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, 405, "method not allowed")
		return
	}
	var req struct {
		Tag  string `json:"tag"`
		Port int    `json:"port"`
		Auto bool   `json:"auto"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&req); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	if req.Auto {
		port, err := s.Mgr.AssignNextFreePort(req.Tag, 20001)
		if err != nil {
			writeErr(w, 400, err.Error())
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true, "port": port})
		return
	}
	if err := s.Mgr.SetNodePort(req.Tag, req.Port); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true, "port": req.Port})
}

func (s *Server) handleAutoPorts(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, 405, "method not allowed")
		return
	}
	var req struct {
		BasePort    int  `json:"base_port"`
		ReassignAll bool `json:"reassign_all"`
	}
	_ = json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&req)
	if req.BasePort <= 0 {
		req.BasePort = 20001
	}
	if err := s.Mgr.AutoAssignPorts(req.BasePort, req.ReassignAll); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

func (s *Server) handleSaveRules(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, 405, "method not allowed")
		return
	}
	var req struct {
		Rules         []config.RuleSpec `json:"rules"`
		FinalOutbound string            `json:"final_outbound"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 128*1024)).Decode(&req); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	if err := s.Mgr.SaveRules(req.Rules, req.FinalOutbound); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

func (s *Server) handleAssignDevice(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, 405, "method not allowed")
		return
	}
	var req struct {
		IP       string `json:"ip"`
		Outbound string `json:"outbound"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&req); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	mac, host := s.lookupMACAndHost(req.IP)
	alias := strings.TrimSpace(s.Mgr.LoadMeta().Devices[req.IP].Alias)
	defaultNote := alias
	if defaultNote == "" {
		defaultNote = strings.TrimSpace(host)
	}
	if err := s.Mgr.AssignDeviceWithNote(req.IP, req.Outbound, defaultNote); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	if mac != "" {
		_ = s.Mgr.BindDeviceMAC(mac, req.IP, req.Outbound, alias, host)
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

func (s *Server) handleDeleteDevice(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, 405, "method not allowed")
		return
	}
	var req struct {
		IP string `json:"ip"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&req); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	if err := s.Mgr.RemoveDevice(req.IP); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

func (s *Server) handleAssignLocal(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, 405, "method not allowed")
		return
	}
	var req struct {
		Outbound string `json:"outbound"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&req); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	if err := s.Mgr.SetLocalOutbound(req.Outbound); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

func (s *Server) handleAssignHotspot(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, 405, "method not allowed")
		return
	}
	var req struct {
		Outbound string `json:"outbound"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&req); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	if err := s.Mgr.SetHotspotOutbound(req.Outbound); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

func (s *Server) handleToggleHotspot(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, 405, "method not allowed")
		return
	}
	var req struct {
		Enable bool `json:"enable"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&req); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	hs, err := sysinfo.ToggleHotspot(req.Enable)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{
		"ok":      true,
		"hotspot": hs,
	})
}

func (s *Server) closeClashConnectionsByIP(ip string) int {
	ip = strings.TrimSpace(ip)
	if ip == "" || s.ClashAddr == "" {
		return 0
	}
	client := &http.Client{Timeout: 2 * time.Second}
	resp, err := client.Get("http://" + s.ClashAddr + "/connections")
	if err != nil {
		return 0
	}
	defer resp.Body.Close()
	var payload struct {
		Connections []struct {
			ID       string `json:"id"`
			Metadata struct {
				SourceIP string `json:"sourceIP"`
			} `json:"metadata"`
		} `json:"connections"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4*1024*1024)).Decode(&payload); err != nil {
		return 0
	}
	closed := 0
	for _, c := range payload.Connections {
		if c.ID != "" && c.Metadata.SourceIP == ip {
			req, err := http.NewRequest(http.MethodDelete, "http://"+s.ClashAddr+"/connections/"+c.ID, nil)
			if err == nil {
				if r2, err := client.Do(req); err == nil {
					r2.Body.Close()
					closed++
				}
			}
		}
	}
	return closed
}

func (s *Server) handleBlockHotspotClient(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, 405, "method not allowed")
		return
	}
	var req struct {
		MAC  string `json:"mac"`
		IP   string `json:"ip"`
		Name string `json:"name"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&req); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	mac := strings.TrimSpace(req.MAC)
	name := strings.TrimSpace(req.Name)
	if mac == "" && req.IP != "" {
		m, h := s.lookupMACAndHost(req.IP)
		mac = m
		if name == "" {
			name = h
		}
	}
	entry, err := s.Mgr.BlockMAC(mac, req.IP, name)
	if err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	deauthed := sysinfo.ApplyHotspotMACBlock(entry.MAC, req.IP, true)
	closed := s.closeClashConnectionsByIP(req.IP)
	writeJSON(w, 200, map[string]any{
		"ok":       true,
		"blocked":  entry,
		"deauthed": deauthed,
		"closed":   closed,
	})
}

func (s *Server) handleUnblockHotspotClient(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, 405, "method not allowed")
		return
	}
	var req struct {
		MAC string `json:"mac"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&req); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	if err := s.Mgr.UnblockMAC(req.MAC); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	sysinfo.ApplyHotspotMACBlock(req.MAC, "", false)
	writeJSON(w, 200, map[string]any{"ok": true})
}

func (s *Server) handleCellularConfig(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, 405, "method not allowed")
		return
	}
	var req struct {
		Enabled        bool   `json:"enabled"`
		LockHostToWiFi *bool  `json:"lock_host_to_wifi"`
		Iface          string `json:"iface"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&req); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	lockWiFi := true
	if req.LockHostToWiFi != nil {
		lockWiFi = *req.LockHostToWiFi
	}
	iface := strings.TrimSpace(req.Iface)
	if req.Enabled {
		// Ensure Android keeps cellular data online while Wi-Fi is connected, and disable Wi-Fi auto-fallback.
		_ = exec.Command("settings", "put", "global", "mobile_data_always_on", "1").Run()
		_ = exec.Command("settings", "put", "global", "wifi_watchdog_poor_network_test_enabled", "0").Run()
		if iface == "" {
			for i := 0; i < 6; i++ {
				ci := sysinfo.DetectCellular()
				if ci.Active && ci.Iface != "" {
					iface = ci.Iface
					break
				}
				time.Sleep(500 * time.Millisecond)
			}
		}
	}
	if err := s.Mgr.SetCellularConfig(req.Enabled, lockWiFi, iface); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	ci := sysinfo.DetectCellular()
	writeJSON(w, 200, map[string]any{
		"ok":              true,
		"cellular":        ci,
		"cellular_config": s.Mgr.GetCellularConfig(),
	})
}

func (s *Server) handleCellularReconnect(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, 405, "method not allowed")
		return
	}
	// Toggle cellular data only (keeps wlan0 / host Wi-Fi 100% online) to obtain a fresh carrier LTE IP.
	_ = exec.Command("svc", "data", "disable").Run()
	time.Sleep(2 * time.Second)
	_ = exec.Command("settings", "put", "global", "mobile_data_always_on", "1").Run()
	_ = exec.Command("svc", "data", "enable").Run()
	var ci sysinfo.CellularInfo
	for i := 0; i < 16; i++ {
		time.Sleep(500 * time.Millisecond)
		ci = sysinfo.DetectCellular()
		if ci.Active && ci.Iface != "" {
			_, _ = s.Mgr.SyncCellularIface(ci.Iface)
			break
		}
	}
	writeJSON(w, 200, map[string]any{
		"ok":              true,
		"cellular":        ci,
		"cellular_config": s.Mgr.GetCellularConfig(),
	})
}

func (s *Server) handleDeviceAlias(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, 405, "method not allowed")
		return
	}
	var req struct {
		IP    string `json:"ip"`
		Alias string `json:"alias"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&req); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	if err := s.Mgr.SaveDeviceAlias(req.IP, req.Alias); err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	if mac, host := s.lookupMACAndHost(req.IP); mac != "" {
		_ = s.Mgr.BindDeviceMAC(mac, req.IP, "", req.Alias, host)
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

func (s *Server) handleLogs(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	writeJSON(w, 200, map[string]any{
		"ok":      true,
		"log":     sysinfo.ReadTail(s.Mgr.LogPath, 150),
		"logging": s.Mgr.GetLogSettings(),
	})
}

func (s *Server) handleLogging(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		writeJSON(w, 200, map[string]any{
			"ok":      true,
			"logging": s.Mgr.GetLogSettings(),
		})
	case http.MethodPost:
		var req struct {
			Enabled *bool `json:"enabled"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&req); err != nil || req.Enabled == nil {
			writeErr(w, http.StatusBadRequest, "enabled must be a boolean")
			return
		}
		if err := s.Mgr.SetLogEnabled(*req.Enabled); err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, 200, map[string]any{
			"ok":      true,
			"logging": s.Mgr.GetLogSettings(),
		})
	default:
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

func (s *Server) ensureBalancer() *balancer.Engine {
	if s.Balancer == nil {
		s.Balancer = balancer.NewEngine(s.Mgr, s.ClashAddr)
	}
	return s.Balancer
}

func (s *Server) handleGetGroups(w http.ResponseWriter, r *http.Request) {
	eng := s.ensureBalancer()
	writeJSON(w, 200, map[string]any{
		"ok":     true,
		"groups": eng.Snapshot(r.Context()),
	})
}

func (s *Server) handleSaveGroup(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, 405, "method not allowed")
		return
	}
	var req struct {
		config.ProxyGroupSpec
		OldTag string `json:"old_tag"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 32*1024)).Decode(&req); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	if err := s.Mgr.SaveGroup(req.ProxyGroupSpec, req.OldTag); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	eng := s.ensureBalancer()
	if eng.ClashAddr != "" {
		tag := req.Tag
		go func() {
			// Wait briefly for reloaded sing-box & Clash API to warm up before initial probe.
			time.Sleep(1500 * time.Millisecond)
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			_ = eng.EvaluateGroup(ctx, tag)
		}()
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

func (s *Server) handleDeleteGroup(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, 405, "method not allowed")
		return
	}
	var req struct {
		Tag string `json:"tag"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&req); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	if err := s.Mgr.DeleteGroup(req.Tag); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

func (s *Server) handleSelectGroup(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, 405, "method not allowed")
		return
	}
	var req struct {
		Tag    string `json:"tag"`
		Member string `json:"member"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&req); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	if err := s.ensureBalancer().SelectManual(r.Context(), req.Tag, req.Member); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

func (s *Server) handleEvaluateGroups(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, 405, "method not allowed")
		return
	}
	var req struct {
		Tag string `json:"tag"`
	}
	_ = json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&req)
	eng := s.ensureBalancer()
	if req.Tag != "" {
		if err := eng.EvaluateGroup(r.Context(), req.Tag); err != nil {
			writeErr(w, 400, err.Error())
			return
		}
	} else {
		eng.EvaluateDue(r.Context(), true)
	}
	writeJSON(w, 200, map[string]any{
		"ok":     true,
		"groups": eng.Snapshot(r.Context()),
	})
}

func (s *Server) clashProxyHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.ClashAddr == "" {
			writeErr(w, 503, "Clash API 未启用")
			return
		}
		target, err := url.Parse("http://" + s.ClashAddr)
		if err != nil {
			writeErr(w, 500, err.Error())
			return
		}
		proxy := httputil.NewSingleHostReverseProxy(target)
		proxy.Transport = &http.Transport{
			DialContext:           (&net.Dialer{Timeout: 2 * time.Second}).DialContext,
			ResponseHeaderTimeout: 3 * time.Second,
		}
		proxy.ErrorHandler = func(w http.ResponseWriter, r *http.Request, err error) {
			writeErr(w, 502, "Clash API 暂不可用: "+err.Error())
		}
		r.URL.Path = strings.TrimPrefix(r.URL.Path, "/api/clash")
		if r.URL.Path == "" {
			r.URL.Path = "/"
		}
		r.Host = target.Host
		proxy.ServeHTTP(w, r)
	})
}
