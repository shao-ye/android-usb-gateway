package server

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"time"

	"s8-panel/internal/updater"
)

func (s *Server) ensureUpdater() *updater.Engine {
	if s.Updater == nil {
		s.Updater = updater.NewEngine(s.Mgr, "dev")
	}
	return s.Updater
}

func (s *Server) handleUpdateCheck(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodPost {
		writeErr(w, 405, "method not allowed")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 25*time.Second)
	defer cancel()
	res, err := s.ensureUpdater().Check(ctx)
	if err != nil {
		writeErr(w, 502, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{
		"ok":     true,
		"update": res,
	})
}

func (s *Server) handleUpdateApply(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, 405, "method not allowed")
		return
	}
	var req struct {
		Mode string `json:"mode"`
	}
	_ = json.NewDecoder(io.LimitReader(r.Body, 4*1024)).Decode(&req)
	if req.Mode == "" {
		req.Mode = "panel"
	}
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Minute)
	defer cancel()
	res, err := s.ensureUpdater().Apply(ctx, req.Mode)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{
		"ok":     true,
		"result": res,
	})
}
