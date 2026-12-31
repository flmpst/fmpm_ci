// Package config loads ForgeCI server/runner configuration from TOML files
// with environment variable overrides.
package config

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	toml "github.com/pelletier/go-toml/v2"
)

// Server is the Control Server configuration.
type Server struct {
	Addr      string         `toml:"addr"`
	DataDir   string         `toml:"data_dir"`
	Database  DatabaseConfig `toml:"database"`
	LogLevel  string         `toml:"log_level"`
	PublicURL string         `toml:"public_url"`
	TLS       TLSConfig      `toml:"tls"`
	Artifacts ArtifactsCfg   `toml:"artifacts"`
	OIDC      *OIDCConfig    `toml:"oidc"`
	Webhook   WebhookCfg     `toml:"webhook"`
	Scheduler SchedulerCfg   `toml:"scheduler"`
}

// DatabaseConfig selects the backing store.
type DatabaseConfig struct {
	// Driver is one of "sqlite" (default) or "postgres".
	Driver string `toml:"driver"`
	// Path is the SQLite database file (driver=sqlite).
	Path string `toml:"path"`
	// DSN is used when driver=postgres.
	DSN string `toml:"dsn"`
	// MaxOpenConns / MaxIdleConns for postgres.
	MaxOpenConns int `toml:"max_open_conns"`
	MaxIdleConns int `toml:"max_idle_conns"`
}

// TLSConfig enables terminating TLS directly in the server process.
type TLSConfig struct {
	Enabled  bool   `toml:"enabled"`
	CertFile string `toml:"cert_file"`
	KeyFile  string `toml:"key_file"`
}

// ArtifactsCfg configures the default artifact storage.
type ArtifactsCfg struct {
	// Provider: "local" (default), "s3", "ftp", "http" (download-only mirror target).
	Provider string `toml:"provider"`
	// LocalDir is used by the local provider.
	LocalDir string `toml:"local_dir"`
	// RetentionDays deletes artifacts older than this (0 = keep forever).
	RetentionDays int `toml:"retention_days"`
	// Remote is an optional mirror replicated after local writes succeed.
	Remote *RemoteStorageCfg `toml:"remote"`
}

// RemoteStorageCfg configures the remote mirror provider.
type RemoteStorageCfg struct {
	// Provider: "http" (read-only), "ftp", "ftps", "s3".
	Provider string `toml:"provider"`
	// HTTP settings (download-only).
	URL string `toml:"url"`
	// FTP settings.
	FTPAddress  string `toml:"ftp_address"`
	FTPUser     string `toml:"ftp_user"`
	FTPPassword string `toml:"ftp_password"`
	FTPBasePath string `toml:"ftp_base_path"`
	FTPInsecure bool   `toml:"ftp_insecure"`
	// S3 settings.
	S3Endpoint  string `toml:"s3_endpoint"`
	S3Region    string `toml:"s3_region"`
	S3Bucket    string `toml:"s3_bucket"`
	S3Prefix    string `toml:"s3_prefix"`
	S3AccessKey string `toml:"s3_access_key"`
	S3SecretKey string `toml:"s3_secret_key"`
	S3PathStyle bool   `toml:"s3_path_style"`
}

// OIDCConfig enables OpenID Connect login. A misconfigured OIDC section
// must never silently fall back to anonymous access; Load validates it.
type OIDCConfig struct {
	IssuerURL    string   `toml:"issuer_url"`
	ClientID     string   `toml:"client_id"`
	ClientSecret string   `toml:"client_secret"`
	RedirectURL  string   `toml:"redirect_url"`
	Scopes       []string `toml:"scopes"`
	UsernameKey  string   `toml:"username_key"`
	GroupsKey    string   `toml:"groups_key"`
	// AllowedDomains restricts logins to users whose email ends with one of
	// these domains (optional).
	AllowedDomains []string `toml:"allowed_domains"`
	// AllowSignup grants a role to first-time OIDC logins.
	AllowSignup bool `toml:"allow_signup"`
	// DefaultRole is assigned to first-time OIDC logins when no role mapping
	// matches. It may be viewer or developer (never admin/maintainer).
	DefaultRole string `toml:"default_role"`
	// RoleMapping maps identity-provider groups to ForgeCI roles. The highest
	// matching role wins on every login, so removing a user from a group
	// demotes them again on their next sign-in. Manually assigned roles are
	// left alone for users that match no group.
	RoleMapping map[string]string `toml:"role_mapping"`
}

// WebhookCfg holds global webhook settings.
type WebhookCfg struct {
	// Secret prefixes per provider can also be defined per-pipeline.
	Enabled bool `toml:"enabled"`
}

// SchedulerCfg tunes the control-plane scheduler.
type SchedulerCfg struct {
	// LeaseSeconds is how long a runner may hold a job lease.
	LeaseSeconds int `toml:"lease_seconds"`
	// HeartbeatSeconds expected between runner heartbeats.
	HeartbeatSeconds int `toml:"heartbeat_seconds"`
	// RunnerOfflineAfterSeconds marks a runner offline after silence.
	RunnerOfflineAfterSeconds int `toml:"runner_offline_after_seconds"`
	// QueuePollSeconds is how often the scheduler looks for assignable jobs.
	QueuePollSeconds int `toml:"queue_poll_seconds"`
}

// Runner is the Runner (forgerun) configuration.
type Runner struct {
	ControlURL   string   `toml:"control_url"`
	APIKey       string   `toml:"api_key"` // optional; normally persisted in the state file after pairing
	PairToken    string   `toml:"pair_token"`
	Labels       []string `toml:"labels"`
	Arch         string   `toml:"arch"`
	Capabilities []string `toml:"capabilities"`
	Workdir      string   `toml:"workdir"`
	StateFile    string   `toml:"state_file"`
	// CacheDir holds per-user build caches that are mounted at /cache in the
	// build container. Each user gets an isolated subdirectory. Defaults to
	// <workdir>/cache.
	CacheDir          string          `toml:"cache_dir"`
	CacheDisabled     bool            `toml:"cache_disabled"`
	MaxParallel       int             `toml:"max_parallel"`
	Name              string          `toml:"name"`
	OCI               RunnerOCIConfig `toml:"oci"`
	PollSeconds       int             `toml:"poll_seconds"`
	HeartbeatSeconds  int             `toml:"heartbeat_seconds"`
	JobTimeoutSeconds int             `toml:"job_timeout_seconds"`
	LogLevel          string          `toml:"log_level"`
	TLS               RunnerTLS       `toml:"tls"`
}

// RunnerTLS configures HTTPS verification for the runner client.
type RunnerTLS struct {
	Insecure bool   `toml:"insecure"`
	CAFile   string `toml:"ca_file"`
}

// RunnerOCIConfig selects the OCI runtime used by the runner.
type RunnerOCIConfig struct {
	// Runtime is "podman" (default), "docker", "bwrap", "nspawn", or "host" ("local").
	Runtime string `toml:"runtime"`
	// PodmanSocket / DockerSocket override the CLI auto-discovery.
	PodmanSocket string `toml:"podman_socket"`
	DockerSocket string `toml:"docker_socket"`
	// Images to pull in advance (optional warm list).
	WarmImages []string `toml:"warm_images"`
	// Resource limits for build containers.
	CPUs      float64 `toml:"cpus"`
	MemoryMB  int     `toml:"memory_mb"`
	PidsLimit int     `toml:"pids_limit"`
	// Network allows build containers to reach the network. Defaults to
	// false (--network none); enable only when the pipeline needs it.
	Network bool `toml:"network"`
	// Privileged must remain false; it exists only to make the security
	// posture explicit in configuration reviews.
	Privileged bool `toml:"privileged"`
}

const (
	DefaultAddr        = ":8443"
	DefaultDataDir     = "data"
	DefaultSQLitePath  = "data/forgeci.db"
	DefaultWorkdir     = "/var/lib/forgeci-runner/work"
	DefaultMaxParallel = 2
	DefaultPollSeconds = 5
)

// LoadServer reads a TOML config file and applies FORGECI_* env overrides.
// A missing file is acceptable (defaults apply) as long as env vars provide
// the database settings when needed.
func LoadServer(path string) (*Server, error) {
	cfg := &Server{
		Addr:      DefaultAddr,
		DataDir:   DefaultDataDir,
		LogLevel:  "info",
		Artifacts: ArtifactsCfg{Provider: "local", LocalDir: "data/artifacts", RetentionDays: 90},
		Scheduler: SchedulerCfg{
			LeaseSeconds:              300,
			HeartbeatSeconds:          15,
			RunnerOfflineAfterSeconds: 60,
			QueuePollSeconds:          2,
		},
	}
	cfg.Database.Driver = "sqlite"
	cfg.Database.Path = DefaultSQLitePath
	cfg.Database.MaxOpenConns = 10
	cfg.Database.MaxIdleConns = 5

	if path != "" {
		b, err := os.ReadFile(path)
		if err != nil {
			if !os.IsNotExist(err) {
				return nil, fmt.Errorf("read config %s: %w", path, err)
			}
		} else if err := toml.Unmarshal(b, cfg); err != nil {
			return nil, fmt.Errorf("parse config %s: %w", path, err)
		}
	}
	applyEnvServer(cfg)
	if err := cfg.validate(); err != nil {
		return nil, err
	}
	return cfg, nil
}

func applyEnvServer(cfg *Server) {
	envStr("FORGECI_ADDR", &cfg.Addr)
	envStr("FORGECI_DATA_DIR", &cfg.DataDir)
	envStr("FORGECI_DB_DRIVER", &cfg.Database.Driver)
	envStr("FORGECI_DB_PATH", &cfg.Database.Path)
	envStr("FORGECI_DB_DSN", &cfg.Database.DSN)
	envStr("FORGECI_LOG_LEVEL", &cfg.LogLevel)
	envStr("FORGECI_PUBLIC_URL", &cfg.PublicURL)
	if v, ok := os.LookupEnv("FORGECI_OIDC_ISSUER_URL"); ok {
		if cfg.OIDC == nil {
			cfg.OIDC = &OIDCConfig{}
		}
		cfg.OIDC.IssuerURL = v
	}
	if v, ok := os.LookupEnv("FORGECI_OIDC_CLIENT_ID"); ok {
		if cfg.OIDC == nil {
			cfg.OIDC = &OIDCConfig{}
		}
		cfg.OIDC.ClientID = v
	}
	if v, ok := os.LookupEnv("FORGECI_OIDC_CLIENT_SECRET"); ok {
		if cfg.OIDC == nil {
			cfg.OIDC = &OIDCConfig{}
		}
		cfg.OIDC.ClientSecret = v
	}
	envInt("FORGECI_SCHEDULER_LEASE_SECONDS", &cfg.Scheduler.LeaseSeconds)
	envInt("FORGECI_SCHEDULER_RUNNER_OFFLINE_AFTER_SECONDS", &cfg.Scheduler.RunnerOfflineAfterSeconds)
	envStr("FORGECI_STORAGE_DIR", &cfg.Artifacts.LocalDir)
	if v, ok := os.LookupEnv("FORGECI_STORAGE_REMOTE_PROVIDER"); ok && v != "" {
		if cfg.Artifacts.Remote == nil {
			cfg.Artifacts.Remote = &RemoteStorageCfg{}
		}
		cfg.Artifacts.Remote.Provider = v
	}
	if r := cfg.Artifacts.Remote; r != nil {
		envStr("FORGECI_S3_ACCESS_KEY", &r.S3AccessKey)
		envStr("FORGECI_S3_SECRET_KEY", &r.S3SecretKey)
		envStr("FORGECI_FTP_PASSWORD", &r.FTPPassword)
	}
}

func (c *Server) validate() error {
	switch c.Database.Driver {
	case "", "sqlite":
		c.Database.Driver = "sqlite"
		if c.Database.Path == "" {
			c.Database.Path = DefaultSQLitePath
		}
	case "postgres":
		if c.Database.DSN == "" {
			return fmt.Errorf("database.dsn is required for postgres driver")
		}
	default:
		return fmt.Errorf("unsupported database driver %q (want sqlite|postgres)", c.Database.Driver)
	}
	if c.OIDC != nil {
		// Misconfigured OIDC must fail loudly rather than degrade to
		// anonymous access.
		if c.OIDC.IssuerURL == "" || c.OIDC.ClientID == "" {
			return fmt.Errorf("oidc section is present but issuer_url/client_id are empty")
		}
		if len(c.OIDC.Scopes) == 0 {
			c.OIDC.Scopes = []string{"openid", "profile", "email"}
		}
		if c.OIDC.UsernameKey == "" {
			c.OIDC.UsernameKey = "preferred_username"
		}
		if c.OIDC.GroupsKey == "" {
			c.OIDC.GroupsKey = "groups"
		}
		if c.OIDC.DefaultRole == "" {
			c.OIDC.DefaultRole = "developer"
		}
		if c.OIDC.DefaultRole != "viewer" && c.OIDC.DefaultRole != "developer" {
			return fmt.Errorf("oidc.default_role must be viewer or developer (got %q)", c.OIDC.DefaultRole)
		}
		for group, role := range c.OIDC.RoleMapping {
			switch role {
			case "viewer", "developer", "maintainer", "admin":
			default:
				return fmt.Errorf("oidc.role_mapping[%q]: unknown role %q", group, role)
			}
		}
	}
	if c.Scheduler.LeaseSeconds <= 0 {
		c.Scheduler.LeaseSeconds = 300
	}
	if c.Scheduler.HeartbeatSeconds <= 0 {
		c.Scheduler.HeartbeatSeconds = 15
	}
	if c.Scheduler.RunnerOfflineAfterSeconds <= 0 {
		c.Scheduler.RunnerOfflineAfterSeconds = 60
	}
	if c.Scheduler.QueuePollSeconds <= 0 {
		c.Scheduler.QueuePollSeconds = 2
	}

	switch c.Artifacts.Provider {
	case "", "local", "s3", "ftp", "ftps":
		if c.Artifacts.Provider == "" {
			c.Artifacts.Provider = "local"
		}
	case "http":
		return fmt.Errorf("artifacts.provider cannot be http: plain HTTP storage is read-only and cannot be the primary artifact store")
	default:
		return fmt.Errorf("unsupported artifacts.provider %q", c.Artifacts.Provider)
	}
	if c.Artifacts.LocalDir == "" {
		c.Artifacts.LocalDir = filepath.Join(c.DataDir, "artifacts")
	}
	if r := c.Artifacts.Remote; r != nil {
		switch r.Provider {
		case "http":
			if r.URL == "" {
				return fmt.Errorf("artifacts.remote: url is required for http mirror")
			}
		case "ftp", "ftps":
			if r.FTPAddress == "" {
				return fmt.Errorf("artifacts.remote: ftp_address is required for %s mirror", r.Provider)
			}
			if r.Provider == "ftps" {
				c.Artifacts.Remote.Provider = "ftps"
			}
		case "s3":
			if r.S3Bucket == "" {
				return fmt.Errorf("artifacts.remote: s3_bucket is required for s3 mirror")
			}
		default:
			return fmt.Errorf("unsupported artifacts.remote.provider %q (want http|ftp|ftps|s3)", r.Provider)
		}
	}
	return nil
}

// LoadRunner reads runner config and applies FORGERUN_* env overrides.
func LoadRunner(path string) (*Runner, error) {
	cfg := &Runner{
		Arch:              "amd64",
		Workdir:           DefaultWorkdir,
		MaxParallel:       DefaultMaxParallel,
		PollSeconds:       DefaultPollSeconds,
		HeartbeatSeconds:  15,
		JobTimeoutSeconds: 6 * 3600,
		LogLevel:          "info",
	}
	cfg.OCI.Runtime = "podman"
	cfg.OCI.CPUs = 2
	cfg.OCI.MemoryMB = 2048
	cfg.OCI.PidsLimit = 512
	if path != "" {
		b, err := os.ReadFile(path)
		if err != nil {
			if !os.IsNotExist(err) {
				return nil, fmt.Errorf("read runner config: %w", err)
			}
		} else if err := toml.Unmarshal(b, cfg); err != nil {
			return nil, fmt.Errorf("parse runner config: %w", err)
		}
	}
	envStr("FORGERUN_CONTROL_URL", &cfg.ControlURL)
	envStr("FORGERUN_API_KEY", &cfg.APIKey)
	envStr("FORGERUN_PAIR_TOKEN", &cfg.PairToken)
	envStr("FORGERUN_ARCH", &cfg.Arch)
	envStr("FORGERUN_WORKDIR", &cfg.Workdir)
	envStr("FORGERUN_NAME", &cfg.Name)
	envStr("FORGERUN_STATE_FILE", &cfg.StateFile)
	envStr("FORGERUN_CACHE_DIR", &cfg.CacheDir)
	envBool("FORGERUN_CACHE_DISABLED", &cfg.CacheDisabled)
	envInt("FORGERUN_MAX_PARALLEL", &cfg.MaxParallel)
	envInt("FORGERUN_POLL_SECONDS", &cfg.PollSeconds)
	envInt("FORGERUN_HEARTBEAT_SECONDS", &cfg.HeartbeatSeconds)
	envStr("FORGERUN_RUNTIME", &cfg.OCI.Runtime)
	envInt("FORGERUN_MEMORY_MB", &cfg.OCI.MemoryMB)
	envInt("FORGERUN_PIDS_LIMIT", &cfg.OCI.PidsLimit)
	envBool("FORGERUN_NETWORK", &cfg.OCI.Network)

	if cfg.ControlURL == "" {
		return nil, fmt.Errorf("control_url is required")
	}
	if !strings.HasPrefix(cfg.ControlURL, "http://") && !strings.HasPrefix(cfg.ControlURL, "https://") {
		return nil, fmt.Errorf("control_url must start with http:// or https://")
	}
	cfg.ControlURL = strings.TrimSuffix(cfg.ControlURL, "/")
	if cfg.APIKey == "" && cfg.PairToken == "" {
		// A previously paired runner can load its key from the state file.
		// LoadRunner only validates static config; the runner checks the
		// state file at startup.
	}
	if cfg.MaxParallel <= 0 {
		cfg.MaxParallel = DefaultMaxParallel
	}
	if cfg.PollSeconds <= 0 {
		cfg.PollSeconds = DefaultPollSeconds
	}
	if cfg.HeartbeatSeconds <= 0 {
		cfg.HeartbeatSeconds = 15
	}
	if cfg.JobTimeoutSeconds <= 0 {
		cfg.JobTimeoutSeconds = 6 * 3600
	}
	if cfg.Name == "" {
		host, _ := os.Hostname()
		cfg.Name = sanitizeRunnerName(host)
	}
	if cfg.StateFile == "" {
		cfg.StateFile = filepath.Join(cfg.Workdir, "runner-state.json")
	}
	if cfg.CacheDir == "" {
		cfg.CacheDir = filepath.Join(cfg.Workdir, "cache")
	}
	if cfg.OCI.CPUs <= 0 {
		cfg.OCI.CPUs = 2
	}
	if cfg.OCI.MemoryMB <= 0 {
		cfg.OCI.MemoryMB = 2048
	}
	if cfg.OCI.PidsLimit <= 0 {
		cfg.OCI.PidsLimit = 512
	}
	switch cfg.OCI.Runtime {
	case "", "podman", "docker", "bwrap", "nspawn", "host", "local":
		if cfg.OCI.Runtime == "" {
			cfg.OCI.Runtime = "podman"
		} else if cfg.OCI.Runtime == "local" {
			cfg.OCI.Runtime = "host"
		}
	default:
		return nil, fmt.Errorf("unsupported oci runtime %q (want podman|docker|bwrap|nspawn|host)", cfg.OCI.Runtime)
	}
	if cfg.OCI.Privileged {
		return nil, fmt.Errorf("oci.privileged is not supported: build containers are never privileged")
	}
	return cfg, nil
}

func sanitizeRunnerName(s string) string {
	var b strings.Builder
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '.' || r == '_' || r == '-' {
			b.WriteRune(r)
		}
	}
	out := strings.Trim(b.String(), ".-_")
	if len(out) < 2 {
		return "runner-" + out
	}
	if len(out) > 63 {
		out = out[:63]
	}
	return out
}

func envStr(key string, dst *string) {
	if v, ok := os.LookupEnv(key); ok && v != "" {
		*dst = v
	}
}

func envInt(key string, dst *int) {
	if v, ok := os.LookupEnv(key); ok && v != "" {
		var n int
		if _, err := fmt.Sscanf(v, "%d", &n); err == nil {
			*dst = n
		}
	}
}

func envBool(key string, dst *bool) {
	if v, ok := os.LookupEnv(key); ok && v != "" {
		switch strings.ToLower(strings.TrimSpace(v)) {
		case "1", "true", "yes", "on":
			*dst = true
		case "0", "false", "no", "off":
			*dst = false
		}
	}
}

// LeaseDuration exposes the scheduler lease as a duration.
func (c *Server) LeaseDuration() time.Duration {
	return time.Duration(c.Scheduler.LeaseSeconds) * time.Second
}

// HeartbeatInterval exposes the expected runner heartbeat interval.
func (c *Server) HeartbeatInterval() time.Duration {
	return time.Duration(c.Scheduler.HeartbeatSeconds) * time.Second
}

// RunnerOfflineAfter exposes the runner offline detection window.
func (c *Server) RunnerOfflineAfter() time.Duration {
	return time.Duration(c.Scheduler.RunnerOfflineAfterSeconds) * time.Second
}
