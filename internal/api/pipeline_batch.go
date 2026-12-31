package api

import (
	"fmt"
	"net/http"
	"strings"

	"github.com/robfig/cron/v3"

	"forgeci/internal/db"
	"forgeci/internal/rbac"
)

type batchPipelineRequest struct {
	RecipeIDs      []string          `json:"recipe_ids"`
	AllUnlinked    bool              `json:"all_unlinked"`
	NameTemplate   string            `json:"name_template"`
	RunnerLabels   []string          `json:"runner_labels"`
	OCIImage       string            `json:"oci_image"`
	Env            map[string]string `json:"env"`
	Cron           string            `json:"cron"`
	Artifacts      []string          `json:"artifacts"`
	TimeoutSeconds int               `json:"timeout_seconds"`
	Network        bool              `json:"network"`
	DepsInstall    string            `json:"deps_install"`
	DepsCommand    string            `json:"deps_command"`
	OnConflict     string            `json:"on_conflict"`
	DryRun         bool              `json:"dry_run"`
}

type batchPipelineFailure struct {
	RecipeID string `json:"recipe_id"`
	Name     string `json:"name"`
	Error    string `json:"error"`
}

type batchPipelineResponse struct {
	DryRun  bool                   `json:"dry_run"`
	Total   int                    `json:"total"`
	Created int                    `json:"created"`
	Skipped int                    `json:"skipped"`
	Failed  []batchPipelineFailure `json:"failed,omitempty"`
	Names   []string               `json:"names,omitempty"`
}

func renderPipelineName(tmpl, name, version, arch string) string {
	r := strings.NewReplacer(
		"{{name}}", name,
		"{{version}}", version,
		"{{arch}}", arch,
	)
	return strings.TrimSpace(r.Replace(tmpl))
}

func validateBatchTemplate(req *batchPipelineRequest) error {
	req.NameTemplate = strings.TrimSpace(req.NameTemplate)
	if req.NameTemplate == "" {
		req.NameTemplate = "{{name}}"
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
	req.OnConflict = strings.TrimSpace(req.OnConflict)
	if req.OnConflict == "" {
		req.OnConflict = "skip"
	}
	if req.OnConflict != "skip" {
		return fmt.Errorf("on_conflict must be \"skip\"")
	}
	return nil
}

// handleBatchCreatePipelines creates pipelines for multiple recipes using a
// shared template. Existing pipeline names are skipped by default so operators
// can re-run it after syncing a recipes repository to pick up new packages.
func (s *Server) handleBatchCreatePipelines(w http.ResponseWriter, r *http.Request) {
	u := currentUser(r)
	if !writeGated(w, u, rbac.PermPipelineWrite) {
		return
	}
	var req batchPipelineRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	if err := validateBatchTemplate(&req); err != nil {
		writeError(w, http.StatusUnprocessableEntity, "%v", err)
		return
	}
	if !req.AllUnlinked && len(req.RecipeIDs) == 0 {
		writeError(w, http.StatusUnprocessableEntity, "select at least one recipe or set all_unlinked = true")
		return
	}

	allRecipes, err := s.store.ListRecipes()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "list recipes: %v", err)
		return
	}
	recipeByID := make(map[string]*db.Recipe, len(allRecipes))
	for _, rec := range allRecipes {
		recipeByID[rec.ID] = rec
	}

	existingPipes, err := s.store.ListPipelines()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "list pipelines: %v", err)
		return
	}
	existingNames := make(map[string]bool, len(existingPipes))
	linkedRecipes := make(map[string]bool, len(existingPipes))
	for _, p := range existingPipes {
		existingNames[p.Name] = true
		linkedRecipes[p.RecipeID] = true
	}

	var targets []*db.Recipe
	var resp batchPipelineResponse
	resp.DryRun = req.DryRun

	if req.AllUnlinked && len(req.RecipeIDs) == 0 {
		for _, rec := range allRecipes {
			if !linkedRecipes[rec.ID] {
				targets = append(targets, rec)
			}
		}
	} else {
		seen := make(map[string]bool, len(req.RecipeIDs))
		for _, rid := range req.RecipeIDs {
			rid = strings.TrimSpace(rid)
			if rid == "" || seen[rid] {
				continue
			}
			seen[rid] = true
			rec, ok := recipeByID[rid]
			if !ok {
				resp.Failed = append(resp.Failed, batchPipelineFailure{
					RecipeID: rid,
					Error:    "recipe not found",
				})
				continue
			}
			targets = append(targets, rec)
		}
	}

	resp.Total = len(targets) + len(resp.Failed)
	const maxPreviewNames = 50

	for _, rec := range targets {
		pName := renderPipelineName(req.NameTemplate, rec.Name, rec.Version, rec.Arch)
		if !pipelineNameRe.MatchString(pName) {
			resp.Failed = append(resp.Failed, batchPipelineFailure{
				RecipeID: rec.ID,
				Name:     pName,
				Error:    "generated name must be 1-64 chars of letters, digits, . _ + -",
			})
			continue
		}
		if existingNames[pName] {
			resp.Skipped++
			continue
		}
		if !req.DryRun {
			_, err := s.store.CreatePipeline(db.PipelineInput{
				Name:           pName,
				RecipeID:       rec.ID,
				RunnerLabels:   req.RunnerLabels,
				OCIImage:       req.OCIImage,
				Env:            req.Env,
				Cron:           req.Cron,
				Artifacts:      req.Artifacts,
				TimeoutSeconds: req.TimeoutSeconds,
				Network:        req.Network,
				DepsInstall:    req.DepsInstall,
				DepsCommand:    req.DepsCommand,
				CreatedBy:      u.ID,
			})
			if err != nil {
				resp.Failed = append(resp.Failed, batchPipelineFailure{
					RecipeID: rec.ID,
					Name:     pName,
					Error:    err.Error(),
				})
				continue
			}
		}
		existingNames[pName] = true
		resp.Created++
		if len(resp.Names) < maxPreviewNames {
			resp.Names = append(resp.Names, pName)
		}
	}

	writeJSON(w, http.StatusOK, resp)
}
