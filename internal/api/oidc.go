package api

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"golang.org/x/oauth2"

	"forgeci/internal/authn"
	"forgeci/internal/config"
	"forgeci/internal/db"
)

type oidcProvider struct {
	verifier *oidc.IDTokenVerifier
	oauth    *oauth2.Config
	cfg      *config.OIDCConfig

	mu     sync.Mutex
	states map[string]oidcState
}

type oidcState struct {
	nonce   string
	expires time.Time
}

const oidcStateCookie = "forgeci_oidc_state"

func newOIDCProvider(ctx context.Context, cfg *config.OIDCConfig) (*oidcProvider, error) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	provider, err := oidc.NewProvider(ctx, cfg.IssuerURL)
	if err != nil {
		return nil, fmt.Errorf("discover issuer %s: %w", cfg.IssuerURL, err)
	}
	redirect := cfg.RedirectURL
	if redirect == "" {
		return nil, fmt.Errorf("oidc.redirect_url is required")
	}
	scopes := cfg.Scopes
	if len(scopes) == 0 {
		scopes = []string{oidc.ScopeOpenID, "profile", "email"}
	}
	return &oidcProvider{
		verifier: provider.Verifier(&oidc.Config{ClientID: cfg.ClientID}),
		oauth: &oauth2.Config{
			ClientID:     cfg.ClientID,
			ClientSecret: cfg.ClientSecret,
			Endpoint:     provider.Endpoint(),
			RedirectURL:  redirect,
			Scopes:       scopes,
		},
		cfg:    cfg,
		states: map[string]oidcState{},
	}, nil
}

func randomString(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return base64.RawURLEncoding.EncodeToString(b)
}

func (o *oidcProvider) putState(state, nonce string) {
	o.mu.Lock()
	defer o.mu.Unlock()
	// opportunistic cleanup
	for k, v := range o.states {
		if time.Now().After(v.expires) {
			delete(o.states, k)
		}
	}
	o.states[state] = oidcState{nonce: nonce, expires: time.Now().Add(10 * time.Minute)}
}

func (o *oidcProvider) takeState(state string) (string, bool) {
	o.mu.Lock()
	defer o.mu.Unlock()
	v, ok := o.states[state]
	if !ok || time.Now().After(v.expires) {
		delete(o.states, state)
		return "", false
	}
	delete(o.states, state)
	return v.nonce, true
}

func (s *Server) handleOIDCLogin(w http.ResponseWriter, r *http.Request) {
	if s.oidc == nil {
		writeError(w, http.StatusNotFound, "OIDC is not configured")
		return
	}
	state := randomString(24)
	nonce := randomString(24)
	s.oidc.putState(state, nonce)
	http.SetCookie(w, &http.Cookie{
		Name:     oidcStateCookie,
		Value:    state,
		Path:     "/api/v1/auth/oidc/",
		HttpOnly: true,
		Secure:   s.secure,
		SameSite: http.SameSiteLaxMode,
		MaxAge:   600,
	})
	http.Redirect(w, r, s.oidc.oauth.AuthCodeURL(state, oidc.Nonce(nonce)), http.StatusFound)
}

type oidcClaims struct {
	Subject           string   `json:"sub"`
	Email             string   `json:"email"`
	EmailVerified     bool     `json:"email_verified"`
	PreferredUsername string   `json:"preferred_username"`
	Name              string   `json:"name"`
	Groups            []string `json:"groups"`
}

func (s *Server) handleOIDCCallback(w http.ResponseWriter, r *http.Request) {
	if s.oidc == nil {
		writeError(w, http.StatusNotFound, "OIDC is not configured")
		return
	}
	fail := func(msg string) {
		http.Redirect(w, r, "/?oidc_error="+url.QueryEscape(msg), http.StatusSeeOther)
	}
	q := r.URL.Query()
	if errParam := q.Get("error"); errParam != "" {
		fail("identity provider returned an error: " + errParam)
		return
	}
	state := q.Get("state")
	c, err := r.Cookie(oidcStateCookie)
	if err != nil || c.Value == "" || c.Value != state {
		fail("invalid OIDC state (possible CSRF)")
		return
	}
	nonce, ok := s.oidc.takeState(state)
	if !ok {
		fail("OIDC state expired; try again")
		return
	}
	http.SetCookie(w, &http.Cookie{Name: oidcStateCookie, Value: "", Path: "/api/v1/auth/oidc/", MaxAge: -1})

	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	tok, err := s.oidc.oauth.Exchange(ctx, q.Get("code"))
	if err != nil {
		s.log.Warn("oidc code exchange failed", "err", err)
		fail("could not exchange authorization code")
		return
	}
	rawID, ok := tok.Extra("id_token").(string)
	if !ok {
		fail("identity provider did not return an ID token")
		return
	}
	idToken, err := s.oidc.verifier.Verify(ctx, rawID)
	if err != nil {
		s.log.Warn("oidc token verification failed", "err", err)
		fail("ID token verification failed")
		return
	}
	if idToken.Nonce != nonce {
		fail("ID token nonce mismatch")
		return
	}
	var claims oidcClaims
	if err := idToken.Claims(&claims); err != nil {
		fail("could not read ID token claims")
		return
	}
	if claims.Subject == "" {
		fail("ID token has no subject")
		return
	}
	if !s.oidcDomainAllowed(claims.Email) {
		fail("your email domain is not allowed to sign in")
		return
	}

	u, err := s.store.GetUserByOIDCSubject(claims.Subject)
	if err != nil {
		if !s.oidc.cfg.AllowSignup {
			fail("no ForgeCI account exists for this identity")
			return
		}
		username := s.oidcUsername(&claims)
		u, err = s.store.CreateUser(username, "", db.RoleDeveloper, db.AuthProviderOIDC, claims.Subject)
		if err != nil {
			fail("could not create account (username collision)")
			return
		}
	}
	if u.Disabled {
		fail("this account is disabled")
		return
	}
	token, err := s.createSession(u)
	if err != nil {
		fail("could not create session")
		return
	}
	s.setSessionCookie(w, token, s.now().Add(SessionTTL))
	s.log.Info("oidc login", "user", u.Username, "subject", claims.Subject)
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func (s *Server) oidcDomainAllowed(email string) bool {
	allowed := s.oidc.cfg.AllowedDomains
	if len(allowed) == 0 {
		return true
	}
	at := strings.LastIndex(email, "@")
	if at < 0 {
		return false
	}
	domain := strings.ToLower(email[at+1:])
	for _, d := range allowed {
		if strings.ToLower(d) == domain {
			return true
		}
	}
	return false
}

func (s *Server) oidcUsername(c *oidcClaims) string {
	base := c.PreferredUsername
	if base == "" {
		base = strings.SplitN(c.Email, "@", 2)[0]
	}
	if base == "" {
		base = "oidc-user"
	}
	var b strings.Builder
	for _, r := range strings.ToLower(base) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '.' || r == '_' || r == '-' {
			b.WriteRune(r)
		}
	}
	name := b.String()
	if len(name) < 3 {
		name = "oidc-" + name + authn.Token(3)[:4]
	}
	if len(name) > 60 {
		name = name[:60]
	}
	// Ensure uniqueness by suffixing when taken.
	candidate := name
	for i := 1; i < 100; i++ {
		if _, err := s.store.GetUserByUsername(candidate); err == db.ErrNotFound {
			return candidate
		}
		candidate = fmt.Sprintf("%s-%d", name, i)
	}
	return name + "-" + authn.Token(4)[:6]
}