package db

import (
	"database/sql"
	"encoding/json"
	"errors"
)

// ---------- recipes ----------

func (s *Store) CreateRecipe(name, version, description, arch, content, ownerID string) (*Recipe, error) {
	r := &Recipe{
		ID:          newID(),
		Name:        name,
		Version:     version,
		Description: description,
		Arch:        arch,
		Content:     content,
		OwnerID:     ownerID,
		CreatedAt:   now(),
	}
	_, err := s.DB.Exec(`INSERT INTO recipes (id, name, version, description, arch, content, owner_id, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		r.ID, r.Name, r.Version, r.Description, r.Arch, r.Content, r.OwnerID,
		r.CreatedAt.UTC().Format(timeRFC3339Nano))
	if err != nil {
		return nil, err
	}
	return r, nil
}

const recipeCols = `id, name, version, description, arch, content, owner_id, created_at`

func scanRecipe(row scanner) (*Recipe, error) {
	var (
		r Recipe
		c string
	)
	err := row.Scan(&r.ID, &r.Name, &r.Version, &r.Description, &r.Arch, &r.Content, &r.OwnerID, &c)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	r.CreatedAt = parseTime(c)
	return &r, nil
}

func (s *Store) GetRecipe(id string) (*Recipe, error) {
	return scanRecipe(s.DB.QueryRow(`SELECT `+recipeCols+` FROM recipes WHERE id = ?`, id))
}

func (s *Store) GetRecipeByNameVersion(name, version string) (*Recipe, error) {
	return scanRecipe(s.DB.QueryRow(`SELECT `+recipeCols+` FROM recipes WHERE name = ? AND version = ?`, name, version))
}

func (s *Store) ListRecipes() ([]*Recipe, error) {
	rows, err := s.DB.Query(`SELECT ` + recipeCols + ` FROM recipes ORDER BY name, version DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Recipe
	for rows.Next() {
		r, err := scanRecipe(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// UpdateRecipe edits a recipe in place. Name and version are immutable, so
// pipelines referencing the recipe keep working; creating a new version means
// creating a new row.
func (s *Store) UpdateRecipe(id, description, arch, content string) error {
	_, err := s.DB.Exec(`UPDATE recipes SET description = ?, arch = ?, content = ? WHERE id = ?`,
		description, arch, content, id)
	return err
}

func (s *Store) DeleteRecipe(id string) error {
	_, err := s.DB.Exec(`DELETE FROM recipes WHERE id = ?`, id)
	return err
}

// ---------- attachments ----------

func (s *Store) CreateAttachment(sha256, filename string, size int64) (*Attachment, error) {
	a := &Attachment{ID: newID(), SHA256: sha256, Filename: filename, Size: size, CreatedAt: now()}
	_, err := s.DB.Exec(`INSERT INTO attachments (id, sha256, filename, size, created_at) VALUES (?, ?, ?, ?, ?)`,
		a.ID, a.SHA256, a.Filename, a.Size, a.CreatedAt.UTC().Format(timeRFC3339Nano))
	if err != nil {
		return nil, err
	}
	return a, nil
}

const attachmentCols = `id, sha256, filename, size, created_at`

func scanAttachment(row scanner) (*Attachment, error) {
	var (
		a Attachment
		c string
	)
	err := row.Scan(&a.ID, &a.SHA256, &a.Filename, &a.Size, &c)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	a.CreatedAt = parseTime(c)
	return &a, nil
}

func (s *Store) GetAttachment(id string) (*Attachment, error) {
	return scanAttachment(s.DB.QueryRow(`SELECT `+attachmentCols+` FROM attachments WHERE id = ?`, id))
}

func (s *Store) GetAttachmentBySHA256(sha256 string) (*Attachment, error) {
	return scanAttachment(s.DB.QueryRow(`SELECT `+attachmentCols+` FROM attachments WHERE sha256 = ?`, sha256))
}

func (s *Store) ListAttachments() ([]*Attachment, error) {
	rows, err := s.DB.Query(`SELECT ` + attachmentCols + ` FROM attachments ORDER BY created_at DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Attachment
	for rows.Next() {
		a, err := scanAttachment(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

func (s *Store) DeleteAttachment(id string) error {
	_, err := s.DB.Exec(`DELETE FROM attachments WHERE id = ?`, id)
	return err
}

// ---------- pipelines ----------

// PipelineInput carries all mutable pipeline fields. The recipe itself
// stays pkgbuilder-compatible; image, env, attachments, artifacts, cron and
// timeout are scheduling concerns owned by the pipeline.
type PipelineInput struct {
	Name           string
	RecipeID       string
	RunnerLabels   []string
	OCIImage       string
	Env            map[string]string
	Cron           string
	GitProvider    string
	WebhookSecret  string
	BranchFilter   string
	Attachments    []string
	Artifacts      []string
	TimeoutSeconds int
	Network        bool
	DepsInstall    string
	DepsCommand    string
	CreatedBy      string
}

func (in *PipelineInput) normalize() {
	if in.RunnerLabels == nil {
		in.RunnerLabels = []string{}
	}
	if in.Env == nil {
		in.Env = map[string]string{}
	}
	if in.Attachments == nil {
		in.Attachments = []string{}
	}
	if in.Artifacts == nil {
		in.Artifacts = []string{}
	}
	if in.TimeoutSeconds <= 0 {
		in.TimeoutSeconds = 6 * 3600
	}
	if in.DepsInstall == "" {
		in.DepsInstall = "none"
	}
	if in.DepsInstall == "none" {
		in.DepsCommand = ""
	}
}

func (s *Store) CreatePipeline(in PipelineInput) (*Pipeline, error) {
	in.normalize()
	lj, _ := json.Marshal(in.RunnerLabels)
	ej, _ := json.Marshal(in.Env)
	aj, _ := json.Marshal(in.Attachments)
	fj, _ := json.Marshal(in.Artifacts)
	p := &Pipeline{
		ID: newID(), Name: in.Name, RecipeID: in.RecipeID, RunnerLabels: in.RunnerLabels,
		OCIImage: in.OCIImage, Env: in.Env, Cron: in.Cron, GitProvider: in.GitProvider,
		WebhookSecret: in.WebhookSecret, BranchFilter: in.BranchFilter,
		Attachments: in.Attachments, Artifacts: in.Artifacts,
		TimeoutSeconds: in.TimeoutSeconds, Network: in.Network,
		DepsInstall: in.DepsInstall, DepsCommand: in.DepsCommand,
		CreatedBy: in.CreatedBy,
		CreatedAt: now(),
	}
	_, err := s.DB.Exec(`INSERT INTO pipelines (id, name, recipe_id, runner_labels, oci_image, env, cron,
		git_provider, webhook_secret, branch_filter, attachments, artifacts, timeout_seconds,
		network, deps_install, deps_command, created_by, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		p.ID, p.Name, p.RecipeID, string(lj), p.OCIImage, string(ej), p.Cron,
		p.GitProvider, p.WebhookSecret, p.BranchFilter, string(aj), string(fj),
		p.TimeoutSeconds, boolToInt(p.Network), p.DepsInstall, p.DepsCommand,
		p.CreatedBy, p.CreatedAt.UTC().Format(timeRFC3339Nano))
	if err != nil {
		return nil, err
	}
	return p, nil
}

func boolToInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

const pipelineCols = `id, name, recipe_id, runner_labels, oci_image, env, cron, git_provider, webhook_secret, branch_filter, attachments, artifacts, timeout_seconds, network, deps_install, deps_command, created_by, created_at`

func scanPipeline(row scanner) (*Pipeline, error) {
	var (
		p       Pipeline
		lj, ej  string
		aj, fj  string
		network int
		c       string
	)
	err := row.Scan(&p.ID, &p.Name, &p.RecipeID, &lj, &p.OCIImage, &ej, &p.Cron,
		&p.GitProvider, &p.WebhookSecret, &p.BranchFilter, &aj, &fj,
		&p.TimeoutSeconds, &network, &p.DepsInstall, &p.DepsCommand, &p.CreatedBy, &c)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	p.Network = network != 0
	_ = json.Unmarshal([]byte(lj), &p.RunnerLabels)
	_ = json.Unmarshal([]byte(ej), &p.Env)
	_ = json.Unmarshal([]byte(aj), &p.Attachments)
	_ = json.Unmarshal([]byte(fj), &p.Artifacts)
	if p.RunnerLabels == nil {
		p.RunnerLabels = []string{}
	}
	if p.Env == nil {
		p.Env = map[string]string{}
	}
	if p.Attachments == nil {
		p.Attachments = []string{}
	}
	if p.Artifacts == nil {
		p.Artifacts = []string{}
	}
	if p.TimeoutSeconds <= 0 {
		p.TimeoutSeconds = 6 * 3600
	}
	p.CreatedAt = parseTime(c)
	return &p, nil
}

func (s *Store) GetPipeline(id string) (*Pipeline, error) {
	return scanPipeline(s.DB.QueryRow(`SELECT `+pipelineCols+` FROM pipelines WHERE id = ?`, id))
}

func (s *Store) GetPipelineByWebhookSecret(secret string) (*Pipeline, error) {
	return scanPipeline(s.DB.QueryRow(`SELECT `+pipelineCols+` FROM pipelines WHERE webhook_secret = ?`, secret))
}

func (s *Store) ListPipelines() ([]*Pipeline, error) {
	rows, err := s.DB.Query(`SELECT ` + pipelineCols + ` FROM pipelines ORDER BY name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Pipeline
	for rows.Next() {
		p, err := scanPipeline(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func (s *Store) ListPipelinesByCron() ([]*Pipeline, error) {
	rows, err := s.DB.Query(`SELECT ` + pipelineCols + ` FROM pipelines WHERE cron <> ''`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Pipeline
	for rows.Next() {
		p, err := scanPipeline(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func (s *Store) DeletePipeline(id string) error {
	_, err := s.DB.Exec(`DELETE FROM pipelines WHERE id = ?`, id)
	return err
}
