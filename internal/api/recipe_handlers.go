package api

import (
	"errors"
	"net/http"

	"forgeci/internal/db"
	"forgeci/internal/rbac"
	"forgeci/internal/recipe"
)

type recipeRequest struct {
	Name        string `json:"name"`
	Version     string `json:"version"`
	Description string `json:"description"`
	Arch        string `json:"arch"`
	Content     string `json:"content"`
}

type recipeResponse struct {
	ID          string          `json:"id"`
	Name        string          `json:"name"`
	Version     string          `json:"version"`
	Description string          `json:"description"`
	Arch        string          `json:"arch"`
	Content     string          `json:"content"`
	OwnerID     string          `json:"owner_id"`
	CreatedAt   interface{}     `json:"created_at"`
	Parsed      interface{}     `json:"parsed,omitempty"`
	// Validation is only present on the validate endpoint.
	Validation *validateResult `json:"validation,omitempty"`
}

type validateResult struct {
	Valid  bool     `json:"valid"`
	Errors []string `json:"errors,omitempty"`
}

func toRecipeResponse(r *db.Recipe) recipeResponse {
	return recipeResponse{
		ID: r.ID, Name: r.Name, Version: r.Version, Description: r.Description,
		Arch: r.Arch, Content: r.Content, OwnerID: r.OwnerID, CreatedAt: r.CreatedAt,
	}
}

func recipeDetails(err error) []string {
	var ve recipe.ValidationErrors
	if errors.As(err, &ve) {
		out := make([]string, 0, len(ve))
		for _, e := range ve {
			out = append(out, e.Error())
		}
		return out
	}
	return []string{err.Error()}
}

func (s *Server) handleValidateRecipe(w http.ResponseWriter, r *http.Request) {
	if !writeGated(w, currentUser(r), rbac.PermRecipeWrite) {
		return
	}
	var req recipeRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	res := recipeResponse{Validation: &validateResult{Valid: true}}
	parsed, err := recipe.Parse([]byte(req.Content))
	if err != nil {
		res.Validation.Valid = false
		res.Validation.Errors = recipeDetails(err)
		writeJSON(w, http.StatusOK, res)
		return
	}
	res.Content = req.Content
	res.Name = parsed.Name()
	res.Version = parsed.Version()
	res.Description = parsed.Description()
	res.Arch = parsed.DefaultArch()
	res.Parsed = parsed
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleCreateRecipe(w http.ResponseWriter, r *http.Request) {
	u := currentUser(r)
	if !writeGated(w, u, rbac.PermRecipeWrite) {
		return
	}
	var req recipeRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	parsed, err := recipe.Parse([]byte(req.Content))
	if err != nil {
		writeJSON(w, http.StatusUnprocessableEntity, errBody{
			Error: "recipe validation failed", Details: recipeDetails(err), Code: "invalid_recipe",
		})
		return
	}
	rec, err := s.store.CreateRecipe(parsed.Name(), parsed.Version(), parsed.Description(), parsed.DefaultArch(), req.Content, u.ID)
	if err != nil {
		writeError(w, http.StatusConflict, "a recipe with name %q and version %q already exists", parsed.Name(), parsed.Version())
		return
	}
	resp := toRecipeResponse(rec)
	resp.Parsed = parsed
	writeJSON(w, http.StatusCreated, resp)
}

func (s *Server) handleListRecipes(w http.ResponseWriter, r *http.Request) {
	recs, err := s.store.ListRecipes()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "list recipes: %v", err)
		return
	}
	out := make([]recipeResponse, 0, len(recs))
	for _, r := range recs {
		out = append(out, toRecipeResponse(r))
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{"recipes": out})
}

func (s *Server) handleGetRecipe(w http.ResponseWriter, r *http.Request) {
	rec, err := s.store.GetRecipe(chiURLParam(r, "id"))
	if err != nil {
		writeError(w, http.StatusNotFound, "recipe not found")
		return
	}
	writeJSON(w, http.StatusOK, toRecipeResponse(rec))
}

func (s *Server) handleUpdateRecipe(w http.ResponseWriter, r *http.Request) {
	u := currentUser(r)
	if !writeGated(w, u, rbac.PermRecipeWrite) {
		return
	}
	rec, err := s.store.GetRecipe(chiURLParam(r, "id"))
	if err != nil {
		writeError(w, http.StatusNotFound, "recipe not found")
		return
	}
	// Only maintainers+ may edit recipes owned by other users.
	if rec.OwnerID != "" && rec.OwnerID != u.ID && !rbac.Allow(u.Role, rbac.PermPipelineWrite) {
		writeError(w, http.StatusForbidden, "you may only edit your own recipes")
		return
	}
	var req recipeRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	parsed, err := recipe.Parse([]byte(req.Content))
	if err != nil {
		writeJSON(w, http.StatusUnprocessableEntity, errBody{
			Error: "recipe validation failed", Details: recipeDetails(err), Code: "invalid_recipe",
		})
		return
	}
	if parsed.Name() != rec.Name || parsed.Version() != rec.Version {
		writeError(w, http.StatusBadRequest, "recipe name/version are immutable; create a new recipe version instead")
		return
	}
	// Delete + recreate keeps unique constraints simple and portable.
	if err := s.store.DeleteRecipe(rec.ID); err != nil {
		writeError(w, http.StatusInternalServerError, "update recipe: %v", err)
		return
	}
	updated, err := s.store.CreateRecipe(parsed.Name(), parsed.Version(), parsed.Description(), parsed.DefaultArch(), req.Content, rec.OwnerID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "update recipe: %v", err)
		return
	}
	_ = updated
	writeJSON(w, http.StatusOK, toRecipeResponse(updated))
}

func (s *Server) handleDeleteRecipe(w http.ResponseWriter, r *http.Request) {
	u := currentUser(r)
	if !writeGated(w, u, rbac.PermRecipeWrite) {
		return
	}
	rec, err := s.store.GetRecipe(chiURLParam(r, "id"))
	if err != nil {
		writeError(w, http.StatusNotFound, "recipe not found")
		return
	}
	if rec.OwnerID != "" && rec.OwnerID != u.ID && !rbac.Allow(u.Role, rbac.PermPipelineWrite) {
		writeError(w, http.StatusForbidden, "you may only delete your own recipes")
		return
	}
	pipelines, err := s.store.ListPipelines()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "check pipeline references")
		return
	}
	for _, p := range pipelines {
		if p.RecipeID == rec.ID {
			writeError(w, http.StatusConflict, "recipe is used by pipeline %q; delete the pipeline first", p.Name)
			return
		}
	}
	if err := s.store.DeleteRecipe(rec.ID); err != nil {
		writeError(w, http.StatusInternalServerError, "delete recipe: %v", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "deleted"})
}