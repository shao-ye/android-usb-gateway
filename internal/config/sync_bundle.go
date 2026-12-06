package config

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const BundleSchemaVersion = 1

type BundleSummary struct {
	Nodes     int `json:"nodes"`
	XrayNodes int `json:"xray_nodes"`
	Rules     int `json:"rules"`
	Groups    int `json:"groups"`
	Devices   int `json:"devices"`
}

// Bundle captures the complete restorable S8 gateway configuration.
// Transient fields such as TestResults are stripped so content hashes remain stable.
type Bundle struct {
	SchemaVersion int            `json:"schema_version"`
	PanelVersion  string         `json:"panel_version,omitempty"`
	CreatedAt     string         `json:"created_at"`
	GatewayConfig map[string]any `json:"gateway_config"`
	Meta          MetaStore      `json:"meta"`
	XrayConfig    map[string]any `json:"xray_config,omitempty"`
	ServiceScript string         `json:"service_script,omitempty"`
}

func summarizeBundle(cfg map[string]any, ms MetaStore) BundleSummary {
	nodeCount := 0
	for _, ob := range extractOutboundList(cfg) {
		t, _ := ob["type"].(string)
		tag, _ := ob["tag"].(string)
		if t == "direct" || t == "block" || t == "dns" || t == "selector" || tag == "direct" || tag == "block" || tag == "dns-out" {
			continue
		}
		nodeCount++
	}
	ruleCount := len(ms.Rules)
	if ruleCount == 0 {
		rules, _ := extractRouteRules(cfg)
		ruleCount = len(rules)
	}
	return BundleSummary{
		Nodes:     nodeCount,
		XrayNodes: len(ms.XrayNodes),
		Rules:     ruleCount,
		Groups:    len(ms.Groups),
		Devices:   len(ms.Devices),
	}
}

func cloneJSONMap(src map[string]any) (map[string]any, error) {
	b, err := json.Marshal(src)
	if err != nil {
		return nil, err
	}
	var dst map[string]any
	if err := json.Unmarshal(b, &dst); err != nil {
		return nil, err
	}
	return dst, nil
}

// ComputeBundleHash computes a deterministic SHA-256 over the meaningful proxy config
// (sing-box config + metadata excluding transient test results).
func ComputeBundleHash(b *Bundle) (string, error) {
	if b == nil {
		return "", fmt.Errorf("empty bundle")
	}
	cleanMeta := b.Meta
	cleanMeta.TestResults = nil
	canonical := struct {
		SchemaVersion int            `json:"schema_version"`
		GatewayConfig map[string]any `json:"gateway_config"`
		Meta          MetaStore      `json:"meta"`
	}{
		SchemaVersion: b.SchemaVersion,
		GatewayConfig: b.GatewayConfig,
		Meta:          cleanMeta,
	}
	raw, err := json.Marshal(canonical)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:]), nil
}

// ExportBundle reads the current gateway config + metadata safely under lock.
func (m *Manager) ExportBundle(panelVersion string) (*Bundle, BundleSummary, string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	cfg, err := m.loadRawUnlocked()
	if err != nil {
		return nil, BundleSummary{}, "", fmt.Errorf("读取 sing-box 配置失败: %w", err)
	}
	ms := m.loadMetaUnlocked()
	ms.TestResults = nil

	var xrayCfg map[string]any
	if m.XrayConfigPath != "" {
		if raw, err := os.ReadFile(m.XrayConfigPath); err == nil {
			_ = json.Unmarshal(raw, &xrayCfg)
		}
	}

	var svcScript string
	if m.ConfigPath != "" {
		svcPath := filepath.Join(filepath.Dir(m.ConfigPath), "service.sh")
		if raw, err := os.ReadFile(svcPath); err == nil && len(raw) <= 256*1024 {
			svcScript = string(raw)
		}
	}

	b := &Bundle{
		SchemaVersion: BundleSchemaVersion,
		PanelVersion:  panelVersion,
		CreatedAt:     time.Now().UTC().Format(time.RFC3339),
		GatewayConfig: cfg,
		Meta:          ms,
		XrayConfig:    xrayCfg,
		ServiceScript: svcScript,
	}
	summary := summarizeBundle(cfg, ms)
	hash, err := ComputeBundleHash(b)
	if err != nil {
		return nil, BundleSummary{}, "", err
	}
	return b, summary, hash, nil
}

// RestoreBundle validates and applies a full gateway snapshot atomically.
// On any validation or reload error, the previous local config files and daemons are rolled back.
func (m *Manager) RestoreBundle(b *Bundle) (BundleSummary, error) {
	if b == nil || len(b.GatewayConfig) == 0 {
		return BundleSummary{}, fmt.Errorf("快照内容为空或缺少 gateway_config")
	}
	if _, ok := b.GatewayConfig["outbounds"]; !ok {
		return BundleSummary{}, fmt.Errorf("快照缺少 outbounds 字段")
	}
	if _, ok := b.GatewayConfig["route"]; !ok {
		return BundleSummary{}, fmt.Errorf("快照缺少 route 字段")
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	m.suppressNotify = true
	defer func() { m.suppressNotify = false }()

	// Snapshot current files in memory and on disk (.pre-restore.bak) for rollback safety.
	prevCfg, hasPrevCfg := readOptionalFile(m.ConfigPath)
	prevMeta, hasPrevMeta := readOptionalFile(m.MetaPath)
	prevXray, hasPrevXray := readOptionalFile(m.XrayConfigPath)

	if hasPrevCfg && m.ConfigPath != "" {
		_ = os.WriteFile(m.ConfigPath+".pre-restore.bak", prevCfg, 0600)
	}
	if hasPrevMeta && m.MetaPath != "" {
		_ = os.WriteFile(m.MetaPath+".pre-restore.bak", prevMeta, 0600)
	}
	if hasPrevXray && m.XrayConfigPath != "" {
		_ = os.WriteFile(m.XrayConfigPath+".pre-restore.bak", prevXray, 0600)
	}

	cfgClone, err := cloneJSONMap(b.GatewayConfig)
	if err != nil {
		return BundleSummary{}, fmt.Errorf("解析恢复配置失败: %w", err)
	}

	ms := b.Meta
	if ms.Devices == nil {
		ms.Devices = map[string]DeviceMeta{}
	}
	if ms.Ports == nil {
		ms.Ports = map[string]int{}
	}
	if ms.XrayNodes == nil {
		ms.XrayNodes = map[string]XrayNodeSpec{}
	}
	ms.TestResults = map[string]TestResult{}

	// Normalize config metadata flags & ensure route rules match meta rules when present.
	if len(ms.Rules) > 0 {
		if routeMap, ok := cfgClone["route"].(map[string]any); ok {
			finalOb, _ := routeMap["final"].(string)
			obs := extractOutboundList(cfgClone)
			validObs := map[string]bool{"direct": true, "block": true, "dns-out": true}
			for _, ob := range obs {
				if tag, _ := ob["tag"].(string); tag != "" {
					validObs[tag] = true
				}
			}
			for _, g := range ms.Groups {
				if strings.TrimSpace(g.Tag) != "" {
					validObs[strings.TrimSpace(g.Tag)] = true
				}
			}
			if finalOb != "" && !validObs[finalOb] {
				routeMap["final"] = "direct"
			}
		}
	}

	if err := m.applyConfigWithSyncUnlocked(cfgClone, ms); err != nil {
		// Roll back any partially written files and restore previous daemons.
		if hasPrevCfg && m.ConfigPath != "" {
			_ = os.WriteFile(m.ConfigPath, prevCfg, 0600)
		}
		if hasPrevMeta && m.MetaPath != "" {
			_ = os.WriteFile(m.MetaPath, prevMeta, 0600)
		}
		if m.XrayConfigPath != "" {
			if hasPrevXray {
				_ = os.WriteFile(m.XrayConfigPath, prevXray, 0600)
				_ = m.reloadXrayUnlocked(true)
			} else {
				_ = m.reloadXrayUnlocked(false)
				_ = os.Remove(m.XrayConfigPath)
			}
		}
		if hasPrevCfg {
			_ = m.reloadSingBoxUnlocked()
		}
		return BundleSummary{}, fmt.Errorf("恢复校验失败（已自动回滚原配置）: %w", err)
	}

	return summarizeBundle(cfgClone, ms), nil
}

func readOptionalFile(path string) ([]byte, bool) {
	if path == "" {
		return nil, false
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, false
	}
	return b, true
}
