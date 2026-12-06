package server

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"time"

	"s8-panel/internal/syncer"
)

func (s *Server) ensureSyncer() *syncer.Engine {
	if s.Syncer == nil {
		s.Syncer = syncer.NewEngine(s.Mgr, "")
	}
	return s.Syncer
}

func (s *Server) handleSyncSettings(w http.ResponseWriter, r *http.Request) {
	eng := s.ensureSyncer()
	switch r.Method {
	case http.MethodGet:
		writeJSON(w, 200, map[string]any{
			"ok":       true,
			"settings": eng.GetView(),
		})
	case http.MethodPost:
		var req syncer.SettingsUpdate
		if err := json.NewDecoder(io.LimitReader(r.Body, 32*1024)).Decode(&req); err != nil {
			writeErr(w, 400, err.Error())
			return
		}
		view, err := eng.UpdateSettings(req)
		if err != nil {
			writeErr(w, 400, err.Error())
			return
		}
		writeJSON(w, 200, map[string]any{
			"ok":       true,
			"settings": view,
		})
	default:
		writeErr(w, 405, "method not allowed")
	}
}

func (s *Server) handleSyncRegister(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, 405, "method not allowed")
		return
	}
	var req struct {
		Endpoint   string `json:"endpoint"`
		Username   string `json:"username"`
		Password   string `json:"password"`
		InviteCode string `json:"invite_code"`
		Profile    string `json:"profile"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 16*1024)).Decode(&req); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	view, err := s.ensureSyncer().Register(ctx, req.Endpoint, req.Username, req.Password, req.InviteCode, req.Profile)
	if err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{
		"ok":       true,
		"settings": view,
	})
}

func (s *Server) handleSyncLogin(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, 405, "method not allowed")
		return
	}
	var req struct {
		Endpoint string `json:"endpoint"`
		Username string `json:"username"`
		Password string `json:"password"`
		Profile  string `json:"profile"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 16*1024)).Decode(&req); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	view, profiles, err := s.ensureSyncer().Login(ctx, req.Endpoint, req.Username, req.Password, req.Profile)
	if err != nil {
		writeErr(w, 401, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{
		"ok":       true,
		"settings": view,
		"profiles": profiles,
	})
}

func (s *Server) handleSyncLogout(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, 405, "method not allowed")
		return
	}
	view := s.ensureSyncer().Logout()
	writeJSON(w, 200, map[string]any{
		"ok":       true,
		"settings": view,
	})
}

func (s *Server) handleSyncChangePassword(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, 405, "method not allowed")
		return
	}
	var req struct {
		OldPassword string `json:"old_password"`
		NewPassword string `json:"new_password"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 16*1024)).Decode(&req); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	view, upRes, err := s.ensureSyncer().ChangePassword(ctx, req.OldPassword, req.NewPassword)
	if err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{
		"ok":       true,
		"settings": view,
		"result":   upRes,
	})
}

func (s *Server) handleSyncTest(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, 405, "method not allowed")
		return
	}
	var req struct {
		Endpoint string `json:"endpoint"`
	}
	_ = json.NewDecoder(io.LimitReader(r.Body, 16*1024)).Decode(&req)
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	res, err := s.ensureSyncer().TestConnection(ctx, req.Endpoint)
	if err != nil {
		writeErr(w, 502, err.Error())
		return
	}
	writeJSON(w, 200, res)
}

func (s *Server) handleSyncProfiles(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeErr(w, 405, "method not allowed")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	list, err := s.ensureSyncer().ListProfiles(ctx)
	if err != nil {
		writeErr(w, 502, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{
		"ok":       true,
		"profiles": list,
	})
}

func (s *Server) handleSyncSnapshots(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeErr(w, 405, "method not allowed")
		return
	}
	profile := strings.TrimSpace(r.URL.Query().Get("profile"))
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	resolvedProfile, list, err := s.ensureSyncer().ListSnapshots(ctx, profile)
	if err != nil {
		writeErr(w, 502, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{
		"ok":        true,
		"profile":   resolvedProfile,
		"snapshots": list,
	})
}

func (s *Server) handleSyncUpload(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, 405, "method not allowed")
		return
	}
	var req struct {
		Note  string `json:"note"`
		Force bool   `json:"force"`
	}
	_ = json.NewDecoder(io.LimitReader(r.Body, 16*1024)).Decode(&req)
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	res, err := s.ensureSyncer().UploadNow(ctx, req.Note, false, req.Force)
	if err != nil {
		writeErr(w, 502, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{
		"ok":       true,
		"result":   res,
		"settings": s.ensureSyncer().GetView(),
	})
}

func (s *Server) handleSyncRestore(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, 405, "method not allowed")
		return
	}
	var req struct {
		Profile  string `json:"profile"`
		ID       string `json:"id"`
		Password string `json:"password"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 16*1024)).Decode(&req); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	meta, summary, err := s.ensureSyncer().RestoreFromCloud(ctx, req.Profile, req.ID, req.Password)
	if err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{
		"ok":       true,
		"snapshot": meta,
		"summary":  summary,
		"settings": s.ensureSyncer().GetView(),
	})
}

func (s *Server) handleSyncDelete(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, 405, "method not allowed")
		return
	}
	var req struct {
		Profile string `json:"profile"`
		ID      string `json:"id"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 8192)).Decode(&req); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	if err := s.ensureSyncer().DeleteSnapshot(ctx, req.Profile, req.ID); err != nil {
		writeErr(w, 502, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

func (s *Server) handleSyncExport(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeErr(w, 405, "method not allowed")
		return
	}
	encrypted := r.URL.Query().Get("encrypted") != "0"
	note := strings.TrimSpace(r.URL.Query().Get("note"))
	raw, filename, err := s.ensureSyncer().ExportLocalSnapshot(encrypted, note)
	if err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="`+filename+`"`)
	w.WriteHeader(200)
	_, _ = w.Write(raw)
}

func (s *Server) handleSyncImport(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, 405, "method not allowed")
		return
	}
	var req struct {
		Content  string `json:"content"`
		Password string `json:"password"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 4*1024*1024)).Decode(&req); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	summary, err := s.ensureSyncer().ImportLocalSnapshot([]byte(req.Content), req.Password)
	if err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{
		"ok":       true,
		"summary":  summary,
		"settings": s.ensureSyncer().GetView(),
	})
}

func (s *Server) handleSyncAdminInvites(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	switch r.Method {
	case http.MethodGet:
		list, err := s.ensureSyncer().ListInvites(ctx)
		if err != nil {
			writeErr(w, 403, err.Error())
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true, "invites": list})
	case http.MethodPost:
		var req syncer.CreateInviteReq
		if err := json.NewDecoder(io.LimitReader(r.Body, 8192)).Decode(&req); err != nil {
			writeErr(w, 400, err.Error())
			return
		}
		inv, err := s.ensureSyncer().CreateInvite(ctx, req)
		if err != nil {
			writeErr(w, 400, err.Error())
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true, "invite": inv})
	default:
		writeErr(w, 405, "method not allowed")
	}
}

func (s *Server) handleSyncAdminInviteToggle(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, 405, "method not allowed")
		return
	}
	var req struct {
		Code    string `json:"code"`
		Enabled bool   `json:"enabled"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&req); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	inv, err := s.ensureSyncer().ToggleInvite(ctx, req.Code, req.Enabled)
	if err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true, "invite": inv})
}

func (s *Server) handleSyncAdminInviteDelete(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, 405, "method not allowed")
		return
	}
	var req struct {
		Code string `json:"code"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&req); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	if err := s.ensureSyncer().DeleteInvite(ctx, req.Code); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

func (s *Server) handleSyncAdminUsers(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeErr(w, 405, "method not allowed")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	users, err := s.ensureSyncer().ListAdminUsers(ctx)
	if err != nil {
		writeErr(w, 403, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true, "users": users})
}
