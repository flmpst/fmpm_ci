package db

import (
	"encoding/json"
	"errors"
	"strings"
)

// UpdatePipeline replaces all mutable pipeline fields.
func (s *Store) UpdatePipeline(id string, in PipelineInput) (*Pipeline, error) {
	in.normalize()
	lj, _ := json.Marshal(in.RunnerLabels)
	ej, _ := json.Marshal(in.Env)
	aj, _ := json.Marshal(in.Attachments)
	fj, _ := json.Marshal(in.Artifacts)
	_, err := s.DB.Exec(`UPDATE pipelines SET name = ?, recipe_id = ?, runner_labels = ?, oci_image = ?,
		env = ?, cron = ?, git_provider = ?, webhook_secret = ?, branch_filter = ?, attachments = ?,
		artifacts = ?, timeout_seconds = ?, network = ?, deps_install = ?, deps_command = ?
		WHERE id = ?`,
		in.Name, in.RecipeID, string(lj), in.OCIImage, string(ej), in.Cron, in.GitProvider,
		in.WebhookSecret, in.BranchFilter, string(aj), string(fj), in.TimeoutSeconds,
		boolToInt(in.Network), in.DepsInstall, in.DepsCommand, id)
	if err != nil {
		return nil, err
	}
	return s.GetPipeline(id)
}

// GetPipelineByIDOrName resolves either form for webhook convenience.
func (s *Store) GetPipelineByIDOrName(idOrName string) (*Pipeline, error) {
	p, err := s.GetPipeline(idOrName)
	if err == nil {
		return p, nil
	}
	if !errors.Is(err, ErrNotFound) {
		return nil, err
	}
	rows, err := s.DB.Query(`SELECT `+pipelineCols+` FROM pipelines WHERE name = ?`, idOrName)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	if rows.Next() {
		return scanPipeline(rows)
	}
	return nil, ErrNotFound
}

// JobParamString reads a parameter from a job's JSON params.
func JobParamString(j *Job, key string) string {
	if j.Params == nil {
		return ""
	}
	return j.Params[key]
}

// JobRunnerLabels returns the labels snapshotted into the job at creation
// time.
func JobRunnerLabels(j *Job) []string {
	raw := JobParamString(j, "runner_labels")
	if raw == "" {
		return nil
	}
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if p != "" {
			out = append(out, p)
		}
	}
	return out
}
