package api

import (
	"context"
	"errors"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"forgeci/internal/authn"
	"forgeci/internal/db"
	"forgeci/internal/rbac"
)

type ctxKey int

const (
	userKey   ctxKey = iota
	runnerKey
)

// currentUser returns the authenticated user from the request context.
func currentUser(r *http.Request) *db.User {
	u, _ := r.Context().Value(userKey).(*db.User)
	return u
}

func currentRunner(r *http.Request) *db.Runner {
	ru, _ := r.Context().Value(runnerKey).(*db.Runner)
	return ru
}

// require enforces a role permission after authentication.
func (s *Server) require(perm rbac.Permission) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			u := currentUser(r)
			if u == nil {
				writeError(w, http.StatusUnauthorized, "authentication required")
				return
			}
			if !rbac.Allow(u.Role, perm) {
				writeError(w, http.StatusForbidden, "permission %s required (role %s)", perm, u.Role)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

// writeGated runs next only if role allows perm, else writes an error. It is
// used inside handlers that need finer-grained checks.
func writeGated(w http.ResponseWriter, u *db.User, perm rbac.Permission) bool {
	if u == nil {
		writeError(w, http.StatusUnauthorized, "authentication required")
		return false
	}
	if !rbac.Allow(u.Role, perm) {
		writeError(w, http.StatusForbidden, "permission %s required", perm)
		return false
	}
	return true
}

// webAuth resolves the session cookie into a user. When no users exist, all
// authenticated endpoints answer 428 so the UI can redirect to setup.
func (s *Server) webAuth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n, err := s.store.CountUsers()
		if err != nil {
			writeError(w, http.StatusInternalServerError, "database error")
			return
		}
		if n == 0 {
			writeJSON(w, http.StatusPreconditionRequired, errBody{
				Error: "server setup required", Code: "setup_required",
			})
			return
		}
		u, err := s.sessionUser(r)
		if err != nil {
			writeError(w, http.StatusUnauthorized, "login required")
			return
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), userKey, u)))
	})
}

// sessionUser loads and validates the session cookie.
func (s *Server) sessionUser(r *http.Request) (*db.User, error) {
	c, err := r.Cookie(SessionCookie)
	if err != nil {
		return nil, err
	}
	sess, err := s.store.GetSession(c.Value)
	if err != nil {
		return nil, err
	}
	if !s.now().Before(sess.ExpiresAt) {
		_ = s.store.DeleteSession(sess.ID)
		return nil, errors.New("session expired")
	}
	u, err := s.store.GetUser(sess.UserID)
	if err != nil {
		return nil, err
	}
	if u.Disabled {
		_ = s.store.DeleteSession(sess.ID)
		return nil, errors.New("user disabled")
	}
	return u, nil
}

// runnerAuth authenticates runner API keys (Authorization: Bearer frk_...).
func (s *Server) runnerAuth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := r.Header.Get("Authorization")
		if !strings.HasPrefix(h, "Bearer ") {
			writeError(w, http.StatusUnauthorized, "runner API key required")
			return
		}
		key := strings.TrimPrefix(h, "Bearer ")
		if !strings.HasPrefix(key, "frk_") {
			writeError(w, http.StatusUnauthorized, "invalid runner API key")
			return
		}
		run, err := s.store.GetRunnerByAPIKeyHash(authn.HashToken(key))
		if err != nil {
			writeError(w, http.StatusUnauthorized, "invalid runner API key")
			return
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), runnerKey, run)))
	})
}

// ---------- login rate limiting ----------

type loginLimiter struct {
	mu      sync.Mutex
	max     int
	window  time.Duration
	entries map[string]*limitEntry
	now     func() time.Time
}

type limitEntry struct {
	count int
	reset time.Time
}

func newLoginLimiter(max int, window time.Duration) *loginLimiter {
	return &loginLimiter{max: max, window: window, entries: map[string]*limitEntry{},
		now: func() time.Time { return time.Now() }}
}

func clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

func (l *loginLimiter) blocked(key string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	e := l.entries[key]
	if e == nil {
		return false
	}
	if l.now().After(e.reset) {
		delete(l.entries, key)
		return false
	}
	return e.count >= l.max
}

func (l *loginLimiter) fail(key string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	e := l.entries[key]
	if e == nil || l.now().After(e.reset) {
		l.entries[key] = &limitEntry{count: 1, reset: l.now().Add(l.window)}
		return
	}
	e.count++
}

func (l *loginLimiter) success(key string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.entries, key)
}