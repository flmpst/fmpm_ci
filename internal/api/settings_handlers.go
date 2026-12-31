package api

import (
	"net/http"
	"path/filepath"
	"strings"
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
		"repo_publish_dir":      s.repoPublishDir(),
		"repo_index_command":    s.repoIndexCommand(),
		"repo_public_url":       s.repoPublicURL(),
	})
}

type settingsRequest struct {
	BuiltinLoginEnabled *bool   `json:"builtin_login_enabled"`
	RepoPublishDir      *string `json:"repo_publish_dir"`
	RepoIndexCommand    *string `json:"repo_index_command"`
	RepoPublicURL       *string `json:"repo_public_url"`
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
	if req.RepoPublishDir != nil {
		dir := strings.TrimSpace(*req.RepoPublishDir)
		if dir != "" && (!filepath.IsAbs(dir) || strings.ContainsRune(dir, 0)) {
			writeError(w, http.StatusUnprocessableEntity, "repo_publish_dir must be an absolute path")
			return
		}
		if err := s.store.SetSetting(settingRepoPublishDir, dir); err != nil {
			writeError(w, http.StatusInternalServerError, "save setting: %v", err)
			return
		}
	}
	if req.RepoIndexCommand != nil {
		cmd := strings.TrimSpace(*req.RepoIndexCommand)
		if len(cmd) > 4096 || strings.ContainsRune(cmd, 0) {
			writeError(w, http.StatusUnprocessableEntity, "repo_index_command must be at most 4096 bytes")
			return
		}
		if err := s.store.SetSetting(settingRepoIndexCommand, cmd); err != nil {
			writeError(w, http.StatusInternalServerError, "save setting: %v", err)
			return
		}
	}
	if req.RepoPublicURL != nil {
		val := strings.TrimSpace(*req.RepoPublicURL)
		if val != "" && !strings.HasPrefix(val, "http://") && !strings.HasPrefix(val, "https://") {
			writeError(w, http.StatusUnprocessableEntity, "repo_public_url must start with http:// or https://")
			return
		}
		if strings.ContainsAny(val, "\r\n\t\"\\|&;") {
			writeError(w, http.StatusUnprocessableEntity, "repo_public_url contains invalid characters")
			return
		}
		if err := s.store.SetSetting(settingRepoPublicURL, val); err != nil {
			writeError(w, http.StatusInternalServerError, "save setting: %v", err)
			return
		}
	}
	s.log.Info("settings updated", "by", u.Username)
	writeJSON(w, http.StatusOK, map[string]interface{}{
		"builtin_login_enabled": s.builtinEnabled(),
		"repo_publish_dir":      s.repoPublishDir(),
		"repo_index_command":    s.repoIndexCommand(),
		"repo_public_url":       s.repoPublicURL(),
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
