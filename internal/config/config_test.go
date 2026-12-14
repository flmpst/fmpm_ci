package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLoadServerDefaults(t *testing.T) {
	cfg, err := LoadServer("")
	if err != nil {
		t.Fatalf("LoadServer: %v", err)
	}
	if cfg.Database.Driver != "sqlite" {
		t.Errorf("default driver = %q, want sqlite", cfg.Database.Driver)
	}
	if cfg.Scheduler.LeaseSeconds != 300 {
		t.Errorf("default lease = %d, want 300", cfg.Scheduler.LeaseSeconds)
	}
	if cfg.OIDC != nil {
		t.Errorf("oidc should default to nil")
	}
}

func TestLoadServerTOML(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "server.toml")
	os.WriteFile(p, []byte(`
addr = "127.0.0.1:9000"
data_dir = "/tmp/fcdata"

[database]
driver = "postgres"
dsn = "postgres://localhost/fc"

[oidc]
issuer_url = "https://id.example.com"
client_id = "forgeci"
`), 0o644)

	cfg, err := LoadServer(p)
	if err != nil {
		t.Fatalf("LoadServer: %v", err)
	}
	if cfg.Addr != "127.0.0.1:9000" {
		t.Errorf("addr = %q", cfg.Addr)
	}
	if cfg.Database.Driver != "postgres" || cfg.Database.DSN == "" {
		t.Errorf("db not loaded: %+v", cfg.Database)
	}
	if cfg.OIDC == nil || cfg.OIDC.ClientID != "forgeci" {
		t.Errorf("oidc not loaded")
	}
	if len(cfg.OIDC.Scopes) == 0 {
		t.Errorf("oidc scopes should default")
	}
}

func TestLoadServerEnvOverride(t *testing.T) {
	t.Setenv("FORGECI_ADDR", "0.0.0.0:7777")
	cfg, err := LoadServer("")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Addr != "0.0.0.0:7777" {
		t.Errorf("env override failed: %q", cfg.Addr)
	}
}

func TestLoadServerOIDCMisconfigFails(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "server.toml")
	os.WriteFile(p, []byte(`
[oidc]
client_id = "x"
`), 0o644)
	if _, err := LoadServer(p); err == nil {
		t.Fatal("expected error for incomplete oidc config")
	}
}

func TestLoadServerPostgresNeedsDSN(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "server.toml")
	os.WriteFile(p, []byte(`
[database]
driver = "postgres"
`), 0o644)
	if _, err := LoadServer(p); err == nil {
		t.Fatal("expected error for postgres without dsn")
	}
}

func TestOIDCRoleMappingDefaultsAndValidation(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "server.toml")
	os.WriteFile(p, []byte(`
[oidc]
issuer_url = "https://id.example.com"
client_id = "forgeci"
`), 0o644)
	cfg, err := LoadServer(p)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.OIDC.DefaultRole != "developer" || cfg.OIDC.GroupsKey != "groups" {
		t.Errorf("OIDC defaults not applied: %+v", cfg.OIDC)
	}

	os.WriteFile(p, []byte(`
[oidc]
issuer_url = "https://id.example.com"
client_id = "forgeci"
default_role = "admin"
`), 0o644)
	if _, err := LoadServer(p); err == nil {
		t.Error("expected default_role=admin to be rejected")
	}

	os.WriteFile(p, []byte(`
[oidc]
issuer_url = "https://id.example.com"
client_id = "forgeci"
[oidc.role_mapping]
ci-admins = "superuser"
`), 0o644)
	if _, err := LoadServer(p); err == nil {
		t.Error("expected unknown mapped role to be rejected")
	}
}

func TestLoadRunnerCacheDefaults(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "runner.toml")
	os.WriteFile(p, []byte(`
control_url = "https://ci.example.com"
workdir = "`+filepath.ToSlash(dir)+`/work"
`), 0o644)
	cfg, err := LoadRunner(p)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.CacheDir != filepath.Join(dir, "work", "cache") {
		t.Errorf("cache dir = %q", cfg.CacheDir)
	}
	if cfg.CacheDisabled {
		t.Error("cache should be enabled by default")
	}
}

func TestLoadRunner(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "runner.toml")
	os.WriteFile(p, []byte(`
control_url = "https://ci.example.com"
pair_token = "tok"
labels = ["linux", "x86_64"]
max_parallel = 4
`), 0o644)
	cfg, err := LoadRunner(p)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.MaxParallel != 4 || cfg.OCI.Runtime != "podman" || cfg.PollSeconds != DefaultPollSeconds {
		t.Errorf("bad runner cfg: %+v", cfg)
	}
}

func TestLoadRunnerValidation(t *testing.T) {
	if _, err := LoadRunner(""); err == nil {
		t.Error("expected error without control_url")
	}
	dir := t.TempDir()
	p := filepath.Join(dir, "r.toml")
	os.WriteFile(p, []byte(`control_url = "ci.example.com"`), 0o644)
	if _, err := LoadRunner(p); err == nil {
		t.Error("expected error for schemeless control_url")
	}
	os.WriteFile(p, []byte(`control_url = "http://x"
oci.runtime = "runc"`), 0o644)
	if _, err := LoadRunner(p); err == nil {
		t.Error("expected error for unsupported runtime")
	}
	// No pair token/api key is fine when a state file holds a previous
	// pairing; the runner enforces pairing at startup.
	os.WriteFile(p, []byte(`control_url = "http://x"`), 0o644)
	if _, err := LoadRunner(p); err != nil {
		t.Errorf("expected config without credentials to load: %v", err)
	}
	os.WriteFile(p, []byte(`control_url = "http://x"
[oci]
privileged = true`), 0o644)
	if _, err := LoadRunner(p); err == nil {
		t.Error("privileged containers must be rejected")
	}
}
