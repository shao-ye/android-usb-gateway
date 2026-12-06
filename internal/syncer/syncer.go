package syncer

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"s8-panel/internal/config"
)

// DefaultEndpoint can optionally be injected at build time via:
// -ldflags "-X s8panel/internal/syncer.DefaultEndpoint=https://sync.example.com"
var DefaultEndpoint = ""

const (
	DefaultProfile     = "s8-main"
	DefaultDebounceSec = 30
	PanelVersion       = "s8-panel-sync-v2"
)

var (
	userRe    = regexp.MustCompile(`^[a-z0-9_-]{3,32}$`)
	profileRe = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,48}$`)
)

type Settings struct {
	Endpoint     string `json:"endpoint"`
	Username     string `json:"username"`
	Profile      string `json:"profile"`
	Password     string `json:"password,omitempty"`
	AuthHash     string `json:"auth_hash,omitempty"`
	IsAdmin      bool   `json:"is_admin,omitempty"`
	AutoSync     bool   `json:"auto_sync"`
	DebounceSec  int    `json:"debounce_sec"`
	LastSyncedAt string `json:"last_synced_at,omitempty"`
	LastSHA256   string `json:"last_sha256,omitempty"`
	LastSnapID   string `json:"last_snap_id,omitempty"`
	LastError    string `json:"last_error,omitempty"`
	LastReason   string `json:"last_reason,omitempty"`
}

type SettingsView struct {
	Endpoint     string `json:"endpoint"`
	Username     string `json:"username"`
	Profile      string `json:"profile"`
	LoggedIn     bool   `json:"logged_in"`
	IsAdmin      bool   `json:"is_admin"`
	AutoSync     bool   `json:"auto_sync"`
	DebounceSec  int    `json:"debounce_sec"`
	LastSyncedAt string `json:"last_synced_at,omitempty"`
	LastSHA256   string `json:"last_sha256,omitempty"`
	LastSnapID   string `json:"last_snap_id,omitempty"`
	LastError    string `json:"last_error,omitempty"`
	LastReason   string `json:"last_reason,omitempty"`
}

type InviteInfo struct {
	Code       string   `json:"code"`
	Note       string   `json:"note"`
	MaxUses    int      `json:"max_uses"`
	UsedCount  int      `json:"used_count"`
	UsedBy     []string `json:"used_by"`
	Enabled    bool     `json:"enabled"`
	Status     string   `json:"status"`
	ExpiresAt  string   `json:"expires_at"`
	CreatedAt  string   `json:"created_at"`
	CreatedBy  string   `json:"created_by"`
	LastUsedAt string   `json:"last_used_at,omitempty"`
}

type CreateInviteReq struct {
	Code         string `json:"code"`
	Note         string `json:"note"`
	MaxUses      int    `json:"max_uses"`
	ExpiresHours int    `json:"expires_hours"`
}

type AdminUserInfo struct {
	Username     string `json:"username"`
	Role         string `json:"role"`
	InviteUsed   string `json:"invite_used"`
	CreatedAt    string `json:"created_at"`
	LastActiveAt string `json:"last_active_at"`
	DeviceCount  int    `json:"device_count"`
}

type SnapshotMeta struct {
	ID            string               `json:"id"`
	Username      string               `json:"username,omitempty"`
	Profile       string               `json:"profile"`
	CreatedAt     string               `json:"created_at"`
	Note          string               `json:"note"`
	Auto          bool                 `json:"auto"`
	SHA256        string               `json:"sha256"`
	Size          int                  `json:"size"`
	SchemaVersion int                  `json:"schema_version"`
	PanelVersion  string               `json:"panel_version"`
	Summary       config.BundleSummary `json:"summary"`
}

type SnapshotRecord struct {
	SnapshotMeta
	EncryptedFields
}

type ProfileInfo struct {
	Profile      string               `json:"profile"`
	Count        int                  `json:"count"`
	UpdatedAt    string               `json:"updated_at"`
	LatestID     string               `json:"latest_id"`
	LatestNote   string               `json:"latest_note"`
	LatestSHA256 string               `json:"latest_sha256"`
	Summary      config.BundleSummary `json:"summary"`
}

type UploadResult struct {
	Skipped  bool         `json:"skipped"`
	Reason   string       `json:"reason,omitempty"`
	Username string       `json:"username,omitempty"`
	Profile  string       `json:"profile"`
	Snapshot SnapshotMeta `json:"snapshot"`
	Total    int          `json:"total,omitempty"`
}

type Engine struct {
	Mgr          *config.Manager
	SettingsPath string
	HTTPClient   *http.Client // optional override for tests

	mu            sync.Mutex
	settings      Settings
	debounceTimer *time.Timer
	pendingReason string
}

func NewEngine(mgr *config.Manager, settingsPath string) *Engine {
	e := &Engine{
		Mgr:          mgr,
		SettingsPath: settingsPath,
	}
	e.loadSettingsUnlocked()
	return e
}

func NormalizeEndpoint(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return DefaultEndpoint, nil
	}
	if !strings.Contains(s, "://") {
		s = "https://" + s
	}
	u, err := url.Parse(s)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return "", fmt.Errorf("无效的云端同步地址: %s", raw)
	}
	return strings.TrimRight(u.String(), "/"), nil
}

func NormalizeUsername(raw string) (string, error) {
	u := strings.ToLower(strings.TrimSpace(raw))
	if !userRe.MatchString(u) {
		return "", fmt.Errorf("账号需为 3-32 位字母、数字、下划线或连字符")
	}
	return u, nil
}

func NormalizeProfile(raw string) (string, error) {
	p := strings.TrimSpace(raw)
	if p == "" {
		return DefaultProfile, nil
	}
	if !profileRe.MatchString(p) {
		return "", fmt.Errorf("设备名称仅支持 1-48 位字母、数字、下划线或连字符: %s", raw)
	}
	return p, nil
}

func (e *Engine) loadSettingsUnlocked() {
	s := Settings{
		Endpoint:    DefaultEndpoint,
		Profile:     DefaultProfile,
		AutoSync:    true,
		DebounceSec: DefaultDebounceSec,
	}
	if e.SettingsPath != "" {
		if b, err := os.ReadFile(e.SettingsPath); err == nil {
			_ = json.Unmarshal(b, &s)
		}
	}
	if ep, err := NormalizeEndpoint(s.Endpoint); err == nil {
		s.Endpoint = ep
	} else {
		s.Endpoint = DefaultEndpoint
	}
	if p, err := NormalizeProfile(s.Profile); err == nil {
		s.Profile = p
	} else {
		s.Profile = DefaultProfile
	}
	if s.Username != "" {
		if u, err := NormalizeUsername(s.Username); err == nil {
			s.Username = u
		} else {
			s.Username = ""
			s.Password = ""
			s.AuthHash = ""
		}
	}
	if s.Username != "" && s.Password != "" && s.AuthHash == "" {
		s.AuthHash = DeriveAuthHash(s.Username, s.Password)
	}
	if s.DebounceSec < 5 || s.DebounceSec > 600 {
		s.DebounceSec = DefaultDebounceSec
	}
	e.settings = s
}

func (e *Engine) saveSettingsUnlocked() error {
	if e.SettingsPath == "" {
		return nil
	}
	if dir := filepath.Dir(e.SettingsPath); dir != "" && dir != "." {
		_ = os.MkdirAll(dir, 0700)
	}
	b, err := json.MarshalIndent(e.settings, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(e.SettingsPath, append(b, '\n'), 0600)
}

func (e *Engine) viewFromSettings(s Settings) SettingsView {
	loggedIn := s.Endpoint != "" && s.Username != "" && s.Password != "" && s.AuthHash != ""
	return SettingsView{
		Endpoint:     s.Endpoint,
		Username:     s.Username,
		Profile:      s.Profile,
		LoggedIn:     loggedIn,
		IsAdmin:      loggedIn && s.IsAdmin,
		AutoSync:     s.AutoSync,
		DebounceSec:  s.DebounceSec,
		LastSyncedAt: s.LastSyncedAt,
		LastSHA256:   s.LastSHA256,
		LastSnapID:   s.LastSnapID,
		LastError:    s.LastError,
		LastReason:   s.LastReason,
	}
}

func (e *Engine) GetView() SettingsView {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.viewFromSettings(e.settings)
}

type SettingsUpdate struct {
	Endpoint    *string `json:"endpoint"`
	Profile     *string `json:"profile"`
	AutoSync    *bool   `json:"auto_sync"`
	DebounceSec *int    `json:"debounce_sec"`
}

func (e *Engine) UpdateSettings(u SettingsUpdate) (SettingsView, error) {
	e.mu.Lock()
	defer e.mu.Unlock()

	s := e.settings
	if u.Endpoint != nil {
		ep, err := NormalizeEndpoint(*u.Endpoint)
		if err != nil {
			return SettingsView{}, err
		}
		s.Endpoint = ep
	}
	if u.Profile != nil {
		p, err := NormalizeProfile(*u.Profile)
		if err != nil {
			return SettingsView{}, err
		}
		if p != s.Profile {
			s.LastSHA256 = ""
			s.LastSnapID = ""
		}
		s.Profile = p
	}
	if u.AutoSync != nil {
		s.AutoSync = *u.AutoSync
	}
	if u.DebounceSec != nil {
		if *u.DebounceSec < 5 || *u.DebounceSec > 600 {
			return SettingsView{}, fmt.Errorf("自动同步防抖时间应在 5~600 秒之间")
		}
		s.DebounceSec = *u.DebounceSec
	}

	e.settings = s
	if err := e.saveSettingsUnlocked(); err != nil {
		return SettingsView{}, err
	}
	return e.viewFromSettings(s), nil
}

func (e *Engine) Register(ctx context.Context, endpoint, username, password, inviteCode, profile string) (SettingsView, error) {
	ep, err := NormalizeEndpoint(endpoint)
	if err != nil {
		return SettingsView{}, err
	}
	user, err := NormalizeUsername(username)
	if err != nil {
		return SettingsView{}, err
	}
	if len(password) < 6 {
		return SettingsView{}, fmt.Errorf("密码长度至少需要 6 位")
	}
	if strings.TrimSpace(inviteCode) == "" {
		return SettingsView{}, fmt.Errorf("请输入注册邀请码")
	}
	prof := DefaultProfile
	if strings.TrimSpace(profile) != "" {
		prof, err = NormalizeProfile(profile)
		if err != nil {
			return SettingsView{}, err
		}
	} else {
		e.mu.Lock()
		if e.settings.Profile != "" {
			prof = e.settings.Profile
		}
		e.mu.Unlock()
	}

	authHash := DeriveAuthHash(user, password)
	body, _ := json.Marshal(map[string]any{
		"username":    user,
		"auth_hash":   authHash,
		"invite_code": strings.TrimSpace(inviteCode),
	})
	var regResp struct {
		OK      bool `json:"ok"`
		IsAdmin bool `json:"is_admin"`
	}
	if _, err := e.doCloudJSON(ctx, http.MethodPost, ep+"/auth/register", "", "", body, &regResp); err != nil {
		return SettingsView{}, err
	}

	e.mu.Lock()
	e.settings.Endpoint = ep
	e.settings.Username = user
	e.settings.Profile = prof
	e.settings.Password = password
	e.settings.AuthHash = authHash
	e.settings.IsAdmin = regResp.IsAdmin
	e.settings.LastSHA256 = ""
	e.settings.LastSnapID = ""
	e.settings.LastError = ""
	e.settings.LastReason = "已注册并登录"
	_ = e.saveSettingsUnlocked()
	view := e.viewFromSettings(e.settings)
	e.mu.Unlock()
	return view, nil
}

func (e *Engine) Login(ctx context.Context, endpoint, username, password, profile string) (SettingsView, []ProfileInfo, error) {
	ep, err := NormalizeEndpoint(endpoint)
	if err != nil {
		return SettingsView{}, nil, err
	}
	user, err := NormalizeUsername(username)
	if err != nil {
		return SettingsView{}, nil, err
	}
	if password == "" {
		return SettingsView{}, nil, fmt.Errorf("请输入密码")
	}
	prof := DefaultProfile
	if strings.TrimSpace(profile) != "" {
		prof, err = NormalizeProfile(profile)
		if err != nil {
			return SettingsView{}, nil, err
		}
	} else {
		e.mu.Lock()
		if e.settings.Profile != "" {
			prof = e.settings.Profile
		}
		e.mu.Unlock()
	}

	authHash := DeriveAuthHash(user, password)
	body, _ := json.Marshal(map[string]any{
		"username":  user,
		"auth_hash": authHash,
	})
	var resp struct {
		OK       bool          `json:"ok"`
		Username string        `json:"username"`
		IsAdmin  bool          `json:"is_admin"`
		Profiles []ProfileInfo `json:"profiles"`
	}
	if _, err := e.doCloudJSON(ctx, http.MethodPost, ep+"/auth/login", "", "", body, &resp); err != nil {
		return SettingsView{}, nil, err
	}
	if resp.Profiles == nil {
		resp.Profiles = []ProfileInfo{}
	}

	e.mu.Lock()
	e.settings.Endpoint = ep
	e.settings.Username = user
	e.settings.Profile = prof
	e.settings.Password = password
	e.settings.AuthHash = authHash
	e.settings.IsAdmin = resp.IsAdmin
	e.settings.LastSHA256 = ""
	e.settings.LastSnapID = ""
	e.settings.LastError = ""
	e.settings.LastReason = "账号已登录"
	_ = e.saveSettingsUnlocked()
	view := e.viewFromSettings(e.settings)
	e.mu.Unlock()
	return view, resp.Profiles, nil
}

func (e *Engine) Logout() SettingsView {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.debounceTimer != nil {
		e.debounceTimer.Stop()
		e.debounceTimer = nil
	}
	e.settings.Username = ""
	e.settings.Password = ""
	e.settings.AuthHash = ""
	e.settings.IsAdmin = false
	e.settings.LastSHA256 = ""
	e.settings.LastSnapID = ""
	e.settings.LastError = ""
	e.settings.LastReason = "已退出登录"
	_ = e.saveSettingsUnlocked()
	return e.viewFromSettings(e.settings)
}

func (e *Engine) ChangePassword(ctx context.Context, oldPassword, newPassword string) (SettingsView, *UploadResult, error) {
	e.mu.Lock()
	s := e.settings
	e.mu.Unlock()
	if s.Username == "" || s.AuthHash == "" || s.Password == "" {
		return SettingsView{}, nil, fmt.Errorf("请先登录云端账号")
	}
	if oldPassword == "" || oldPassword != s.Password {
		return SettingsView{}, nil, fmt.Errorf("当前旧密码不正确")
	}
	if len(newPassword) < 6 {
		return SettingsView{}, nil, fmt.Errorf("新密码长度至少需要 6 位")
	}
	if newPassword == oldPassword {
		return SettingsView{}, nil, fmt.Errorf("新密码不能与旧密码相同")
	}

	newAuthHash := DeriveAuthHash(s.Username, newPassword)
	body, _ := json.Marshal(map[string]any{"new_auth_hash": newAuthHash})
	if _, err := e.doCloudJSON(ctx, http.MethodPost, s.Endpoint+"/auth/change-password", s.Username, s.AuthHash, body, nil); err != nil {
		return SettingsView{}, nil, err
	}

	e.mu.Lock()
	e.settings.Password = newPassword
	e.settings.AuthHash = newAuthHash
	e.settings.LastSHA256 = ""
	e.settings.LastError = ""
	e.settings.LastReason = "密码已更新"
	_ = e.saveSettingsUnlocked()
	e.mu.Unlock()

	// Immediately re-encrypt & upload a fresh snapshot with the new password.
	upRes, err := e.UploadNow(ctx, "修改密码后重新加密备份", false, true)
	if err != nil {
		return e.GetView(), nil, fmt.Errorf("密码已更新，但重新上传加密备份失败（请手动点击立即备份）: %w", err)
	}
	return e.GetView(), upRes, nil
}

func (e *Engine) directClient() *http.Client {
	if e.HTTPClient != nil {
		return e.HTTPClient
	}
	return &http.Client{
		Timeout: 15 * time.Second,
		Transport: &http.Transport{
			Proxy:                 nil, // Direct via wlan0 (root uid=0 bypasses TPROXY)
			TLSClientConfig:       syncTLSConfig(),
			DialContext:           (&net.Dialer{Timeout: 8 * time.Second}).DialContext,
			TLSHandshakeTimeout:   8 * time.Second,
			ResponseHeaderTimeout: 12 * time.Second,
		},
	}
}

func (e *Engine) fallbackProxyClient() *http.Client {
	if e.HTTPClient != nil || e.Mgr == nil {
		return nil
	}
	meta := e.Mgr.LoadMeta()
	for _, port := range meta.Ports {
		if port > 0 {
			proxyURL, err := url.Parse(fmt.Sprintf("http://127.0.0.1:%d", port))
			if err != nil {
				continue
			}
			return &http.Client{
				Timeout: 18 * time.Second,
				Transport: &http.Transport{
					Proxy:                 http.ProxyURL(proxyURL),
					TLSClientConfig:       syncTLSConfig(),
					DialContext:           (&net.Dialer{Timeout: 8 * time.Second}).DialContext,
					TLSHandshakeTimeout:   8 * time.Second,
					ResponseHeaderTimeout: 12 * time.Second,
				},
			}
		}
	}
	return nil
}

func (e *Engine) doCloudJSON(ctx context.Context, method, fullURL, username, authHash string, reqBody []byte, out any) (int, error) {
	if strings.HasPrefix(fullURL, "/") || !strings.Contains(fullURL, "://") {
		return 0, fmt.Errorf("请先填写云端同步地址（Cloudflare Worker 完整域名）")
	}
	attempt := func(client *http.Client) (int, []byte, error) {
		var bodyReader io.Reader
		if reqBody != nil {
			bodyReader = bytes.NewReader(reqBody)
		}
		req, err := http.NewRequestWithContext(ctx, method, fullURL, bodyReader)
		if err != nil {
			return 0, nil, err
		}
		req.Header.Set("User-Agent", "s8-panel/2.0")
		if username != "" && authHash != "" {
			req.Header.Set("X-Sync-User", username)
			req.Header.Set("X-Sync-Auth", authHash)
		}
		if reqBody != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		resp, err := client.Do(req)
		if err != nil {
			return 0, nil, err
		}
		defer resp.Body.Close()
		b, err := io.ReadAll(io.LimitReader(resp.Body, 4*1024*1024))
		return resp.StatusCode, b, err
	}

	status, respBytes, err := attempt(e.directClient())
	if err != nil {
		if fb := e.fallbackProxyClient(); fb != nil {
			status, respBytes, err = attempt(fb)
		}
	}
	if err != nil {
		return 0, fmt.Errorf("连接云端失败: %w", err)
	}
	if out != nil && len(respBytes) > 0 {
		_ = json.Unmarshal(respBytes, out)
	}
	if status < 200 || status >= 300 {
		var errObj struct {
			Error string `json:"error"`
		}
		_ = json.Unmarshal(respBytes, &errObj)
		if errObj.Error != "" {
			return status, fmt.Errorf("云端返回 HTTP %d: %s", status, errObj.Error)
		}
		return status, fmt.Errorf("云端返回 HTTP %d", status)
	}
	return status, nil
}

func (e *Engine) TestConnection(ctx context.Context, overrideEndpoint string) (map[string]any, error) {
	e.mu.Lock()
	s := e.settings
	e.mu.Unlock()

	ep := s.Endpoint
	if strings.TrimSpace(overrideEndpoint) != "" {
		var err error
		ep, err = NormalizeEndpoint(overrideEndpoint)
		if err != nil {
			return nil, err
		}
	}

	start := time.Now()
	var health map[string]any
	if _, err := e.doCloudJSON(ctx, http.MethodGet, ep+"/health", "", "", nil, &health); err != nil {
		return nil, err
	}
	authOK := false
	profileCount := 0
	if s.Username != "" && s.AuthHash != "" {
		var profResp struct {
			OK       bool          `json:"ok"`
			Profiles []ProfileInfo `json:"profiles"`
		}
		if _, err := e.doCloudJSON(ctx, http.MethodGet, ep+"/profiles", s.Username, s.AuthHash, nil, &profResp); err != nil {
			return nil, fmt.Errorf("云端地址连通正常，但当前账号认证失败: %w", err)
		}
		authOK = true
		profileCount = len(profResp.Profiles)
	}
	return map[string]any{
		"ok":            true,
		"endpoint":      ep,
		"latency_ms":    time.Since(start).Milliseconds(),
		"auth_ok":       authOK,
		"username":      s.Username,
		"profile_count": profileCount,
		"health":        health,
	}, nil
}

func (e *Engine) ListProfiles(ctx context.Context) ([]ProfileInfo, error) {
	e.mu.Lock()
	s := e.settings
	e.mu.Unlock()
	if s.Endpoint == "" || s.Username == "" || s.AuthHash == "" {
		return nil, fmt.Errorf("请先登录云端账号")
	}
	var resp struct {
		OK       bool          `json:"ok"`
		IsAdmin  bool          `json:"is_admin"`
		Profiles []ProfileInfo `json:"profiles"`
	}
	if _, err := e.doCloudJSON(ctx, http.MethodGet, s.Endpoint+"/profiles", s.Username, s.AuthHash, nil, &resp); err != nil {
		return nil, err
	}
	e.mu.Lock()
	if e.settings.Username == s.Username && e.settings.IsAdmin != resp.IsAdmin {
		e.settings.IsAdmin = resp.IsAdmin
		_ = e.saveSettingsUnlocked()
	}
	e.mu.Unlock()
	if resp.Profiles == nil {
		resp.Profiles = []ProfileInfo{}
	}
	return resp.Profiles, nil
}

func (e *Engine) ListInvites(ctx context.Context) ([]InviteInfo, error) {
	e.mu.Lock()
	s := e.settings
	e.mu.Unlock()
	if s.Endpoint == "" || s.Username == "" || s.AuthHash == "" {
		return nil, fmt.Errorf("请先登录云端账号")
	}
	var resp struct {
		OK      bool         `json:"ok"`
		Invites []InviteInfo `json:"invites"`
	}
	if _, err := e.doCloudJSON(ctx, http.MethodGet, s.Endpoint+"/admin/invites", s.Username, s.AuthHash, nil, &resp); err != nil {
		return nil, err
	}
	if resp.Invites == nil {
		resp.Invites = []InviteInfo{}
	}
	return resp.Invites, nil
}

func (e *Engine) CreateInvite(ctx context.Context, req CreateInviteReq) (*InviteInfo, error) {
	e.mu.Lock()
	s := e.settings
	e.mu.Unlock()
	if s.Endpoint == "" || s.Username == "" || s.AuthHash == "" {
		return nil, fmt.Errorf("请先登录云端账号")
	}
	body, _ := json.Marshal(req)
	var resp struct {
		OK     bool       `json:"ok"`
		Invite InviteInfo `json:"invite"`
	}
	if _, err := e.doCloudJSON(ctx, http.MethodPost, s.Endpoint+"/admin/invites", s.Username, s.AuthHash, body, &resp); err != nil {
		return nil, err
	}
	return &resp.Invite, nil
}

func (e *Engine) ToggleInvite(ctx context.Context, code string, enabled bool) (*InviteInfo, error) {
	e.mu.Lock()
	s := e.settings
	e.mu.Unlock()
	if s.Endpoint == "" || s.Username == "" || s.AuthHash == "" {
		return nil, fmt.Errorf("请先登录云端账号")
	}
	code = strings.TrimSpace(code)
	if code == "" {
		return nil, fmt.Errorf("缺少邀请码")
	}
	body, _ := json.Marshal(map[string]any{"enabled": enabled})
	var resp struct {
		OK     bool       `json:"ok"`
		Invite InviteInfo `json:"invite"`
	}
	u := fmt.Sprintf("%s/admin/invites/%s", s.Endpoint, url.PathEscape(code))
	if _, err := e.doCloudJSON(ctx, http.MethodPatch, u, s.Username, s.AuthHash, body, &resp); err != nil {
		return nil, err
	}
	return &resp.Invite, nil
}

func (e *Engine) DeleteInvite(ctx context.Context, code string) error {
	e.mu.Lock()
	s := e.settings
	e.mu.Unlock()
	if s.Endpoint == "" || s.Username == "" || s.AuthHash == "" {
		return fmt.Errorf("请先登录云端账号")
	}
	code = strings.TrimSpace(code)
	if code == "" {
		return fmt.Errorf("缺少邀请码")
	}
	u := fmt.Sprintf("%s/admin/invites/%s", s.Endpoint, url.PathEscape(code))
	_, err := e.doCloudJSON(ctx, http.MethodDelete, u, s.Username, s.AuthHash, nil, nil)
	return err
}

func (e *Engine) ListAdminUsers(ctx context.Context) ([]AdminUserInfo, error) {
	e.mu.Lock()
	s := e.settings
	e.mu.Unlock()
	if s.Endpoint == "" || s.Username == "" || s.AuthHash == "" {
		return nil, fmt.Errorf("请先登录云端账号")
	}
	var resp struct {
		OK    bool            `json:"ok"`
		Users []AdminUserInfo `json:"users"`
	}
	if _, err := e.doCloudJSON(ctx, http.MethodGet, s.Endpoint+"/admin/users", s.Username, s.AuthHash, nil, &resp); err != nil {
		return nil, err
	}
	if resp.Users == nil {
		resp.Users = []AdminUserInfo{}
	}
	return resp.Users, nil
}

func (e *Engine) ListSnapshots(ctx context.Context, profile string) (string, []SnapshotMeta, error) {
	e.mu.Lock()
	s := e.settings
	e.mu.Unlock()
	if s.Endpoint == "" || s.Username == "" || s.AuthHash == "" {
		return "", nil, fmt.Errorf("请先登录云端账号")
	}
	targetProfile := s.Profile
	if strings.TrimSpace(profile) != "" {
		var err error
		targetProfile, err = NormalizeProfile(profile)
		if err != nil {
			return "", nil, err
		}
	}
	var resp struct {
		OK        bool           `json:"ok"`
		Profile   string         `json:"profile"`
		Snapshots []SnapshotMeta `json:"snapshots"`
	}
	u := fmt.Sprintf("%s/snapshots?profile=%s", s.Endpoint, url.QueryEscape(targetProfile))
	if _, err := e.doCloudJSON(ctx, http.MethodGet, u, s.Username, s.AuthHash, nil, &resp); err != nil {
		return "", nil, err
	}
	if resp.Snapshots == nil {
		resp.Snapshots = []SnapshotMeta{}
	}
	return targetProfile, resp.Snapshots, nil
}

func (e *Engine) UploadNow(ctx context.Context, note string, auto bool, force bool) (*UploadResult, error) {
	e.mu.Lock()
	s := e.settings
	e.mu.Unlock()

	if s.Endpoint == "" || s.Username == "" || s.Password == "" || s.AuthHash == "" {
		return nil, fmt.Errorf("请先登录云端账号")
	}
	bundle, summary, hash, err := e.Mgr.ExportBundle(PanelVersion)
	if err != nil {
		e.recordSyncError(err)
		return nil, err
	}
	if auto && !force && s.LastSHA256 != "" && s.LastSHA256 == hash {
		return &UploadResult{
			Skipped:  true,
			Reason:   "unchanged_local",
			Username: s.Username,
			Profile:  s.Profile,
			Snapshot: SnapshotMeta{
				ID:       s.LastSnapID,
				Username: s.Username,
				Profile:  s.Profile,
				SHA256:   hash,
				Summary:  summary,
			},
		}, nil
	}

	plain, err := json.Marshal(bundle)
	if err != nil {
		return nil, err
	}
	enc, err := EncryptPayload(plain, EncSecretForAccount(s.Username, s.Password))
	if err != nil {
		e.recordSyncError(err)
		return nil, err
	}

	reqPayload := map[string]any{
		"created_at":     bundle.CreatedAt,
		"note":           strings.TrimSpace(note),
		"auto":           auto,
		"force":          force,
		"sha256":         hash,
		"schema_version": bundle.SchemaVersion,
		"panel_version":  bundle.PanelVersion,
		"summary":        summary,
		"cipher":         enc.Cipher,
		"kdf":            enc.KDF,
		"iterations":     enc.Iterations,
		"salt":           enc.Salt,
		"nonce":          enc.Nonce,
		"ciphertext":     enc.Ciphertext,
	}
	reqBytes, err := json.Marshal(reqPayload)
	if err != nil {
		return nil, err
	}

	var resp UploadResult
	u := fmt.Sprintf("%s/snapshots?profile=%s", s.Endpoint, url.QueryEscape(s.Profile))
	if _, err := e.doCloudJSON(ctx, http.MethodPut, u, s.Username, s.AuthHash, reqBytes, &resp); err != nil {
		e.recordSyncError(err)
		return nil, err
	}

	e.mu.Lock()
	e.settings.LastSyncedAt = time.Now().Format("2006-01-02 15:04:05")
	e.settings.LastSHA256 = hash
	if resp.Snapshot.ID != "" {
		e.settings.LastSnapID = resp.Snapshot.ID
	}
	e.settings.LastError = ""
	if auto {
		e.settings.LastReason = "自动备份"
	} else {
		e.settings.LastReason = "手动备份"
	}
	_ = e.saveSettingsUnlocked()
	e.mu.Unlock()
	return &resp, nil
}

func (e *Engine) RestoreFromCloud(ctx context.Context, profile, snapID, overridePassword string) (*SnapshotMeta, config.BundleSummary, error) {
	e.mu.Lock()
	s := e.settings
	e.mu.Unlock()

	if s.Endpoint == "" || s.Username == "" || s.AuthHash == "" {
		return nil, config.BundleSummary{}, fmt.Errorf("请先登录云端账号")
	}
	password := s.Password
	if strings.TrimSpace(overridePassword) != "" {
		password = strings.TrimSpace(overridePassword)
	}
	if password == "" {
		return nil, config.BundleSummary{}, fmt.Errorf("缺少账号密码，请重新登录")
	}
	targetProfile := s.Profile
	if strings.TrimSpace(profile) != "" {
		var err error
		targetProfile, err = NormalizeProfile(profile)
		if err != nil {
			return nil, config.BundleSummary{}, err
		}
	}
	if strings.TrimSpace(snapID) == "" {
		snapID = "latest"
	}

	var resp struct {
		OK       bool           `json:"ok"`
		Profile  string         `json:"profile"`
		Snapshot SnapshotRecord `json:"snapshot"`
	}
	u := fmt.Sprintf("%s/snapshots/%s?profile=%s", s.Endpoint, url.PathEscape(snapID), url.QueryEscape(targetProfile))
	if _, err := e.doCloudJSON(ctx, http.MethodGet, u, s.Username, s.AuthHash, nil, &resp); err != nil {
		return nil, config.BundleSummary{}, err
	}

	plain, err := DecryptPayload(resp.Snapshot.EncryptedFields, EncSecretForAccount(s.Username, password))
	if err != nil {
		return nil, config.BundleSummary{}, err
	}
	var bundle config.Bundle
	if err := json.Unmarshal(plain, &bundle); err != nil {
		return nil, config.BundleSummary{}, fmt.Errorf("解析解密后的配置包失败: %w", err)
	}
	gotHash, err := config.ComputeBundleHash(&bundle)
	if err != nil {
		return nil, config.BundleSummary{}, err
	}
	if resp.Snapshot.SHA256 != "" && !strings.EqualFold(gotHash, resp.Snapshot.SHA256) {
		return nil, config.BundleSummary{}, fmt.Errorf("快照 SHA-256 校验不一致，已中止恢复")
	}

	summary, err := e.Mgr.RestoreBundle(&bundle)
	if err != nil {
		return nil, config.BundleSummary{}, err
	}

	e.mu.Lock()
	if targetProfile == e.settings.Profile {
		e.settings.LastSHA256 = gotHash
		e.settings.LastSnapID = resp.Snapshot.ID
	}
	e.settings.LastSyncedAt = time.Now().Format("2006-01-02 15:04:05")
	e.settings.LastError = ""
	e.settings.LastReason = fmt.Sprintf("从云端恢复 (%s/%s)", targetProfile, resp.Snapshot.ID)
	_ = e.saveSettingsUnlocked()
	e.mu.Unlock()

	meta := resp.Snapshot.SnapshotMeta
	return &meta, summary, nil
}

func (e *Engine) DeleteSnapshot(ctx context.Context, profile, snapID string) error {
	e.mu.Lock()
	s := e.settings
	e.mu.Unlock()
	if s.Endpoint == "" || s.Username == "" || s.AuthHash == "" {
		return fmt.Errorf("请先登录云端账号")
	}
	targetProfile := s.Profile
	if strings.TrimSpace(profile) != "" {
		var err error
		targetProfile, err = NormalizeProfile(profile)
		if err != nil {
			return err
		}
	}
	if strings.TrimSpace(snapID) == "" {
		return fmt.Errorf("缺少快照 ID")
	}
	u := fmt.Sprintf("%s/snapshots/%s?profile=%s", s.Endpoint, url.PathEscape(snapID), url.QueryEscape(targetProfile))
	_, err := e.doCloudJSON(ctx, http.MethodDelete, u, s.Username, s.AuthHash, nil, nil)
	return err
}

func (e *Engine) ExportLocalSnapshot(encrypted bool, note string) ([]byte, string, error) {
	e.mu.Lock()
	s := e.settings
	e.mu.Unlock()

	bundle, summary, hash, err := e.Mgr.ExportBundle(PanelVersion)
	if err != nil {
		return nil, "", err
	}
	ts := time.Now().Format("20060102-150405")
	if !encrypted {
		raw, err := json.MarshalIndent(bundle, "", "  ")
		if err != nil {
			return nil, "", err
		}
		return append(raw, '\n'), fmt.Sprintf("s8-backup-%s-%s.json", s.Profile, ts), nil
	}
	if s.Username == "" || s.Password == "" {
		return nil, "", fmt.Errorf("导出加密备份前请先登录云端账号（使用账号密码加密）")
	}
	plain, err := json.Marshal(bundle)
	if err != nil {
		return nil, "", err
	}
	enc, err := EncryptPayload(plain, EncSecretForAccount(s.Username, s.Password))
	if err != nil {
		return nil, "", err
	}
	rec := SnapshotRecord{
		SnapshotMeta: SnapshotMeta{
			ID:            "local-" + ts,
			Username:      s.Username,
			Profile:       s.Profile,
			CreatedAt:     bundle.CreatedAt,
			Note:          strings.TrimSpace(note),
			SHA256:        hash,
			SchemaVersion: bundle.SchemaVersion,
			PanelVersion:  bundle.PanelVersion,
			Summary:       summary,
		},
		EncryptedFields: enc,
	}
	raw, err := json.MarshalIndent(rec, "", "  ")
	if err != nil {
		return nil, "", err
	}
	return append(raw, '\n'), fmt.Sprintf("s8-backup-%s-%s.enc.json", s.Profile, ts), nil
}

func (e *Engine) ImportLocalSnapshot(raw []byte, overridePassword string) (config.BundleSummary, error) {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 {
		return config.BundleSummary{}, fmt.Errorf("上传的备份文件为空")
	}
	var probe struct {
		Ciphertext    string         `json:"ciphertext"`
		GatewayConfig map[string]any `json:"gateway_config"`
	}
	if err := json.Unmarshal(raw, &probe); err != nil {
		return config.BundleSummary{}, fmt.Errorf("备份文件不是合法 JSON: %w", err)
	}

	var bundle config.Bundle
	if probe.Ciphertext != "" {
		var rec SnapshotRecord
		if err := json.Unmarshal(raw, &rec); err != nil {
			return config.BundleSummary{}, fmt.Errorf("解析加密备份失败: %w", err)
		}
		e.mu.Lock()
		user := e.settings.Username
		pass := e.settings.Password
		e.mu.Unlock()
		if rec.Username != "" {
			user = rec.Username
		}
		if strings.TrimSpace(overridePassword) != "" {
			pass = strings.TrimSpace(overridePassword)
		}
		if pass == "" {
			return config.BundleSummary{}, fmt.Errorf("请先登录账号或输入解密密码")
		}
		// Try account-scoped key first; fall back to raw password for v1 compatibility.
		plain, err := DecryptPayload(rec.EncryptedFields, EncSecretForAccount(user, pass))
		if err != nil {
			plain, err = DecryptPayload(rec.EncryptedFields, pass)
		}
		if err != nil {
			return config.BundleSummary{}, err
		}
		if err := json.Unmarshal(plain, &bundle); err != nil {
			return config.BundleSummary{}, fmt.Errorf("解析解密后的备份包失败: %w", err)
		}
		if rec.SHA256 != "" {
			gotHash, err := config.ComputeBundleHash(&bundle)
			if err != nil {
				return config.BundleSummary{}, err
			}
			if !strings.EqualFold(gotHash, rec.SHA256) {
				return config.BundleSummary{}, fmt.Errorf("加密备份 SHA-256 校验失败")
			}
		}
	} else if len(probe.GatewayConfig) > 0 {
		if err := json.Unmarshal(raw, &bundle); err != nil {
			return config.BundleSummary{}, fmt.Errorf("解析明文备份包失败: %w", err)
		}
	} else {
		return config.BundleSummary{}, fmt.Errorf("无法识别的备份文件格式（缺少 ciphertext 或 gateway_config）")
	}

	summary, err := e.Mgr.RestoreBundle(&bundle)
	if err != nil {
		return config.BundleSummary{}, err
	}
	e.mu.Lock()
	e.settings.LastSyncedAt = time.Now().Format("2006-01-02 15:04:05")
	e.settings.LastError = ""
	e.settings.LastReason = "本地文件导入恢复"
	_ = e.saveSettingsUnlocked()
	e.mu.Unlock()
	return summary, nil
}

func (e *Engine) recordSyncError(err error) {
	if err == nil {
		return
	}
	e.mu.Lock()
	e.settings.LastError = err.Error()
	_ = e.saveSettingsUnlocked()
	e.mu.Unlock()
}

// NotifyChange schedules a debounced auto-sync upload if AutoSync is enabled and logged in.
func (e *Engine) NotifyChange(reason string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	s := e.settings
	if !s.AutoSync || s.Endpoint == "" || s.Username == "" || s.Password == "" || s.AuthHash == "" {
		return
	}
	e.pendingReason = reason
	if e.debounceTimer != nil {
		e.debounceTimer.Stop()
	}
	delay := time.Duration(s.DebounceSec) * time.Second
	if delay < 5*time.Second {
		delay = DefaultDebounceSec * time.Second
	}
	e.debounceTimer = time.AfterFunc(delay, func() {
		e.mu.Lock()
		r := e.pendingReason
		e.mu.Unlock()
		ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
		defer cancel()
		note := "自动备份"
		if r != "" {
			note = "自动备份 (" + r + ")"
		}
		if res, err := e.UploadNow(ctx, note, true, false); err != nil {
			log.Printf("[s8-sync] auto-sync failed: %v", err)
		} else if !res.Skipped {
			log.Printf("[s8-sync] auto-sync uploaded snapshot %s (%s/%s)", res.Snapshot.ID, res.Username, res.Profile)
		}
	})
}
