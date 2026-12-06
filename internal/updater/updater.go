package updater

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"s8-panel/internal/config"
	"s8-panel/internal/syncer"
)

const (
	DefaultRepo    = "shao-ye/android-usb-gateway"
	DefaultAPIBase = "https://api.github.com"
	maxDownloadLen = 96 << 20 // 96 MiB hard safety limit
)

type Engine struct {
	CurrentVersion  string
	Repo            string
	ModuleDir       string
	RuntimePanelBin string
	Mgr             *config.Manager
	APIBase         string
	HTTPClient      *http.Client
	SkipVerifyExec  bool // unit tests only
	NoRestart       bool // unit tests only

	mu sync.Mutex
}

type AssetInfo struct {
	Name        string `json:"name"`
	Size        int64  `json:"size"`
	DownloadURL string `json:"download_url"`
}

type CheckResult struct {
	CurrentVersion string     `json:"current_version"`
	LatestVersion  string     `json:"latest_version"`
	HasUpdate      bool       `json:"has_update"`
	PublishedAt    string     `json:"published_at"`
	ReleaseURL     string     `json:"release_url"`
	ReleaseNotes   string     `json:"release_notes"`
	PanelAsset     *AssetInfo `json:"panel_asset,omitempty"`
	MagiskAsset    *AssetInfo `json:"magisk_asset,omitempty"`
	SHA256Asset    *AssetInfo `json:"sha256_asset,omitempty"`
	Via            string     `json:"via,omitempty"`
}

type ApplyResult struct {
	Mode           string   `json:"mode"`
	FromVersion    string   `json:"from_version"`
	ToVersion      string   `json:"to_version"`
	UpdatedFiles   []string `json:"updated_files"`
	SHA256Verified string   `json:"sha256_verified"`
	Restarting     bool     `json:"restarting"`
	Message        string   `json:"message"`
}

type ghRelease struct {
	TagName     string `json:"tag_name"`
	PublishedAt string `json:"published_at"`
	HTMLURL     string `json:"html_url"`
	Body        string `json:"body"`
	Assets      []struct {
		Name               string `json:"name"`
		Size               int64  `json:"size"`
		BrowserDownloadURL string `json:"browser_download_url"`
	} `json:"assets"`
}

func NewEngine(mgr *config.Manager, currentVersion string) *Engine {
	modDir := "/data/adb/modules/s8_gateway"
	if mgr != nil && mgr.ConfigPath != "" {
		modDir = filepath.Dir(mgr.ConfigPath)
	}
	if strings.TrimSpace(currentVersion) == "" {
		currentVersion = "dev"
	}
	return &Engine{
		CurrentVersion:  currentVersion,
		Repo:            DefaultRepo,
		ModuleDir:       modDir,
		RuntimePanelBin: "/data/local/tmp/s8-panel",
		Mgr:             mgr,
		APIBase:         DefaultAPIBase,
	}
}

func (e *Engine) repoName() string {
	if strings.TrimSpace(e.Repo) != "" {
		return strings.TrimSpace(e.Repo)
	}
	return DefaultRepo
}

func (e *Engine) apiBase() string {
	if strings.TrimSpace(e.APIBase) != "" {
		return strings.TrimRight(strings.TrimSpace(e.APIBase), "/")
	}
	return DefaultAPIBase
}

// CompareVersions compares two semver strings like "v1.2.0" and "v1.3.0".
// Returns -1 if a < b, 0 if equal, 1 if a > b. "dev" is always older than any valid semver.
func CompareVersions(a, b string) int {
	pa, okA := parseSemver(a)
	pb, okB := parseSemver(b)
	if !okA && !okB {
		return strings.Compare(strings.TrimSpace(a), strings.TrimSpace(b))
	}
	if !okA {
		return -1
	}
	if !okB {
		return 1
	}
	for i := 0; i < 3; i++ {
		if pa[i] < pb[i] {
			return -1
		}
		if pa[i] > pb[i] {
			return 1
		}
	}
	return 0
}

func parseSemver(raw string) ([3]int, bool) {
	s := strings.TrimSpace(strings.TrimPrefix(strings.ToLower(raw), "v"))
	if idx := strings.IndexAny(s, "-+"); idx >= 0 {
		s = s[:idx]
	}
	parts := strings.Split(s, ".")
	if len(parts) < 2 || len(parts) > 3 {
		return [3]int{}, false
	}
	var out [3]int
	for i := 0; i < len(parts); i++ {
		n, err := strconv.Atoi(parts[i])
		if err != nil || n < 0 {
			return [3]int{}, false
		}
		out[i] = n
	}
	return out, true
}

type clientChoice struct {
	name   string
	client *http.Client
}

func (e *Engine) httpClients(timeout time.Duration) []clientChoice {
	if e.HTTPClient != nil {
		return []clientChoice{{name: "custom", client: e.HTTPClient}}
	}
	var list []clientChoice
	// Prefer an active local sing-box mixed port first (fast & reliable for GitHub in China)
	if e.Mgr != nil {
		meta := e.Mgr.LoadMeta()
		for _, port := range meta.Ports {
			if port > 0 {
				if proxyURL, err := url.Parse(fmt.Sprintf("http://127.0.0.1:%d", port)); err == nil {
					list = append(list, clientChoice{
						name: fmt.Sprintf("local-proxy:%d", port),
						client: &http.Client{
							Timeout: timeout,
							Transport: &http.Transport{
								Proxy:                 http.ProxyURL(proxyURL),
								TLSClientConfig:       syncer.TLSConfig(),
								DialContext:           (&net.Dialer{Timeout: 8 * time.Second}).DialContext,
								TLSHandshakeTimeout:   10 * time.Second,
								ResponseHeaderTimeout: 15 * time.Second,
							},
						},
					})
					break
				}
			}
		}
	}
	// Always fall back to direct wlan0/WAN so fresh gateways with 0 proxy nodes still work
	list = append(list, clientChoice{
		name: "direct",
		client: &http.Client{
			Timeout: timeout,
			Transport: &http.Transport{
				Proxy:                 nil,
				TLSClientConfig:       syncer.TLSConfig(),
				DialContext:           (&net.Dialer{Timeout: 8 * time.Second}).DialContext,
				TLSHandshakeTimeout:   10 * time.Second,
				ResponseHeaderTimeout: 15 * time.Second,
			},
		},
	})
	return list
}

func (e *Engine) fetchBytes(ctx context.Context, rawURL string, timeout time.Duration) ([]byte, string, error) {
	var lastErr error
	for _, ch := range e.httpClients(timeout) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
		if err != nil {
			return nil, "", err
		}
		req.Header.Set("User-Agent", "android-usb-gateway-panel/"+e.CurrentVersion)
		req.Header.Set("Accept", "application/vnd.github+json")
		resp, err := ch.client.Do(req)
		if err != nil {
			lastErr = fmt.Errorf("%s: %w", ch.name, err)
			continue
		}
		data, rerr := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
		resp.Body.Close()
		if rerr != nil {
			lastErr = fmt.Errorf("%s read: %w", ch.name, rerr)
			continue
		}
		if resp.StatusCode != 200 {
			lastErr = fmt.Errorf("%s HTTP %d: %s", ch.name, resp.StatusCode, strings.TrimSpace(string(data)))
			continue
		}
		return data, ch.name, nil
	}
	return nil, "", lastErr
}

func (e *Engine) downloadToFile(ctx context.Context, rawURL, destPath string) (string, int64, error) {
	var lastErr error
	for _, ch := range e.httpClients(180 * time.Second) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
		if err != nil {
			return "", 0, err
		}
		req.Header.Set("User-Agent", "android-usb-gateway-panel/"+e.CurrentVersion)
		resp, err := ch.client.Do(req)
		if err != nil {
			lastErr = fmt.Errorf("%s: %w", ch.name, err)
			continue
		}
		if resp.StatusCode != 200 {
			resp.Body.Close()
			lastErr = fmt.Errorf("%s HTTP %d", ch.name, resp.StatusCode)
			continue
		}
		f, err := os.OpenFile(destPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0600)
		if err != nil {
			resp.Body.Close()
			return "", 0, err
		}
		h := sha256.New()
		n, copyErr := io.Copy(io.MultiWriter(f, h), io.LimitReader(resp.Body, maxDownloadLen+1))
		closeErr := f.Close()
		resp.Body.Close()
		if copyErr != nil || closeErr != nil {
			_ = os.Remove(destPath)
			lastErr = fmt.Errorf("%s write: %v %v", ch.name, copyErr, closeErr)
			continue
		}
		if n > maxDownloadLen {
			_ = os.Remove(destPath)
			return "", 0, fmt.Errorf("下载文件超出安全上限 (%d bytes)", maxDownloadLen)
		}
		return hex.EncodeToString(h.Sum(nil)), n, nil
	}
	return "", 0, lastErr
}

func (e *Engine) Check(ctx context.Context) (CheckResult, error) {
	relURL := fmt.Sprintf("%s/repos/%s/releases/latest", e.apiBase(), e.repoName())
	raw, via, err := e.fetchBytes(ctx, relURL, 20*time.Second)
	if err != nil {
		return CheckResult{}, fmt.Errorf("检查 GitHub 最新版本失败: %w", err)
	}
	var rel ghRelease
	if err := json.Unmarshal(raw, &rel); err != nil {
		return CheckResult{}, fmt.Errorf("解析 GitHub Release 响应失败: %w", err)
	}
	res := CheckResult{
		CurrentVersion: e.CurrentVersion,
		LatestVersion:  rel.TagName,
		HasUpdate:      CompareVersions(e.CurrentVersion, rel.TagName) < 0,
		PublishedAt:    rel.PublishedAt,
		ReleaseURL:     rel.HTMLURL,
		ReleaseNotes:   strings.TrimSpace(rel.Body),
		Via:            via,
	}
	for _, a := range rel.Assets {
		ai := &AssetInfo{Name: a.Name, Size: a.Size, DownloadURL: a.BrowserDownloadURL}
		switch {
		case a.Name == "s8-panel":
			res.PanelAsset = ai
		case strings.HasPrefix(a.Name, "android-usb-gateway-magisk-") && strings.HasSuffix(a.Name, ".zip"):
			res.MagiskAsset = ai
		case a.Name == "SHA256SUMS.txt":
			res.SHA256Asset = ai
		}
	}
	return res, nil
}

func parseSHA256Sums(raw []byte) map[string]string {
	out := map[string]string{}
	for _, line := range strings.Split(string(raw), "\n") {
		fields := strings.Fields(strings.TrimSpace(line))
		if len(fields) >= 2 && len(fields[0]) == 64 {
			name := strings.TrimPrefix(fields[1], "*")
			out[name] = strings.ToLower(fields[0])
		}
	}
	return out
}

// VerifyELF64ARM64 checks that the file starts with an ELF64 little-endian AArch64 header.
func VerifyELF64ARM64(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	var hdr [20]byte
	if _, err := io.ReadFull(f, hdr[:]); err != nil {
		return fmt.Errorf("二进制文件头不完整: %w", err)
	}
	if !bytes.Equal(hdr[0:4], []byte{0x7f, 'E', 'L', 'F'}) {
		return fmt.Errorf("不是合法 ELF 可执行文件")
	}
	if hdr[4] != 2 || hdr[5] != 1 {
		return fmt.Errorf("不是 64 位小端 ELF 文件 (class=%d data=%d)", hdr[4], hdr[5])
	}
	machine := binary.LittleEndian.Uint16(hdr[18:20])
	if machine != 183 { // EM_AARCH64 = 183 (0xB7)
		return fmt.Errorf("CPU 架构不匹配，期望 arm64 (183)，实际 %d", machine)
	}
	return nil
}

func copyAtomic(src, dst string, perm os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(dst), 0755); err != nil {
		return err
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()

	tmp := dst + ".new"
	out, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, perm)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := out.Sync(); err != nil {
		out.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := out.Close(); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err := os.Chmod(tmp, perm); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	// Keep one rollback copy if destination already existed
	if _, err := os.Stat(dst); err == nil {
		_ = copySimple(dst, dst+".pre-update.bak", perm)
	}
	return os.Rename(tmp, dst)
}

func copySimple(src, dst string, perm os.FileMode) error {
	b, err := os.ReadFile(src)
	if err != nil {
		return err
	}
	return os.WriteFile(dst, b, perm)
}

func (e *Engine) Apply(ctx context.Context, mode string) (ApplyResult, error) {
	e.mu.Lock()
	defer e.mu.Unlock()

	mode = strings.ToLower(strings.TrimSpace(mode))
	if mode == "" {
		mode = "panel"
	}
	if mode != "panel" && mode != "full" {
		return ApplyResult{}, fmt.Errorf("不支持的升级模式: %s（仅支持 panel 或 full）", mode)
	}

	info, err := e.Check(ctx)
	if err != nil {
		return ApplyResult{}, err
	}
	if info.SHA256Asset == nil {
		return ApplyResult{}, fmt.Errorf("Release %s 缺少 SHA256SUMS.txt，为安全起见已拒绝升级", info.LatestVersion)
	}
	shaRaw, _, err := e.fetchBytes(ctx, info.SHA256Asset.DownloadURL, 20*time.Second)
	if err != nil {
		return ApplyResult{}, fmt.Errorf("下载 SHA256SUMS.txt 失败: %w", err)
	}
	sums := parseSHA256Sums(shaRaw)

	stageDir, err := os.MkdirTemp("", "s8-update-*")
	if err != nil {
		return ApplyResult{}, err
	}
	defer os.RemoveAll(stageDir)

	if mode == "panel" {
		return e.applyPanelOnly(ctx, info, sums, stageDir)
	}
	return e.applyFullMagisk(ctx, info, sums, stageDir)
}

func (e *Engine) applyPanelOnly(ctx context.Context, info CheckResult, sums map[string]string, stageDir string) (ApplyResult, error) {
	if info.PanelAsset == nil {
		return ApplyResult{}, fmt.Errorf("Release %s 缺少 s8-panel 资产", info.LatestVersion)
	}
	expectSHA := sums[info.PanelAsset.Name]
	if expectSHA == "" {
		return ApplyResult{}, fmt.Errorf("SHA256SUMS.txt 中未找到 %s 的校验和", info.PanelAsset.Name)
	}

	dlPath := filepath.Join(stageDir, "s8-panel")
	gotSHA, _, err := e.downloadToFile(ctx, info.PanelAsset.DownloadURL, dlPath)
	if err != nil {
		return ApplyResult{}, fmt.Errorf("下载 s8-panel 失败: %w", err)
	}
	if gotSHA != expectSHA {
		return ApplyResult{}, fmt.Errorf("s8-panel SHA-256 校验失败: 期望 %s, 实际 %s", expectSHA, gotSHA)
	}
	if !e.SkipVerifyExec {
		if err := VerifyELF64ARM64(dlPath); err != nil {
			return ApplyResult{}, fmt.Errorf("校验新 s8-panel 失败: %w", err)
		}
		_ = os.Chmod(dlPath, 0755)
		if out, err := exec.CommandContext(ctx, dlPath, "-version").CombinedOutput(); err != nil {
			return ApplyResult{}, fmt.Errorf("试运行新 s8-panel -version 失败: %v (%s)", err, strings.TrimSpace(string(out)))
		}
	}

	updated := []string{}
	modPanel := filepath.Join(e.ModuleDir, "s8-panel")
	if err := copyAtomic(dlPath, modPanel, 0755); err != nil {
		return ApplyResult{}, fmt.Errorf("写入模块目录 s8-panel 失败: %w", err)
	}
	updated = append(updated, modPanel)

	if e.RuntimePanelBin != "" && e.RuntimePanelBin != modPanel {
		if err := copyAtomic(dlPath, e.RuntimePanelBin, 0755); err != nil {
			return ApplyResult{}, fmt.Errorf("更新运行目录 s8-panel 失败: %w", err)
		}
		updated = append(updated, e.RuntimePanelBin)
	}

	if !e.NoRestart {
		go func() {
			time.Sleep(900 * time.Millisecond)
			log.Printf("[s8-updater] exiting old s8-panel (%s -> %s) so watchdog restarts new binary", e.CurrentVersion, info.LatestVersion)
			os.Exit(0)
		}()
	}

	return ApplyResult{
		Mode:           "panel",
		FromVersion:    e.CurrentVersion,
		ToVersion:      info.LatestVersion,
		UpdatedFiles:   updated,
		SHA256Verified: gotSHA,
		Restarting:     !e.NoRestart,
		Message:        fmt.Sprintf("面板已升级至 %s（SHA-256 校验通过），约 5 秒内自动热重启生效，期间不断网。", info.LatestVersion),
	}, nil
}

func (e *Engine) applyFullMagisk(ctx context.Context, info CheckResult, sums map[string]string, stageDir string) (ApplyResult, error) {
	if info.MagiskAsset == nil {
		return ApplyResult{}, fmt.Errorf("Release %s 缺少 Magisk 完整包", info.LatestVersion)
	}
	expectSHA := sums[info.MagiskAsset.Name]
	if expectSHA == "" {
		return ApplyResult{}, fmt.Errorf("SHA256SUMS.txt 中未找到 %s 的校验和", info.MagiskAsset.Name)
	}

	zipPath := filepath.Join(stageDir, info.MagiskAsset.Name)
	gotSHA, _, err := e.downloadToFile(ctx, info.MagiskAsset.DownloadURL, zipPath)
	if err != nil {
		return ApplyResult{}, fmt.Errorf("下载完整升级包失败: %w", err)
	}
	if gotSHA != expectSHA {
		return ApplyResult{}, fmt.Errorf("完整升级包 SHA-256 校验失败: 期望 %s, 实际 %s", expectSHA, gotSHA)
	}

	// Whitelist of upgradeable runtime files — NEVER overwrite user configs (s8-gateway.json, s8-sync.json, s8-panel-meta.json, etc.)
	allowed := map[string]os.FileMode{
		"s8-panel":     0755,
		"sing-box":     0755,
		"xray":         0755,
		"service.sh":   0755,
		"uninstall.sh": 0755,
		"module.prop":  0644,
		"geoip-cn.srs": 0644,
	}

	zr, err := zip.OpenReader(zipPath)
	if err != nil {
		return ApplyResult{}, fmt.Errorf("解压升级包失败: %w", err)
	}
	defer zr.Close()

	extractDir := filepath.Join(stageDir, "extracted")
	if err := os.MkdirAll(extractDir, 0755); err != nil {
		return ApplyResult{}, err
	}
	extracted := map[string]string{}
	for _, zf := range zr.File {
		name := filepath.Base(zf.Name)
		if zf.FileInfo().IsDir() || strings.Contains(zf.Name, "..") || name != zf.Name {
			continue
		}
		perm, ok := allowed[name]
		if !ok {
			continue
		}
		rc, err := zf.Open()
		if err != nil {
			return ApplyResult{}, err
		}
		dst := filepath.Join(extractDir, name)
		f, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, perm)
		if err != nil {
			rc.Close()
			return ApplyResult{}, err
		}
		_, cerr := io.Copy(f, io.LimitReader(rc, maxDownloadLen))
		f.Close()
		rc.Close()
		if cerr != nil {
			return ApplyResult{}, cerr
		}
		_ = os.Chmod(dst, perm)
		extracted[name] = dst
	}
	if _, ok := extracted["s8-panel"]; !ok {
		return ApplyResult{}, fmt.Errorf("升级包中未包含 s8-panel")
	}

	// Pre-flight validation before touching production files
	if !e.SkipVerifyExec {
		if p, ok := extracted["s8-panel"]; ok {
			if err := VerifyELF64ARM64(p); err != nil {
				return ApplyResult{}, fmt.Errorf("新 s8-panel 校验失败: %w", err)
			}
			if out, err := exec.CommandContext(ctx, p, "-version").CombinedOutput(); err != nil {
				return ApplyResult{}, fmt.Errorf("新 s8-panel 试运行失败: %v (%s)", err, strings.TrimSpace(string(out)))
			}
		}
		if sb, ok := extracted["sing-box"]; ok {
			if err := VerifyELF64ARM64(sb); err != nil {
				return ApplyResult{}, fmt.Errorf("新 sing-box 校验失败: %w", err)
			}
			if e.Mgr != nil && e.Mgr.ConfigPath != "" {
				if _, err := os.Stat(e.Mgr.ConfigPath); err == nil {
					if out, err := exec.CommandContext(ctx, sb, "check", "-c", e.Mgr.ConfigPath).CombinedOutput(); err != nil {
						return ApplyResult{}, fmt.Errorf("新 sing-box 与当前配置不兼容，已中止升级: %s", strings.TrimSpace(string(out)))
					}
				}
			}
		}
		if svc, ok := extracted["service.sh"]; ok {
			if out, err := exec.CommandContext(ctx, "/system/bin/sh", "-n", svc).CombinedOutput(); err != nil {
				return ApplyResult{}, fmt.Errorf("新 service.sh 语法检查失败: %v (%s)", err, strings.TrimSpace(string(out)))
			}
		}
	}

	updated := []string{}
	for name, src := range extracted {
		dst := filepath.Join(e.ModuleDir, name)
		if err := copyAtomic(src, dst, allowed[name]); err != nil {
			return ApplyResult{}, fmt.Errorf("写入 %s 失败: %w", name, err)
		}
		updated = append(updated, name)
	}
	if p, ok := extracted["s8-panel"]; ok && e.RuntimePanelBin != "" {
		_ = copyAtomic(p, e.RuntimePanelBin, 0755)
	}

	if !e.NoRestart {
		modDir := e.ModuleDir
		go func() {
			time.Sleep(1 * time.Second)
			log.Printf("[s8-updater] restarting gateway stack via %s/service.sh (%s -> %s)", modDir, e.CurrentVersion, info.LatestVersion)
			reloadCmd := fmt.Sprintf(
				`sleep 1; if [ -f /data/local/tmp/s8-watchdog.pid ]; then kill "$(cat /data/local/tmp/s8-watchdog.pid)" 2>/dev/null || true; fi; killall s8-sing-box s8-xray s8-panel 2>/dev/null || true; sleep 1; /system/bin/setsid /system/bin/sh "%s/service.sh" </dev/null >/dev/null 2>&1 &`,
				modDir,
			)
			_ = exec.Command("/system/bin/setsid", "/system/bin/sh", "-c", reloadCmd).Start()
		}()
	}

	return ApplyResult{
		Mode:           "full",
		FromVersion:    e.CurrentVersion,
		ToVersion:      info.LatestVersion,
		UpdatedFiles:   updated,
		SHA256Verified: gotSHA,
		Restarting:     !e.NoRestart,
		Message:        fmt.Sprintf("全量升级至 %s 成功（已更新 %d 个组件，配置完整保留），网关服务将在 8~12 秒内自动重启恢复。", info.LatestVersion, len(updated)),
	}, nil
}
