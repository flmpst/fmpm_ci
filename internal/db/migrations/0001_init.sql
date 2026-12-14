-- ForgeCI initial schema.
-- Portable SQL: TEXT UUID primary keys and RFC3339Nano timestamps so the
-- same migration set works on SQLite and PostgreSQL.

CREATE TABLE IF NOT EXISTS users (
    id             TEXT PRIMARY KEY,
    username       TEXT NOT NULL UNIQUE,
    password_hash  TEXT NOT NULL DEFAULT '',
    role           TEXT NOT NULL DEFAULT 'developer',
    auth_provider  TEXT NOT NULL DEFAULT 'builtin',
    oidc_subject   TEXT NOT NULL DEFAULT '',
    disabled       INTEGER NOT NULL DEFAULT 0,
    created_at     TEXT NOT NULL,
    updated_at     TEXT NOT NULL
);
CREATE UNIQUE INDEX IF NOT EXISTS idx_users_oidc_subject
    ON users (oidc_subject) WHERE oidc_subject <> '';

CREATE TABLE IF NOT EXISTS sessions (
    id         TEXT PRIMARY KEY,
    user_id    TEXT NOT NULL,
    created_at TEXT NOT NULL,
    expires_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_sessions_user ON sessions (user_id);
CREATE INDEX IF NOT EXISTS idx_sessions_expires ON sessions (expires_at);

CREATE TABLE IF NOT EXISTS pair_tokens (
    id         TEXT PRIMARY KEY,
    token_hash TEXT NOT NULL UNIQUE,
    label      TEXT NOT NULL DEFAULT '',
    created_by TEXT NOT NULL,
    created_at TEXT NOT NULL,
    expires_at TEXT NOT NULL,
    used_at    TEXT,
    revoked_at TEXT
);

CREATE TABLE IF NOT EXISTS runners (
    id                TEXT PRIMARY KEY,
    name              TEXT NOT NULL UNIQUE,
    api_key_hash      TEXT NOT NULL UNIQUE,
    labels            TEXT NOT NULL DEFAULT '[]',
    arch              TEXT NOT NULL DEFAULT '',
    capabilities      TEXT NOT NULL DEFAULT '[]',
    status            TEXT NOT NULL DEFAULT 'offline',
    last_heartbeat_at TEXT NOT NULL DEFAULT '',
    created_at        TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS recipes (
    id          TEXT PRIMARY KEY,
    name        TEXT NOT NULL,
    version     TEXT NOT NULL,
    description TEXT NOT NULL DEFAULT '',
    arch        TEXT NOT NULL DEFAULT '',
    content     TEXT NOT NULL,
    owner_id    TEXT NOT NULL DEFAULT '',
    created_at  TEXT NOT NULL,
    UNIQUE (name, version)
);

CREATE TABLE IF NOT EXISTS attachments (
    id         TEXT PRIMARY KEY,
    sha256     TEXT NOT NULL UNIQUE,
    filename   TEXT NOT NULL DEFAULT '',
    size       INTEGER NOT NULL DEFAULT 0,
    created_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS pipelines (
    id             TEXT PRIMARY KEY,
    name           TEXT NOT NULL UNIQUE,
    recipe_id      TEXT NOT NULL,
    runner_labels  TEXT NOT NULL DEFAULT '[]',
    oci_image      TEXT NOT NULL DEFAULT '',
    env            TEXT NOT NULL DEFAULT '{}',
    cron           TEXT NOT NULL DEFAULT '',
    git_provider   TEXT NOT NULL DEFAULT '',
    webhook_secret TEXT NOT NULL DEFAULT '',
    branch_filter  TEXT NOT NULL DEFAULT '',
    created_by     TEXT NOT NULL DEFAULT '',
    created_at     TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_pipelines_recipe ON pipelines (recipe_id);
CREATE UNIQUE INDEX IF NOT EXISTS idx_pipelines_webhook_secret
    ON pipelines (webhook_secret) WHERE webhook_secret <> '';

CREATE TABLE IF NOT EXISTS jobs (
    id               TEXT PRIMARY KEY,
    pipeline_id      TEXT NOT NULL DEFAULT '',
    recipe_id        TEXT NOT NULL,
    recipe_version   TEXT NOT NULL DEFAULT '',
    runner_id        TEXT NOT NULL DEFAULT '',
    status           TEXT NOT NULL DEFAULT 'queued',
    attempt          INTEGER NOT NULL DEFAULT 0,
    error_msg        TEXT NOT NULL DEFAULT '',
    params           TEXT NOT NULL DEFAULT '{}',
    env              TEXT NOT NULL DEFAULT '{}',
    created_by       TEXT NOT NULL DEFAULT '',
    created_at       TEXT NOT NULL,
    started_at       TEXT,
    finished_at      TEXT,
    lease_expires_at TEXT
);
CREATE INDEX IF NOT EXISTS idx_jobs_status ON jobs (status);
CREATE INDEX IF NOT EXISTS idx_jobs_pipeline ON jobs (pipeline_id);
CREATE INDEX IF NOT EXISTS idx_jobs_runner ON jobs (runner_id);

CREATE TABLE IF NOT EXISTS job_logs (
    id     TEXT PRIMARY KEY,
    job_id TEXT NOT NULL,
    seq    INTEGER NOT NULL,
    ts     TEXT NOT NULL,
    level  TEXT NOT NULL DEFAULT 'info',
    stage  TEXT NOT NULL DEFAULT '',
    line   TEXT NOT NULL
);
CREATE UNIQUE INDEX IF NOT EXISTS idx_job_logs_job_seq ON job_logs (job_id, seq);
CREATE INDEX IF NOT EXISTS idx_job_logs_job ON job_logs (job_id);

CREATE TABLE IF NOT EXISTS job_artifacts (
    id          TEXT PRIMARY KEY,
    job_id      TEXT NOT NULL,
    path        TEXT NOT NULL,
    storage_key TEXT NOT NULL,
    sha256      TEXT NOT NULL DEFAULT '',
    size        INTEGER NOT NULL DEFAULT 0,
    created_at  TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_job_artifacts_job ON job_artifacts (job_id);

CREATE TABLE IF NOT EXISTS webhook_events (
    dedup_key   TEXT PRIMARY KEY,
    provider    TEXT NOT NULL DEFAULT '',
    received_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS settings (
    key   TEXT PRIMARY KEY,
    value TEXT NOT NULL
);