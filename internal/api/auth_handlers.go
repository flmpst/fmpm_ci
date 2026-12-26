package api

import (
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"forgeci/internal/authn"
	"forgeci/internal/db"
	"forgeci/internal/rbac"
)

var usernameRe = regexp.MustCompile(`^[A-Za-z0-9._-]{3,64}$`)

func (s *Server) setSessionCookie(w http.ResponseWriter, token string, expires time.Time) {
	http.SetCookie(w, &http.Cookie{
		Name:     SessionCookie,
		Value:    token,
		Path:     "/",
		HttpOnly: true,
		Secure:   s.secure,
		SameSite: http.SameSiteLaxMode,
		Expires:  expires,
		MaxAge:   int(time.Until(expires).Seconds()),
	})
}

func (s *Server) clearSessionCookie(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{
		Name:     SessionCookie,
		Value:    "",
		Path:     "/",
		HttpOnly: true,
		Secure:   s.secure,
		SameSite: http.SameSiteLaxMode,
		MaxAge:   -1,
	})
}

func (s *Server) builtinEnabled() bool {
	v, err := s.store.GetSetting("builtin_login_enabled")
	if err != nil {
		return true
	}
	return v != "false"
}

func (s *Server) handleSetupStatus(w http.ResponseWriter, r *http.Request) {
	n, err := s.store.CountUsers()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "database error")
		return
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{
		"initialized":     n > 0,
		"builtin_enabled": s.builtinEnabled(),
		"oidc_enabled":    s.oidc != nil,
	})
}

type setupRequest struct {
	Username string `json:"username"`
	Password string `json:"password"`
}

func (s *Server) handleSetup(w http.ResponseWriter, r *http.Request) {
	s.setupMu.Lock()
	defer s.setupMu.Unlock()
	n, err := s.store.CountUsers()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "database error")
		return
	}
	if n > 0 {
		writeError(w, http.StatusConflict, "server already initialized")
		return
	}
	var req setupRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	if !usernameRe.MatchString(req.Username) {
		writeError(w, http.StatusUnprocessableEntity, "username must be 3-64 chars of letters, digits, . _ -")
		return
	}
	if err := authn.ValidatePassword(req.Password); err != nil {
		writeError(w, http.StatusUnprocessableEntity, "%v", err)
		return
	}
	hash, err := authn.HashPassword(req.Password)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "hash password: %v", err)
		return
	}
	u, err := s.store.CreateUser(req.Username, hash, db.RoleAdmin, db.AuthProviderBuiltin, "")
	if err != nil {
		writeError(w, http.StatusConflict, "could not create admin user (username taken?)")
		return
	}
	_ = s.store.SetSetting("admin_initialized", "true")
	token, err := s.createSession(u)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "create session: %v", err)
		return
	}
	s.log.Info("initial admin created", "username", u.Username)
	writeJSON(w, http.StatusCreated, map[string]interface{}{"user": u, "token": token})
}

func (s *Server) createSession(u *db.User) (string, error) {
	token := authn.SessionToken()
	if err := s.store.CreateSession(token, u.ID, s.now().Add(SessionTTL)); err != nil {
		return "", err
	}
	return token, nil
}

func (s *Server) handleAuthConfig(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]interface{}{
		"builtin_enabled": s.builtinEnabled(),
		"oidc_enabled":    s.oidc != nil,
		"oidc_login_url":  "/api/v1/auth/oidc/login",
	})
}

type loginRequest struct {
	Username string `json:"username"`
	Password string `json:"password"`
}

func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	ip := clientIP(r)
	if s.login.blocked(ip) {
		writeError(w, http.StatusTooManyRequests, "too many failed login attempts; try again later")
		return
	}
	if !s.builtinEnabled() {
		writeError(w, http.StatusForbidden, "built-in login is disabled")
		return
	}
	var req loginRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	u, err := s.store.GetUserByUsername(req.Username)
	if err != nil || u.AuthProvider != db.AuthProviderBuiltin || u.Disabled {
		s.login.fail(ip)
		writeError(w, http.StatusUnauthorized, "invalid username or password")
		return
	}
	if err := authn.VerifyPassword(req.Password, u.PasswordHash); err != nil {
		s.login.fail(ip)
		writeError(w, http.StatusUnauthorized, "invalid username or password")
		return
	}
	s.login.success(ip)
	token, err := s.createSession(u)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "create session: %v", err)
		return
	}
	s.setSessionCookie(w, token, s.now().Add(SessionTTL))
	writeJSON(w, http.StatusOK, map[string]interface{}{"user": u})
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	if c, err := r.Cookie(SessionCookie); err == nil {
		_ = s.store.DeleteSession(c.Value)
	}
	s.clearSessionCookie(w)
	writeJSON(w, http.StatusOK, map[string]string{"status": "logged out"})
}

func (s *Server) handleMe(w http.ResponseWriter, r *http.Request) {
	u := currentUser(r)
	writeJSON(w, http.StatusOK, map[string]interface{}{"user": u})
}

type changePasswordRequest struct {
	OldPassword string `json:"old_password"`
	NewPassword string `json:"new_password"`
}

func (s *Server) handleChangePassword(w http.ResponseWriter, r *http.Request) {
	u := currentUser(r)
	var req changePasswordRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	if u.AuthProvider != db.AuthProviderBuiltin {
		writeError(w, http.StatusBadRequest, "password login is not available for OIDC accounts")
		return
	}
	if err := authn.VerifyPassword(req.OldPassword, u.PasswordHash); err != nil {
		writeError(w, http.StatusForbidden, "current password is incorrect")
		return
	}
	hash, err := authn.HashPassword(req.NewPassword)
	if err != nil {
		writeError(w, http.StatusUnprocessableEntity, "%v", err)
		return
	}
	if err := s.store.UpdateUserPassword(u.ID, hash); err != nil {
		writeError(w, http.StatusInternalServerError, "update password failed")
		return
	}
	// Invalidate all sessions except the current one.
	current := ""
	if c, err := r.Cookie(SessionCookie); err == nil {
		current = c.Value
	}
	sessions, _ := s.store.ListSessionsByUser(u.ID)
	for _, sess := range sessions {
		if sess.ID != current {
			_ = s.store.DeleteSession(sess.ID)
		}
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "password changed"})
}

func (s *Server) handleListSessions(w http.ResponseWriter, r *http.Request) {
	u := currentUser(r)
	sessions, err := s.store.ListSessionsByUser(u.ID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "list sessions: %v", err)
		return
	}
	current := ""
	if c, err := r.Cookie(SessionCookie); err == nil {
		current = c.Value
	}
	type sessionView struct {
		ID        string    `json:"id"`
		CreatedAt time.Time `json:"created_at"`
		ExpiresAt time.Time `json:"expires_at"`
		Current   bool      `json:"current"`
	}
	out := make([]sessionView, 0, len(sessions))
	for _, sess := range sessions {
		out = append(out, sessionView{
			ID: sess.ID, CreatedAt: sess.CreatedAt, ExpiresAt: sess.ExpiresAt,
			Current: sess.ID == current,
		})
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{"sessions": out})
}

func (s *Server) handleDeleteSession(w http.ResponseWriter, r *http.Request) {
	u := currentUser(r)
	id := chiURLParam(r, "id")
	sess, err := s.store.GetSession(id)
	if err != nil || sess.UserID != u.ID {
		writeError(w, http.StatusNotFound, "session not found")
		return
	}
	if err := s.store.DeleteSession(id); err != nil {
		writeError(w, http.StatusInternalServerError, "delete session: %v", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "deleted"})
}

// ---------- users (admin) ----------

func (s *Server) handleListUsers(w http.ResponseWriter, r *http.Request) {
	if !writeGated(w, currentUser(r), rbac.PermUserManage) {
		return
	}
	users, err := s.store.ListUsers()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "list users: %v", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{"users": users})
}

type createUserRequest struct {
	Username string `json:"username"`
	Password string `json:"password"`
	Role     string `json:"role"`
}

func (s *Server) handleCreateUser(w http.ResponseWriter, r *http.Request) {
	if !writeGated(w, currentUser(r), rbac.PermUserManage) {
		return
	}
	var req createUserRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	if !usernameRe.MatchString(req.Username) {
		writeError(w, http.StatusUnprocessableEntity, "invalid username")
		return
	}
	if req.Role == "" {
		req.Role = db.RoleDeveloper
	}
	if !rbac.ValidRole(req.Role) {
		writeError(w, http.StatusUnprocessableEntity, "invalid role")
		return
	}
	hash, err := authn.HashPassword(req.Password)
	if err != nil {
		writeError(w, http.StatusUnprocessableEntity, "%v", err)
		return
	}
	u, err := s.store.CreateUser(req.Username, hash, req.Role, db.AuthProviderBuiltin, "")
	if err != nil {
		writeError(w, http.StatusConflict, "username already exists")
		return
	}
	writeJSON(w, http.StatusCreated, map[string]interface{}{"user": u})
}

type updateUserRequest struct {
	Role     *string `json:"role"`
	Disabled *bool   `json:"disabled"`
}

func (s *Server) handleUpdateUser(w http.ResponseWriter, r *http.Request) {
	actor := currentUser(r)
	if !writeGated(w, actor, rbac.PermUserManage) {
		return
	}
	id := chiURLParam(r, "id")
	target, err := s.store.GetUser(id)
	if err != nil {
		writeError(w, http.StatusNotFound, "user not found")
		return
	}
	var req updateUserRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	if req.Role != nil {
		if !rbac.ValidRole(*req.Role) {
			writeError(w, http.StatusUnprocessableEntity, "invalid role")
			return
		}
		if target.Role == db.RoleAdmin && *req.Role != db.RoleAdmin {
			admins, _ := s.store.CountAdmins()
			if admins <= 1 {
				writeError(w, http.StatusConflict, "cannot demote the last admin")
				return
			}
		}
		if err := s.store.UpdateUserRole(id, *req.Role); err != nil {
			writeError(w, http.StatusInternalServerError, "update role: %v", err)
			return
		}
	}
	if req.Disabled != nil {
		if *req.Disabled && target.ID == actor.ID {
			writeError(w, http.StatusConflict, "cannot disable your own account")
			return
		}
		if *req.Disabled && target.Role == db.RoleAdmin {
			admins, _ := s.store.CountAdmins()
			if admins <= 1 {
				writeError(w, http.StatusConflict, "cannot disable the last admin")
				return
			}
		}
		if err := s.store.SetUserDisabled(id, *req.Disabled); err != nil {
			writeError(w, http.StatusInternalServerError, "update user: %v", err)
			return
		}
		if *req.Disabled {
			// Revoke sessions of a disabled account.
			sessions, _ := s.store.ListSessionsByUser(id)
			for _, sess := range sessions {
				_ = s.store.DeleteSession(sess.ID)
			}
		}
	}
	updated, err := s.store.GetUser(id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "reload user")
		return
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{"user": updated})
}

func (s *Server) handleDeleteUser(w http.ResponseWriter, r *http.Request) {
	actor := currentUser(r)
	if !writeGated(w, actor, rbac.PermUserManage) {
		return
	}
	id := chiURLParam(r, "id")
	if id == actor.ID {
		writeError(w, http.StatusConflict, "cannot delete your own account")
		return
	}
	target, err := s.store.GetUser(id)
	if err != nil {
		writeError(w, http.StatusNotFound, "user not found")
		return
	}
	if target.Role == db.RoleAdmin {
		admins, _ := s.store.CountAdmins()
		if admins <= 1 {
			writeError(w, http.StatusConflict, "cannot delete the last admin")
			return
		}
	}
	sessions, _ := s.store.ListSessionsByUser(id)
	for _, sess := range sessions {
		_ = s.store.DeleteSession(sess.ID)
	}
	if err := s.store.DeleteUser(id); err != nil {
		writeError(w, http.StatusInternalServerError, "delete user: %v", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "deleted"})
}

func chiURLParam(r *http.Request, key string) string {
	return chi.URLParam(r, key)
}

// trimSpaceLower is a tiny helper for case-insensitive comparisons.
func trimSpaceLower(s string) string { return strings.ToLower(strings.TrimSpace(s)) }
