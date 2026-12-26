package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/robfig/cron/v3"

	"forgeci/internal/authn"
	"forgeci/internal/db"
	"forgeci/internal/rbac"
	"forgeci/internal/recipe"
)

var pipelineNameRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._+-]{0,63}$`)

type pipelineRequest struct {
	Name           string            `json:"name"`
	RecipeID       string            `json:"recipe_id"`
	RunnerLabels   []string          `json:"runner_labels"`
	OCIImage       string            `json:"oci_image"`
	Env            map[string]string `json:"env"`
	Cron           string            `json:"cron"`
	GitProvider    string            `json:"git_provider"`
	WebhookSecret  string            `json:"webhook_secret"`
	BranchFilter   string            `json:"branch_filter"`
	Attachments    []string          `json:"attachments"`
	Artifacts      []string          `json:"artifacts"`
	TimeoutSeconds int               `json:"timeout_seconds"`
	Network        bool              `json:"network"`
	DepsInstall    string            `json:"deps_install"`
	DepsCommand    string            `json:"deps_command"`
}

func validateGlob(p string) error {
	if strings.TrimSpace(p) == "" {
		return fmt.Errorf("must not be empty")
	}
	if strings.ContainsRune(p, 0) || strings.Contains(p, "\\") {
		return fmt.Errorf("must not contain NUL or backslashes")
	}
	if strings.HasPrefix(p, "/") {
		return fmt.Errorf("must be relative to the workspace (got %q)", p)
	}
	for _, part := range strings.Split(p, "/") {
		if part == ".." {
			return fmt.Errorf("must not contain .. segments (got %q)", p)
		}
	}
	return nil
}

func (s *Server) validatePipelineRequest(req *pipelineRequest) error {
	if !pipelineNameRe.MatchString(req.Name) {
		return fmt.Errorf("name must be 1-64 chars of letters, digits, . _ + -")
	}
	if req.RecipeID == "" {
		return fmt.Errorf("recipe_id is required")
	}
	if _, err := s.store.GetRecipe(req.RecipeID); err != nil {
		return fmt.Errorf("recipe not found")
	}
	for _, l := range req.RunnerLabels {
		if strings.TrimSpace(l) == "" {
			return fmt.Errorf("runner_labels must not contain empty values")
		}
	}
	if req.OCIImage != "" {
		img := strings.TrimSpace(req.OCIImage)
		if img != req.OCIImage || strings.HasPrefix(img, "-") || strings.ContainsAny(img, " \t\r\n") {
			return fmt.Errorf("oci_image must not start with '-' or contain whitespace")
		}
	}
	if req.Cron != "" {
		if _, err := cron.ParseStandard(req.Cron); err != nil {
			return fmt.Errorf("invalid cron expression: %v", err)
		}
	}
	switch req.GitProvider {
	case "", "github", "gitlab", "gitea":
	default:
		return fmt.Errorf("git_provider must be github, gitlab or gitea")
	}
	if req.GitProvider != "" && req.WebhookSecret != "" && len(req.WebhookSecret) < 16 {
		return fmt.Errorf("webhook_secret must be at least 16 characters")
	}
	for _, a := range req.Attachments {
		if _, err := s.store.GetAttachment(a); err != nil {
			return fmt.Errorf("attachment %s not found", a)
		}
	}
	for _, p := range req.Artifacts {
		if err := validateGlob(p); err != nil {
			return fmt.Errorf("artifact pattern %q: %v", p, err)
		}
	}
	if req.TimeoutSeconds == 0 {
		req.TimeoutSeconds = 6 * 3600
	}
	if req.TimeoutSeconds < 30 || req.TimeoutSeconds > 7*24*3600 {
		return fmt.Errorf("timeout_seconds must be between 30 and %d", 7*24*3600)
	}
	req.DepsInstall = strings.TrimSpace(req.DepsInstall)
	switch req.DepsInstall {
	case "", "none":
		req.DepsInstall = "none"
		req.DepsCommand = ""
	case "auto":
		// The runner installs [depends].build with the image's package
		// manager, which needs network access to reach repositories.
		if !req.Network {
			return fmt.Errorf("deps_install = \"auto\" requires network = true")
		}
		req.DepsCommand = ""
	case "command":
		if strings.TrimSpace(req.DepsCommand) == "" {
			return fmt.Errorf("deps_command is required when deps_install = \"command\"")
		}
		if len(req.DepsCommand) > 8192 {
			return fmt.Errorf("deps_command must be at most 8192 bytes")
		}
	default:
		return fmt.Errorf("deps_install must be none, auto or command")
	}
	return nil
}

func (s *Server) handleListPipelines(w http.ResponseWriter, r *http.Request) {
	pipes, err := s.store.ListPipelines()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "list pipelines: %v", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{"pipelines": pipes})
}

func (s *Server) handleGetPipeline(w http.ResponseWriter, r *http.Request) {
	p, err := s.store.GetPipeline(chiURLParam(r, "id"))
	if err != nil {
		writeError(w, http.StatusNotFound, "pipeline not found")
		return
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{"pipeline": p})
}

func (s *Server) handleCreatePipeline(w http.ResponseWriter, r *http.Request) {
	u := currentUser(r)
	if !writeGated(w, u, rbac.PermPipelineWrite) {
		return
	}
	var req pipelineRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	if err := s.validatePipelineRequest(&req); err != nil {
		writeError(w, http.StatusUnprocessableEntity, "%v", err)
		return
	}
	if req.GitProvider != "" && req.WebhookSecret == "" {
		req.WebhookSecret = authn.Token(24)
	}
	p, err := s.store.CreatePipeline(db.PipelineInput{
		Name: req.Name, RecipeID: req.RecipeID, RunnerLabels: req.RunnerLabels,
		OCIImage: req.OCIImage, Env: req.Env, Cron: req.Cron,
		GitProvider: req.GitProvider, WebhookSecret: req.WebhookSecret,
		BranchFilter: req.BranchFilter, Attachments: req.Attachments,
		Artifacts: req.Artifacts, TimeoutSeconds: req.TimeoutSeconds,
		Network: req.Network, DepsInstall: req.DepsInstall, DepsCommand: req.DepsCommand,
		CreatedBy: u.ID,
	})
	if err != nil {
		writeError(w, http.StatusConflict, "pipeline name already exists")
		return
	}
	writeJSON(w, http.StatusCreated, map[string]interface{}{"pipeline": p})
}

func (s *Server) handleUpdatePipeline(w http.ResponseWriter, r *http.Request) {
	u := currentUser(r)
	if !writeGated(w, u, rbac.PermPipelineWrite) {
		return
	}
	id := chiURLParam(r, "id")
	existing, err := s.store.GetPipeline(id)
	if err != nil {
		writeError(w, http.StatusNotFound, "pipeline not found")
		return
	}
	var req pipelineRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	if err := s.validatePipelineRequest(&req); err != nil {
		writeError(w, http.StatusUnprocessableEntity, "%v", err)
		return
	}
	if req.GitProvider != "" && req.WebhookSecret == "" {
		req.WebhookSecret = existing.WebhookSecret
		if req.WebhookSecret == "" {
			req.WebhookSecret = authn.Token(24)
		}
	}
	if req.GitProvider == "" {
		req.WebhookSecret = ""
	}
	p, err := s.store.UpdatePipeline(id, db.PipelineInput{
		Name: req.Name, RecipeID: req.RecipeID, RunnerLabels: req.RunnerLabels,
		OCIImage: req.OCIImage, Env: req.Env, Cron: req.Cron,
		GitProvider: req.GitProvider, WebhookSecret: req.WebhookSecret,
		BranchFilter: req.BranchFilter, Attachments: req.Attachments,
		Artifacts: req.Artifacts, TimeoutSeconds: req.TimeoutSeconds,
		Network: req.Network, DepsInstall: req.DepsInstall, DepsCommand: req.DepsCommand,
	})
	if err != nil {
		writeError(w, http.StatusConflict, "update pipeline failed: %v", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{"pipeline": p})
}

func (s *Server) handleDeletePipeline(w http.ResponseWriter, r *http.Request) {
	u := currentUser(r)
	if !writeGated(w, u, rbac.PermPipelineWrite) {
		return
	}
	id := chiURLParam(r, "id")
	if _, err := s.store.GetPipeline(id); err != nil {
		writeError(w, http.StatusNotFound, "pipeline not found")
		return
	}
	jobs, err := s.store.ListJobs(db.JobFilter{PipelineID: id, Limit: 1000})
	if err == nil && len(jobs) > 0 {
		for _, j := range jobs {
			if !db.TerminalStates[j.Status] {
				writeError(w, http.StatusConflict, "pipeline has non-terminal jobs; cancel them first")
				return
			}
		}
	}
	if err := s.store.DeletePipeline(id); err != nil {
		writeError(w, http.StatusInternalServerError, "delete pipeline: %v", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "deleted"})
}

type runRequest struct {
	Params map[string]string `json:"params"`
	Env    map[string]string `json:"env"`
}

func (s *Server) handleRunPipeline(w http.ResponseWriter, r *http.Request) {
	u := currentUser(r)
	if !writeGated(w, u, rbac.PermTrigger) {
		return
	}
	p, err := s.store.GetPipeline(chiURLParam(r, "id"))
	if err != nil {
		writeError(w, http.StatusNotFound, "pipeline not found")
		return
	}
	var req runRequest
	if r.ContentLength > 0 {
		if !decodeJSON(w, r, &req) {
			return
		}
	}
	job, err := s.createJobFromPipeline(p, u.ID, req.Params, req.Env)
	if err != nil {
		writeError(w, http.StatusUnprocessableEntity, "cannot start build: %v", err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]interface{}{"job": job})
}

// createJobFromPipeline snapshots everything needed so queued jobs are
// unaffected by later pipeline/attachment edits. The recipe stays in
// pkgbuilder format; image/attachments/artifacts/timeout come from the
// pipeline and are snapshotted into job params.
func (s *Server) createJobFromPipeline(p *db.Pipeline, userID string,
	triggerParams, triggerEnv map[string]string) (*db.Job, error) {
	rec, err := s.store.GetRecipe(p.RecipeID)
	if err != nil {
		return nil, fmt.Errorf("recipe not found")
	}
	parsed, err := recipe.Parse([]byte(rec.Content))
	if err != nil {
		return nil, fmt.Errorf("stored recipe no longer valid: %v", err)
	}

	ids := make([]string, 0, len(p.Attachments))
	for _, id := range p.Attachments {
		if _, err := s.store.GetAttachment(id); err != nil {
			return nil, fmt.Errorf("attachment %s no longer exists", id)
		}
		ids = append(ids, id)
	}
	artifactsJSON, _ := json.Marshal(p.Artifacts)

	env := map[string]string{}
	for k, v := range p.Env {
		env[k] = v
	}
	for k, v := range triggerEnv {
		env[k] = v
	}
	params := map[string]string{
		"image":           parsed.EffectiveImage(p.OCIImage),
		"attachments":     strings.Join(ids, ","),
		"runner_labels":   strings.Join(p.RunnerLabels, ","),
		"artifacts":       string(artifactsJSON),
		"timeout_seconds": strconv.Itoa(p.TimeoutSeconds),
		"recipe_name":     parsed.Name(),
		"recipe_version":  parsed.Version(),
	}
	if p.Network {
		params["network"] = "true"
	}
	if p.DepsInstall != "" && p.DepsInstall != "none" {
		params["deps_install"] = p.DepsInstall
		params["deps_command"] = p.DepsCommand
	}
	for k, v := range triggerParams {
		params["param."+k] = v
	}
	return s.store.CreateJob(p.ID, rec.ID, rec.Version, userID, params, env)
}

// jobSpecFromJob builds a runner JobSpec from a leased job.
func (s *Server) jobSpecFromJob(job *db.Job, leaseExpires time.Time) (*runnerJobSpec, error) {
	rec, err := s.store.GetRecipe(job.RecipeID)
	if err != nil {
		return nil, fmt.Errorf("recipe missing: %w", err)
	}
	parsed, err := recipe.Parse([]byte(rec.Content))
	if err != nil {
		return nil, fmt.Errorf("stored recipe invalid: %w", err)
	}
	timeout := 6 * 3600
	if v := job.Params["timeout_seconds"]; v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			timeout = n
		}
	}
	artifacts := []string{}
	if v := job.Params["artifacts"]; v != "" {
		_ = json.Unmarshal([]byte(v), &artifacts)
	}
	spec := &runnerJobSpec{
		JobID:          job.ID,
		PipelineID:     job.PipelineID,
		Image:          job.Params["image"],
		Recipe:         rec.Content,
		Env:            job.Env,
		Params:         job.Params,
		Artifacts:      artifacts,
		CacheScope:     job.CreatedBy,
		TimeoutSeconds: timeout,
		LeaseExpiresAt: leaseExpires,
		Network:        job.Params["network"] == "true",
		DepsInstall:    job.Params["deps_install"],
		DepsCommand:    job.Params["deps_command"],
	}
	if spec.Image == "" {
		spec.Image = parsed.EffectiveImage("")
	}
	for _, id := range strings.Split(job.Params["attachments"], ",") {
		if id == "" {
			continue
		}
		a, err := s.store.GetAttachment(id)
		if err != nil {
			return nil, fmt.Errorf("attachment %s missing: %w", id, err)
		}
		spec.Attachments = append(spec.Attachments, runnerAttachment{
			Name: a.Filename, Path: a.Filename, SHA256: a.SHA256, Size: a.Size,
			Required: true, Executable: false,
		})
	}
	return spec, nil
}

// Types mirroring runnerproto for the JSON wire format.
type runnerJobSpec struct {
	JobID          string             `json:"job_id"`
	PipelineID     string             `json:"pipeline_id"`
	Image          string             `json:"image"`
	Recipe         string             `json:"recipe"`
	Env            map[string]string  `json:"env"`
	Params         map[string]string  `json:"params"`
	Attachments    []runnerAttachment `json:"attachments"`
	Artifacts      []string           `json:"artifacts,omitempty"`
	CacheScope     string             `json:"cache_scope,omitempty"`
	TimeoutSeconds int                `json:"timeout_seconds"`
	LeaseExpiresAt time.Time          `json:"lease_expires_at"`
	Network        bool               `json:"network"`
	DepsInstall    string             `json:"deps_install"`
	DepsCommand    string             `json:"deps_command"`
}

type runnerAttachment struct {
	Name       string `json:"name"`
	Path       string `json:"path"`
	SHA256     string `json:"sha256"`
	Size       int64  `json:"size"`
	Required   bool   `json:"required"`
	Executable bool   `json:"executable"`
}
