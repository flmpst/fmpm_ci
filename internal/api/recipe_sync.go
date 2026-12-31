package api

import (
	"context"
	"errors"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"forgeci/internal/db"
	"forgeci/internal/rbac"
	"forgeci/internal/recipe"
)

type recipeSyncRequest struct {
	RepoURL string `json:"repo_url"`
	Ref     string `json:"ref"`
	Subdir  string `json:"subdir"`
	DryRun  bool   `json:"dry_run"`
}

type recipeSyncFailure struct {
	Name  string `json:"name"`
	Path  string `json:"path"`
	Error string `json:"error"`
}

type recipeSyncResponse struct {
	RepoURL   string              `json:"repo_url"`
	Ref       string              `json:"ref"`
	Subdir    string              `json:"subdir"`
	DryRun    bool                `json:"dry_run"`
	Total     int                 `json:"total"`
	Created   int                 `json:"created"`
	Updated   int                 `json:"updated"`
	Unchanged int                 `json:"unchanged"`
	Failed    []recipeSyncFailure `json:"failed,omitempty"`
}

// handleSyncRecipes shallow-clones a Git repository of recipes (for example
// https://github.com/flmpst/recipes.git), validates each <subdir>/*/recipe.toml,
// and upserts them into the catalog without orphaning existing pipeline IDs.
func (s *Server) handleSyncRecipes(w http.ResponseWriter, r *http.Request) {
	u := currentUser(r)
	if !writeGated(w, u, rbac.PermRecipeWrite) {
		return
	}
	var req recipeSyncRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	repoURL := strings.TrimSpace(req.RepoURL)
	if !strings.HasPrefix(repoURL, "https://") && !strings.HasPrefix(repoURL, "http://") {
		writeError(w, http.StatusBadRequest, "repo_url must start with https:// or http://")
		return
	}
	ref := strings.TrimSpace(req.Ref)
	if ref == "" {
		ref = "main"
	}
	if strings.HasPrefix(ref, "-") || strings.ContainsAny(ref, "\x00\r\n") {
		writeError(w, http.StatusBadRequest, "invalid ref %q", ref)
		return
	}
	subdir := filepath.Clean(strings.TrimSpace(req.Subdir))
	if subdir == "." || subdir == "" {
		subdir = "packages"
	}
	if filepath.IsAbs(subdir) || strings.HasPrefix(subdir, "..") {
		writeError(w, http.StatusBadRequest, "subdir must be a relative path inside the repository")
		return
	}

	tmpDir, err := os.MkdirTemp("", "forgeci-recipes-sync-*")
	if err != nil {
		writeError(w, http.StatusInternalServerError, "create temp dir: %v", err)
		return
	}
	defer os.RemoveAll(tmpDir)

	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Minute)
	defer cancel()

	cmd := exec.CommandContext(ctx, "git", "clone", "--depth=1", "--branch", ref, "--single-branch", "--", repoURL, tmpDir)
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	if out, err := cmd.CombinedOutput(); err != nil {
		writeError(w, http.StatusBadGateway, "git clone failed: %v: %s", err, strings.TrimSpace(string(out)))
		return
	}

	pattern := filepath.Join(tmpDir, subdir, "*", "recipe.toml")
	matches, err := filepath.Glob(pattern)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "glob recipes: %v", err)
		return
	}
	sort.Strings(matches)

	resp := recipeSyncResponse{
		RepoURL: repoURL,
		Ref:     ref,
		Subdir:  filepath.ToSlash(subdir),
		DryRun:  req.DryRun,
		Total:   len(matches),
	}

	for _, path := range matches {
		rel, _ := filepath.Rel(tmpDir, path)
		pkgDirName := filepath.Base(filepath.Dir(path))
		rawBytes, err := os.ReadFile(path)
		if err != nil {
			resp.Failed = append(resp.Failed, recipeSyncFailure{Name: pkgDirName, Path: filepath.ToSlash(rel), Error: err.Error()})
			continue
		}
		raw := string(rawBytes)
		parsed, err := recipe.Parse(rawBytes)
		if err != nil {
			resp.Failed = append(resp.Failed, recipeSyncFailure{Name: pkgDirName, Path: filepath.ToSlash(rel), Error: strings.Join(recipeDetails(err), "; ")})
			continue
		}

		existing, err := s.store.GetRecipeByNameVersion(parsed.Name(), parsed.Version())
		if errors.Is(err, db.ErrNotFound) {
			if !req.DryRun {
				if _, err := s.store.CreateRecipe(parsed.Name(), parsed.Version(), parsed.Description(), parsed.DefaultArch(), raw, u.ID); err != nil {
					resp.Failed = append(resp.Failed, recipeSyncFailure{Name: parsed.Name(), Path: filepath.ToSlash(rel), Error: err.Error()})
					continue
				}
			}
			resp.Created++
			continue
		}
		if err != nil {
			resp.Failed = append(resp.Failed, recipeSyncFailure{Name: parsed.Name(), Path: filepath.ToSlash(rel), Error: err.Error()})
			continue
		}
		if existing.Content == raw && existing.Description == parsed.Description() && existing.Arch == parsed.DefaultArch() {
			resp.Unchanged++
			continue
		}
		if !req.DryRun {
			if err := s.store.UpdateRecipe(existing.ID, parsed.Description(), parsed.DefaultArch(), raw); err != nil {
				resp.Failed = append(resp.Failed, recipeSyncFailure{Name: parsed.Name(), Path: filepath.ToSlash(rel), Error: err.Error()})
				continue
			}
		}
		resp.Updated++
	}

	writeJSON(w, http.StatusOK, resp)
}
