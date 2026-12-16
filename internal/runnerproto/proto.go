// Package runnerproto defines the JSON protocol exchanged between the
// Control Server and Runners. The runner always initiates requests
// (control plane pulls from the runner, never the other way around).
package runnerproto

import "time"

// RegisterRequest is sent once with a pairing token.
type RegisterRequest struct {
	PairToken    string   `json:"pair_token"`
	Name         string   `json:"name"`
	Labels       []string `json:"labels"`
	Capabilities []string `json:"capabilities"`
	Arch         string   `json:"arch"`
}

// RegisterResponse carries the long-term runner credential.
type RegisterResponse struct {
	RunnerID         string `json:"runner_id"`
	APIKey           string `json:"api_key"`
	HeartbeatSeconds int    `json:"heartbeat_seconds"`
	LeaseSeconds     int    `json:"lease_seconds"`
}

// HeartbeatRequest is sent periodically to prove liveness.
type HeartbeatRequest struct {
	RunningJobs []string `json:"running_jobs"`
}

// HeartbeatResponse may carry a cancel signal for running jobs.
type HeartbeatResponse struct {
	CancelJobs []string `json:"cancel_jobs"`
}

// PollRequest asks for a job. The server leases one matching job.
type PollRequest struct {
	// FreeSlots tells the server how many jobs the runner can accept.
	FreeSlots int `json:"free_slots"`
}

// PollResponse contains at most one job.
type PollResponse struct {
	Job *JobSpec `json:"job"`
	// RetryAfterSeconds hints when to poll again when no job is available.
	RetryAfterSeconds int `json:"retry_after_seconds"`
}

// AttachmentRef describes an attachment the runner must download and place.
type AttachmentRef struct {
	Name       string `json:"name"`
	Path       string `json:"path"`
	SHA256     string `json:"sha256"`
	Size       int64  `json:"size"`
	Required   bool   `json:"required"`
	Executable bool   `json:"executable"`
}

// JobSpec is everything a runner needs to execute a job.
type JobSpec struct {
	JobID       string            `json:"job_id"`
	PipelineID  string            `json:"pipeline_id"`
	Image       string            `json:"image"`
	Recipe      string            `json:"recipe"` // raw TOML, validated again by runner
	Env         map[string]string `json:"env"`
	Params      map[string]string `json:"params"`
	Attachments []AttachmentRef   `json:"attachments"`
	// Artifacts are workspace globs collected after a successful build.
	Artifacts []string `json:"artifacts,omitempty"`
	// CacheScope identifies the cache owner (the requesting user). The runner
	// mounts only that user's cache subdirectory, never a shared directory.
	CacheScope string `json:"cache_scope,omitempty"`
	// TimeoutSeconds is the overall job budget (0 = server default).
	TimeoutSeconds int `json:"timeout_seconds"`
	// Network allows the build container to reach the network. Required for
	// dependency installation from package repositories.
	Network bool `json:"network"`
	// DepsInstall is none, auto or command. auto installs the recipe's
	// [depends].build with the image's package manager; command runs
	// DepsCommand verbatim before the first build stage.
	DepsInstall string `json:"deps_install,omitempty"`
	DepsCommand string `json:"deps_command,omitempty"`
	// LeaseExpiresAt is informational; the server enforces the lease.
	LeaseExpiresAt time.Time `json:"lease_expires_at"`
}

// StatusRequest reports a job state transition.
type StatusRequest struct {
	Status string `json:"status"`
	Stage  string `json:"stage"`
	Error  string `json:"error"`
}

// LogLine is one captured output line.
type LogLine struct {
	Seq   int64  `json:"seq"`
	TS    string `json:"ts"`
	Level string `json:"level"`
	Stage string `json:"stage"`
	Line  string `json:"line"`
}

// LogBatch is a batch of log lines for one job.
type LogBatch struct {
	Lines []LogLine `json:"lines"`
}

// ArtifactMeta describes an uploaded artifact.
type ArtifactMeta struct {
	Path   string `json:"path"`
	SHA256 string `json:"sha256"`
	Size   int64  `json:"size"`
}

// CompleteRequest finalizes a job.
type CompleteRequest struct {
	Status    string         `json:"status"` // success|failed|cancelled|timeout
	Error     string         `json:"error"`
	Artifacts []ArtifactMeta `json:"artifacts"`
	// DurationSeconds is the wall-clock build duration reported by the runner.
	DurationSeconds float64 `json:"duration_seconds"`
	// PeakMemoryBytes is the highest observed container memory usage.
	PeakMemoryBytes int64 `json:"peak_memory_bytes"`
}

// ErrorResponse is the standard error body for runner endpoints.
type ErrorResponse struct {
	Error string `json:"error"`
}
