package server

import (
	"context"
	"embed"
	"encoding/json"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"sort"
	"strings"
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
	mux.HandleFunc("/api/nodes/auto-ports", s.handleAutoPorts)
	mux.HandleFunc("/api/groups", s.handleGetGroups)
	mux.HandleFunc("/api/groups/save", s.handleSaveGroup)
	mux.HandleFunc("/api/groups/delete", s.handleDeleteGroup)
	mux.HandleFunc("/api/groups/select", s.handleSelectGroup)
	mux.HandleFunc("/api/groups/evaluate", s.handleEvaluateGroups)
	mux.HandleFunc("/api/rules/save", s.handleSaveRules)
	mux.HandleFunc("/api/devices/assign", s.handleAssignDevice)
	mux.HandleFunc("/api/local/assign", s.handleAssignLocal)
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

func (s *Server) handleStatus(w http.ResponseWriter, r *http.Request) {
	arpPath := s.ArpPath
	if arpPath == "" {
		arpPath = "/proc/net/arp"
	}
	leasePath := s.LeasePath
	if leasePath == "" {
		leasePath = "/data/local/tmp/s8-dnsmasq.leases"
	}
	obs, rules, finalOb, err := s.Mgr.ExtractSummary()
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	meta := s.Mgr.LoadMeta()
	devices := sysinfo.ReadDevices(arpPath, leasePath)
	// Ensure configured single-IP /32 devices show even before ARP warms
	seen := map[string]bool{}
	for i := range devices {
		seen[devices[i].IP] = true
	}
	usbIf := sysinfo.DetectUSBIface()
	wanIf := sysinfo.DetectWANIface()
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
					devices = append(devices, sysinfo.Device{IP: ip, Iface: usbIf, State: "CONFIGURED"})
				}
			}
		}
	}
	for i := range devices {
		if dm, ok := meta.Devices[devices[i].IP]; ok {
			devices[i].Alias = dm.Alias
		}
		devices[i].Outbound = matchRuleForIP(devices[i].IP, enabledRules, finalOb)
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
	writeJSON(w, 200, map[string]any{
		"ok":             true,
		"outbounds":      obs,
		"rules":          rules,
		"final_outbound": finalOb,
		"ports":          meta.Ports,
		"xray_nodes":     meta.XrayNodes,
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
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 128*1024)).Decode(&req); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	if len(req.Outbound) == 0 {
		writeErr(w, 400, "节点数据为空")
		return
	}
	if err := s.Mgr.UpsertOutbounds([]map[string]any{req.Outbound}, req.Replace); err != nil {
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
	writeJSON(w, 200, res)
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
	if err := s.Mgr.AssignDevice(req.IP, req.Outbound); err != nil {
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
	writeJSON(w, 200, map[string]any{"ok": true})
}

func (s *Server) handleLogs(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, 200, map[string]any{
		"ok":  true,
		"log": sysinfo.ReadTail(s.Mgr.LogPath, 150),
	})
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
