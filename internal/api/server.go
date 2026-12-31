// Package api implements the ForgeCI Control Server HTTP API: browser
// session authentication, runner bearer authentication, REST resources and
// SSE log streaming.
package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"

	"forgeci/internal/config"
	"forgeci/internal/db"
	"forgeci/internal/logstream"
	"forgeci/internal/storage"
)

const (
	SessionCookie = "forgeci_session"
	SessionTTL    = 7 * 24 * time.Hour
	maxBodyBytes  = 32 << 20 // 32 MiB for JSON bodies; attachments stream separately
)

// Server is the control-plane HTTP application.
type Server struct {
	cfg       *config.Server
	store     *db.Store
	artifacts storage.Provider
	attachDir string
	hub       *logstream.Hub
	log       *slog.Logger
	started   time.Time
	webFS     fs.FS
	handler   http.Handler
	oidc      *oidcProvider
	secure    bool
	login     *loginLimiter
	now       func() time.Time
	setupMu   sync.Mutex
	repoMu        sync.Mutex
	publishedJobs sync.Map
}

// New builds the API server. webFS may be nil during tests; when set it
// serves the embedded SPA.
func New(cfg *config.Server, store *db.Store, artifacts storage.Provider, webFS fs.FS, logger *slog.Logger) (*Server, error) {
	if logger == nil {
		logger = slog.Default()
	}
	attachDir := filepath.Join(cfg.DataDir, "attachments")
	if err := os.MkdirAll(attachDir, 0o750); err != nil {
		return nil, fmt.Errorf("create attachment dir: %w", err)
	}
	s := &Server{
		cfg:       cfg,
		store:     store,
		artifacts: artifacts,
		attachDir: attachDir,
		hub:       logstream.NewHub(),
		log:       logger,
		started:   time.Now().UTC(),
		webFS:     webFS,
		secure:    strings.HasPrefix(cfg.PublicURL, "https://") || cfg.TLS.Enabled,
		login:     newLoginLimiter(10, 5*time.Minute),
		now:       func() time.Time { return time.Now().UTC() },
	}
	if cfg.OIDC != nil {
		op, err := newOIDCProvider(context.Background(), cfg.OIDC)
		if err != nil {
			// A misconfigured OIDC section must abort startup, never fall
			// back to anonymous access.
			return nil, fmt.Errorf("oidc configuration error: %w", err)
		}
		s.oidc = op
	}
	s.handler = s.routes()
	return s, nil
}

// Handler exposes the HTTP handler (used by main and httptest).
func (s *Server) Handler() http.Handler { return s.handler }

// Hub exposes the log hub so the runner protocol can publish lines.
func (s *Server) Hub() *logstream.Hub { return s.hub }

func (s *Server) routes() http.Handler {
	r := chi.NewRouter()
	r.Use(middleware.RequestID)
	r.Use(middleware.RealIP)
	r.Use(middleware.Recoverer)
	r.Use(s.logRequests)

	r.Get("/api/v1/health", s.handleHealth)
	r.Get("/repo/*", s.handleServeRepo)
	r.Head("/repo/*", s.handleServeRepo)
	r.Get("/api/v1/setup/status", s.handleSetupStatus)
	r.Post("/api/v1/setup", s.handleSetup)
	r.Get("/api/v1/auth/config", s.handleAuthConfig)
	r.Post("/api/v1/auth/login", s.handleLogin)
	r.Post("/api/v1/auth/logout", s.handleLogout)
	r.Get("/api/v1/auth/oidc/login", s.handleOIDCLogin)
	r.Get("/api/v1/auth/oidc/callback", s.handleOIDCCallback)

	r.Route("/api/v1", func(r chi.Router) {
		r.Group(func(r chi.Router) {
			r.Use(s.webAuth)
			r.Get("/auth/me", s.handleMe)
			r.Post("/auth/password", s.handleChangePassword)
			r.Get("/auth/sessions", s.handleListSessions)
			r.Delete("/auth/sessions/{id}", s.handleDeleteSession)
			r.Get("/dashboard", s.handleDashboard)

			r.Get("/recipes", s.handleListRecipes)
			r.Post("/recipes", s.handleCreateRecipe)
			r.Post("/recipes/validate", s.handleValidateRecipe)
			r.Post("/recipes/sync", s.handleSyncRecipes)
			r.Get("/recipes/{id}", s.handleGetRecipe)
			r.Put("/recipes/{id}", s.handleUpdateRecipe)
			r.Delete("/recipes/{id}", s.handleDeleteRecipe)

			r.Get("/attachments", s.handleListAttachments)
			r.Post("/attachments", s.handleUploadAttachment)
			r.Get("/attachments/{id}", s.handleGetAttachmentMeta)
			r.Get("/attachments/{id}/download", s.handleDownloadAttachment)
			r.Delete("/attachments/{id}", s.handleDeleteAttachment)

			r.Get("/pipelines", s.handleListPipelines)
			r.Post("/pipelines", s.handleCreatePipeline)
			r.Post("/pipelines/batch", s.handleBatchCreatePipelines)
			r.Get("/pipelines/{id}", s.handleGetPipeline)
			r.Put("/pipelines/{id}", s.handleUpdatePipeline)
			r.Delete("/pipelines/{id}", s.handleDeletePipeline)
			r.Post("/pipelines/{id}/run", s.handleRunPipeline)
			r.Post("/pipelines/{id}/run-deps", s.handleRunPipelineWithDeps)
			r.Get("/dep-chains", s.handleListDepChains)

			r.Get("/jobs", s.handleListJobs)
			r.Get("/jobs/{id}", s.handleGetJob)
			r.Delete("/jobs/{id}", s.handleDeleteJob)
			r.Post("/jobs/{id}/cancel", s.handleCancelJob)
			r.Get("/jobs/{id}/logs", s.handleGetLogs)
			r.Get("/jobs/{id}/logs/stream", s.handleLogStream)
			r.Get("/jobs/{id}/logs/download", s.handleDownloadLogs)
			r.Get("/jobs/{id}/artifacts", s.handleListJobArtifacts)
			r.Get("/artifacts/{id}/download", s.handleDownloadArtifact)

			r.Get("/runners", s.handleListRunners)
			r.Get("/runners/{id}", s.handleGetRunner)
			r.Delete("/runners/{id}", s.handleDeleteRunner)
			r.Post("/runners/{id}/rotate", s.handleRotateRunnerKey)
			r.Post("/runners/{id}/revoke", s.handleRevokeRunner)

			r.Get("/pair-tokens", s.handleListPairTokens)
			r.Post("/pair-tokens", s.handleCreatePairToken)
			r.Delete("/pair-tokens/{id}", s.handleRevokePairToken)

			r.Get("/users", s.handleListUsers)
			r.Post("/users", s.handleCreateUser)
			r.Patch("/users/{id}", s.handleUpdateUser)
			r.Delete("/users/{id}", s.handleDeleteUser)

			r.Get("/settings", s.handleGetSettings)
			r.Put("/settings", s.handleUpdateSettings)
			r.Get("/storage", s.handleGetStorage)
			r.Post("/storage/cleanup", s.handleStorageCleanup)
		})

		r.Route("/runner", func(r chi.Router) {
			r.Post("/register", s.handleRunnerRegister)
			r.Group(func(r chi.Router) {
				r.Use(s.runnerAuth)
				r.Post("/heartbeat", s.handleRunnerHeartbeat)
				r.Post("/poll", s.handleRunnerPoll)
				r.Post("/jobs/{id}/status", s.handleRunnerStatus)
				r.Post("/jobs/{id}/logs", s.handleRunnerLogs)
				r.Put("/jobs/{id}/artifacts", s.handleRunnerArtifact)
				r.Post("/jobs/{id}/complete", s.handleRunnerComplete)
				r.Get("/attachments/{sha256}", s.handleRunnerDownloadAttachment)
			})
		})

		r.Post("/webhooks/github/{pipelineID}", s.handleWebhookGitHub)
		r.Post("/webhooks/gitlab/{pipelineID}", s.handleWebhookGitLab)
		r.Post("/webhooks/gitea/{pipelineID}", s.handleWebhookGitea)
	})

	if s.webFS != nil {
		r.NotFound(s.serveSPA)
	}
	return r
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]interface{}{
		"status":         "ok",
		"version":        Version,
		"uptime_seconds": int64(s.now().Sub(s.started).Seconds()),
	})
}

// Version is overridable at build time via -ldflags.
var Version = "dev"

func (s *Server) logRequests(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		ww := middleware.NewWrapResponseWriter(w, r.ProtoMajor)
		next.ServeHTTP(ww, r)
		// Skip noisy health checks and SSE streams (handled separately).
		if r.URL.Path == "/api/v1/health" || strings.HasSuffix(r.URL.Path, "/logs/stream") {
			return
		}
		s.log.Info("http", "method", r.Method, "path", r.URL.Path,
			"status", ww.Status(), "bytes", ww.BytesWritten(),
			"duration_ms", time.Since(start).Milliseconds())
	})
}

// ---------- response helpers ----------

func writeJSON(w http.ResponseWriter, status int, v interface{}) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

type errBody struct {
	Error   string      `json:"error"`
	Details interface{} `json:"details,omitempty"`
	Code    string      `json:"code,omitempty"`
}

func writeError(w http.ResponseWriter, status int, format string, args ...interface{}) {
	writeJSON(w, status, errBody{Error: fmt.Sprintf(format, args...)})
}

// decodeJSON decodes a bounded JSON request body.
func decodeJSON(w http.ResponseWriter, r *http.Request, dst interface{}) bool {
	if ct := r.Header.Get("Content-Type"); ct != "" && !strings.Contains(ct, "application/json") {
		writeError(w, http.StatusUnsupportedMediaType, "Content-Type must be application/json")
		return false
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBodyBytes))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body: %v", err)
		return false
	}
	return true
}

// serveSPA serves embedded frontend files with index.html fallback.
func (s *Server) serveSPA(w http.ResponseWriter, r *http.Request) {
	clean := strings.TrimPrefix(filepath.ToSlash(filepath.Clean(r.URL.Path)), "/")
	if clean != "" && clean != "." {
		if f, err := fs.Stat(s.webFS, clean); err == nil && !f.IsDir() {
			http.ServeFileFS(w, r, s.webFS, clean)
			return
		}
	}
	index, err := fs.ReadFile(s.webFS, "index.html")
	if err != nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(index)
}

var errNotInitialized = errors.New("server not initialized")
