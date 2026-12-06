package syncer

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"s8-panel/internal/config"
)

func TestDualDerivationIsolation(t *testing.T) {
	authHash := DeriveAuthHash("alice", "my-password-123")
	encSecret := EncSecretForAccount("alice", "my-password-123")
	plain := []byte(`{"gateway_config":{"outbounds":[{"tag":"node-1","uuid":"secret-uuid"}]}}`)

	ef, err := EncryptPayload(plain, encSecret)
	if err != nil {
		t.Fatalf("EncryptPayload failed: %v", err)
	}
	if strings.Contains(ef.Ciphertext, "secret-uuid") {
		t.Fatalf("ciphertext leaked plaintext!")
	}
	// Knowing authHash must NOT decrypt ciphertext
	if _, err := DecryptPayload(ef, authHash); err == nil {
		t.Fatalf("authHash must never decrypt encrypted snapshot")
	}
	// Different user with same password must NOT decrypt ciphertext
	if _, err := DecryptPayload(ef, EncSecretForAccount("bob", "my-password-123")); err == nil {
		t.Fatalf("different username with same password must not decrypt")
	}
	got, err := DecryptPayload(ef, encSecret)
	if err != nil || string(got) != string(plain) {
		t.Fatalf("expected clean round-trip decrypt, got err=%v", err)
	}
}

func TestMultiAccountAndMultiDeviceCloudSync(t *testing.T) {
	const inviteCode = "INVITE-TEST-2026"
	users := map[string]string{} // user -> auth_hash
	// user -> profile -> snapshots
	store := map[string]map[string][]SnapshotRecord{}

	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/health" {
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "version": 2, "auth_mode": "account-password"})
			return
		}
		if r.Method == http.MethodPost && r.URL.Path == "/auth/register" {
			var req struct {
				Username   string `json:"username"`
				AuthHash   string `json:"auth_hash"`
				InviteCode string `json:"invite_code"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			if req.InviteCode != inviteCode {
				w.WriteHeader(403)
				_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": "invalid invite code"})
				return
			}
			if _, exists := users[req.Username]; exists {
				w.WriteHeader(409)
				_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": "user exists"})
				return
			}
			users[req.Username] = req.AuthHash
			store[req.Username] = map[string][]SnapshotRecord{}
			w.WriteHeader(201)
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "username": req.Username})
			return
		}
		if r.Method == http.MethodPost && r.URL.Path == "/auth/login" {
			var req struct {
				Username string `json:"username"`
				AuthHash string `json:"auth_hash"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			if users[req.Username] == "" || users[req.Username] != req.AuthHash {
				w.WriteHeader(401)
				_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": "bad credentials"})
				return
			}
			var profs []ProfileInfo
			for p, snaps := range store[req.Username] {
				if len(snaps) > 0 {
					profs = append(profs, ProfileInfo{Profile: p, Count: len(snaps), LatestID: snaps[0].ID, Summary: snaps[0].Summary})
				}
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "username": req.Username, "profiles": profs})
			return
		}

		user := r.Header.Get("X-Sync-User")
		auth := r.Header.Get("X-Sync-Auth")
		if user == "" || users[user] == "" || users[user] != auth {
			w.WriteHeader(401)
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": "unauthorized"})
			return
		}
		if r.Method == http.MethodPost && r.URL.Path == "/auth/change-password" {
			var req struct {
				NewAuthHash string `json:"new_auth_hash"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			users[user] = req.NewAuthHash
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "username": user})
			return
		}

		profile := r.URL.Query().Get("profile")
		if profile == "" {
			profile = "s8-main"
		}
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/profiles":
			var list []ProfileInfo
			for p, snaps := range store[user] {
				if len(snaps) > 0 {
					list = append(list, ProfileInfo{Profile: p, Count: len(snaps), LatestID: snaps[0].ID, Summary: snaps[0].Summary})
				}
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "username": user, "profiles": list})
		case r.Method == http.MethodPut && r.URL.Path == "/snapshots":
			var rec SnapshotRecord
			_ = json.NewDecoder(r.Body).Decode(&rec)
			rec.ID = "20261206-snap-" + string(rune('a'+len(store[user][profile])))
			rec.Username = user
			rec.Profile = profile
			store[user][profile] = append([]SnapshotRecord{rec}, store[user][profile]...)
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "username": user, "profile": profile, "snapshot": rec.SnapshotMeta, "total": len(store[user][profile])})
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/snapshots/"):
			snaps := store[user][profile]
			if len(snaps) == 0 {
				w.WriteHeader(404)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "username": user, "profile": profile, "snapshot": snaps[0]})
		default:
			w.WriteHeader(404)
		}
	}))
	defer ts.Close()

	makeDevice := func(nodeTag, alias string) (*config.Manager, *Engine) {
		dir := t.TempDir()
		cfgPath := filepath.Join(dir, "s8-gateway.json")
		metaPath := filepath.Join(dir, "s8-panel-meta.json")
		syncPath := filepath.Join(dir, "s8-sync.json")
		cfg := `{"inbounds":[],"outbounds":[{"type":"direct","tag":"direct"},{"type":"vless","tag":"` + nodeTag + `","server":"1.2.3.4","server_port":443,"uuid":"11111111-2222-3333-4444-555555555555"}],"route":{"rules":[],"final":"` + nodeTag + `"}}`
		_ = os.WriteFile(cfgPath, []byte(cfg), 0600)
		_ = os.WriteFile(metaPath, []byte(`{"devices":{"192.168.42.252":{"alias":"`+alias+`"}}}`), 0600)
		mgr := &config.Manager{ConfigPath: cfgPath, MetaPath: metaPath}
		eng := NewEngine(mgr, syncPath)
		eng.HTTPClient = ts.Client()
		return mgr, eng
	}

	_, engAlice1 := makeDevice("Alice-JP", "Alice主机")
	// 1. Wrong invite code must be rejected
	if _, err := engAlice1.Register(context.Background(), ts.URL, "alice", "alice-pass-1", "WRONG-CODE", "s8-main"); err == nil {
		t.Fatalf("expected registration to fail with wrong invite code")
	}
	// 2. Valid invite code registers Alice and uploads
	if _, err := engAlice1.Register(context.Background(), ts.URL, "alice", "alice-pass-1", inviteCode, "s8-main"); err != nil {
		t.Fatalf("Register alice failed: %v", err)
	}
	if _, err := engAlice1.UploadNow(context.Background(), "alice init", false, false); err != nil {
		t.Fatalf("UploadNow alice failed: %v", err)
	}

	// 3. Register Bob on separate account; Bob must NOT see Alice's profiles
	_, engBob := makeDevice("Bob-US", "Bob主机")
	if _, err := engBob.Register(context.Background(), ts.URL, "bob", "bob-pass-1", inviteCode, "s8-main"); err != nil {
		t.Fatalf("Register bob failed: %v", err)
	}
	bobProfs, err := engBob.ListProfiles(context.Background())
	if err != nil || len(bobProfs) != 0 {
		t.Fatalf("Bob should see 0 profiles (isolated from Alice), got: %+v, err=%v", bobProfs, err)
	}
	if _, _, err := engBob.RestoreFromCloud(context.Background(), "s8-main", "latest", ""); err == nil {
		t.Fatalf("Bob must not be able to restore Alice's s8-main")
	}

	// 4. Fresh device logs in with ONLY Alice's username + password (no recovery string!) and restores Alice's s8-main
	mgrAlice2, engAlice2 := makeDevice("EmptyNode", "空机")
	_, aliceProfs, err := engAlice2.Login(context.Background(), ts.URL, "alice", "alice-pass-1", "s8-office")
	if err != nil || len(aliceProfs) != 1 || aliceProfs[0].Profile != "s8-main" {
		t.Fatalf("Alice login profiles mismatch: %+v, err=%v", aliceProfs, err)
	}
	if _, _, err := engAlice2.RestoreFromCloud(context.Background(), "s8-main", "latest", ""); err != nil {
		t.Fatalf("Alice restore failed: %v", err)
	}
	if mgrAlice2.LoadMeta().Devices["192.168.42.252"].Alias != "Alice主机" {
		t.Fatalf("restored alias mismatch: %+v", mgrAlice2.LoadMeta().Devices)
	}

	// 5. Alice changes password -> old password fails login, new password logs in & decrypts fresh snapshot!
	if _, _, err := engAlice1.ChangePassword(context.Background(), "alice-pass-1", "alice-new-pass-2"); err != nil {
		t.Fatalf("ChangePassword failed: %v", err)
	}
	if _, _, err := engAlice2.Login(context.Background(), ts.URL, "alice", "alice-pass-1", "s8-office"); err == nil {
		t.Fatalf("old password should fail after ChangePassword")
	}
	if _, _, err := engAlice2.Login(context.Background(), ts.URL, "alice", "alice-new-pass-2", "s8-office"); err != nil {
		t.Fatalf("new password login failed: %v", err)
	}
	if _, _, err := engAlice2.RestoreFromCloud(context.Background(), "s8-main", "latest", ""); err != nil {
		t.Fatalf("restore with new password failed: %v", err)
	}
}
