package api

import (
	"net/http"
	"time"

	"forgeci/internal/db"
	"forgeci/internal/rbac"
)

func (s *Server) handleGetSettings(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]interface{}{
		"builtin_login_enabled": s.builtinEnabled(),
		"oidc_enabled":          s.oidc != nil,
		"retention_days":        s.cfg.Artifacts.RetentionDays,
		"version":               Version,
		"lease_seconds":         s.cfg.Scheduler.LeaseSeconds,
		"heartbeat_seconds":     s.cfg.Scheduler.HeartbeatSeconds,
	})
}

type settingsRequest struct {
	BuiltinLoginEnabled *bool `json:"builtin_login_enabled"`
}

func (s *Server) handleUpdateSettings(w http.ResponseWriter, r *http.Request) {
	u := currentUser(r)
	if !writeGated(w, u, rbac.PermSettingsManage) {
		return
	}
	var req settingsRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	if req.BuiltinLoginEnabled != nil {
		if !*req.BuiltinLoginEnabled {
			if s.oidc == nil {
				writeError(w, http.StatusConflict,
					"cannot disable built-in login while OIDC is not configured; you would lock yourself out")
				return
			}
			if u.AuthProvider == db.AuthProviderBuiltin {
				writeError(w, http.StatusConflict,
					"switch to an OIDC account before disabling built-in login")
				return
			}
		}
		v := "false"
		if *req.BuiltinLoginEnabled {
			v = "true"
		}
		if err := s.store.SetSetting("builtin_login_enabled", v); err != nil {
			writeError(w, http.StatusInternalServerError, "save setting: %v", err)
			return
		}
	}
	s.log.Info("settings updated", "by", u.Username)
	writeJSON(w, http.StatusOK, map[string]interface{}{
		"builtin_login_enabled": s.builtinEnabled(),
	})
}

func (s *Server) handleGetStorage(w http.ResponseWriter, r *http.Request) {
	caps := s.artifacts.Capabilities()
	writeJSON(w, http.StatusOK, map[string]interface{}{
		"provider":       s.artifacts.Name(),
		"read":           caps.Read,
		"write":          caps.Write,
		"retention_days": s.cfg.Artifacts.RetentionDays,
		"attachment_dir": s.attachDir,
	})
}

func (s *Server) handleStorageCleanup(w http.ResponseWriter, r *http.Request) {
	u := currentUser(r)
	if !writeGated(w, u, rbac.PermStorageManage) {
		return
	}
	days := s.cfg.Artifacts.RetentionDays
	if days <= 0 {
		writeJSON(w, http.StatusOK, map[string]interface{}{"deleted": 0, "note": "retention disabled"})
		return
	}
	cutoff := s.now().AddDate(0, 0, -days)
	keys, err := s.store.DeleteExpiredArtifacts(cutoff)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "cleanup artifacts: %v", err)
		return
	}
	deleted := 0
	for _, k := range keys {
		if err := s.artifacts.Delete(r.Context(), k); err != nil {
			s.log.Warn("artifact blob delete failed", "key", k, "err", err)
			continue
		}
		deleted++
	}
	s.log.Info("storage cleanup", "expired_rows", len(keys), "deleted_blobs", deleted)
	writeJSON(w, http.StatusOK, map[string]interface{}{
		"deleted": deleted, "cutoff": cutoff.Format(time.RFC3339),
	})
}
