package db

import (
	"time"
)

// Job lifecycle states.
const (
	JobQueued    = "queued"    // accepted, waiting for a runner
	JobAssigned  = "assigned"  // leased to a runner, not yet started
	JobPreparing = "preparing" // runner is setting up workspace/container
	JobRunning   = "running"   // build commands are executing
	JobUploading = "uploading" // runner is uploading artifacts
	JobSuccess   = "success"
	JobFailed    = "failed"
	JobCancelled = "cancelled"
	JobTimeout   = "timeout"
	JobLost      = "lost" // lease expired, runner unresponsive
)

// TerminalStates are states from which a job never transitions again.
var TerminalStates = map[string]bool{
	JobSuccess:   true,
	JobFailed:    true,
	JobCancelled: true,
	JobTimeout:   true,
	JobLost:      true,
}

// Roles for RBAC, in increasing privilege order.
const (
	RoleViewer     = "viewer"
	RoleDeveloper  = "developer"
	RoleMaintainer = "maintainer"
	RoleAdmin      = "admin"
)

// Auth providers.
const (
	AuthProviderBuiltin = "builtin"
	AuthProviderOIDC    = "oidc"
)

// Runner states.
const (
	RunnerOnline  = "online"
	RunnerOffline = "offline"
)

// User is a browser login identity.
type User struct {
	ID           string    `json:"id"`
	Username     string    `json:"username"`
	PasswordHash string    `json:"-"` // never serialized
	Role         string    `json:"role"`
	AuthProvider string    `json:"auth_provider"`
	OIDCSubject  string    `json:"oidc_subject,omitempty"`
	Disabled     bool      `json:"disabled"`
	CreatedAt    time.Time `json:"created_at"`
	UpdatedAt    time.Time `json:"updated_at"`
}

// Session is a browser session.
type Session struct {
	ID        string    `json:"id"`
	UserID    string    `json:"user_id"`
	CreatedAt time.Time `json:"created_at"`
	ExpiresAt time.Time `json:"expires_at"`
}

// PairToken is a single-use runner pairing token (hash stored at rest).
type PairToken struct {
	ID        string     `json:"id"`
	TokenHash string     `json:"-"`
	Label     string     `json:"label"`
	CreatedBy string     `json:"created_by"`
	CreatedAt time.Time  `json:"created_at"`
	ExpiresAt time.Time  `json:"expires_at"`
	UsedAt    *time.Time `json:"used_at,omitempty"`
	RevokedAt *time.Time `json:"revoked_at,omitempty"`
}

// Runner is a registered build runner.
type Runner struct {
	ID              string    `json:"id"`
	Name            string    `json:"name"`
	APIKeyHash      string    `json:"-"`
	Labels          []string  `json:"labels"`
	Arch            string    `json:"arch"`
	Capabilities    []string  `json:"capabilities"`
	Status          string    `json:"status"`
	LastHeartbeatAt time.Time `json:"last_heartbeat_at"`
	CreatedAt       time.Time `json:"created_at"`
}

// Recipe history row. Content is the pkgbuilder-format recipe.toml.
type Recipe struct {
	ID          string    `json:"id"`
	Name        string    `json:"name"`
	Version     string    `json:"version"`
	Description string    `json:"description"`
	Arch        string    `json:"arch"`
	Content     string    `json:"content,omitempty"`
	OwnerID     string    `json:"owner_id"`
	CreatedAt   time.Time `json:"created_at"`
}

// Attachment metadata; content is content-addressed on disk by SHA256.
type Attachment struct {
	ID        string    `json:"id"`
	SHA256    string    `json:"sha256"`
	Filename  string    `json:"filename"`
	Size      int64     `json:"size"`
	CreatedAt time.Time `json:"created_at"`
}

// Pipeline binds a recipe version to scheduling and execution settings.
type Pipeline struct {
	ID             string            `json:"id"`
	Name           string            `json:"name"`
	RecipeID       string            `json:"recipe_id"`
	RunnerLabels   []string          `json:"runner_labels"`
	OCIImage       string            `json:"oci_image"`
	Env            map[string]string `json:"env"`
	Cron           string            `json:"cron"`
	GitProvider    string            `json:"git_provider"`
	WebhookSecret  string            `json:"-"`
	BranchFilter   string            `json:"branch_filter"`
	Attachments    []string          `json:"attachments"`
	Artifacts      []string          `json:"artifacts"`
	TimeoutSeconds int               `json:"timeout_seconds"`
	// Network allows the build container to use the network. Build
	// dependency installation needs it; plain builds should keep it off.
	Network bool `json:"network"`
	// DepsInstall is none, auto (install [depends].build with the image's
	// package manager) or command (run DepsCommand).
	DepsInstall string    `json:"deps_install"`
	DepsCommand string    `json:"deps_command"`
	CreatedBy   string    `json:"created_by"`
	CreatedAt   time.Time `json:"created_at"`
}

// Job is one build execution.
type Job struct {
	ID              string            `json:"id"`
	PipelineID      string            `json:"pipeline_id"`
	RecipeID        string            `json:"recipe_id"`
	RecipeVersion   string            `json:"recipe_version"`
	RunnerID        string            `json:"runner_id"`
	Status          string            `json:"status"`
	Attempt         int               `json:"attempt"`
	ErrorMsg        string            `json:"error_msg"`
	Params          map[string]string `json:"params"`
	Env             map[string]string `json:"env"`
	CreatedBy       string            `json:"created_by"`
	CreatedAt       time.Time         `json:"created_at"`
	StartedAt       *time.Time        `json:"started_at,omitempty"`
	FinishedAt      *time.Time        `json:"finished_at,omitempty"`
	LeaseExpiresAt  *time.Time        `json:"lease_expires_at,omitempty"`
	DurationSeconds float64           `json:"duration_seconds"`
	PeakMemoryBytes int64             `json:"peak_memory_bytes"`
}

// JobLog is one persisted output line.
type JobLog struct {
	ID    string    `json:"id"`
	JobID string    `json:"job_id"`
	Seq   int64     `json:"seq"`
	TS    time.Time `json:"ts"`
	Level string    `json:"level"`
	Stage string    `json:"stage"`
	Line  string    `json:"line"`
}

// Artifact is an uploaded build output.
type Artifact struct {
	ID         string    `json:"id"`
	JobID      string    `json:"job_id"`
	Path       string    `json:"path"`
	StorageKey string    `json:"storage_key"`
	SHA256     string    `json:"sha256"`
	Size       int64     `json:"size"`
	CreatedAt  time.Time `json:"created_at"`
}

func nowRFC3339() string { return time.Now().UTC().Format(timeRFC3339Nano) }

// now returns the current UTC time.
func now() time.Time { return time.Now().UTC() }

const timeRFC3339Nano = time.RFC3339Nano

func parseTime(s string) time.Time {
	if s == "" {
		return time.Time{}
	}
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		return time.Time{}
	}
	return t
}
