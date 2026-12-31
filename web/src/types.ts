export interface User {
  id: string
  username: string
  role: 'admin' | 'maintainer' | 'developer' | 'viewer'
  auth_provider: 'builtin' | 'oidc'
  oidc_subject?: string
  disabled: boolean
  created_at: string
  updated_at: string
}

export interface Recipe {
  id: string
  name: string
  version: string
  description: string
  arch: string
  content?: string
  owner_id: string
  created_at: string
}

export interface Attachment {
  id: string
  sha256: string
  filename: string
  size: number
  created_at: string
}

export interface Pipeline {
  id: string
  name: string
  recipe_id: string
  runner_labels: string[] | null
  oci_image: string
  env: Record<string, string> | null
  cron: string
  git_provider: '' | 'github' | 'gitlab' | 'gitea'
  branch_filter: string
  attachments: string[] | null
  artifacts: string[] | null
  timeout_seconds: number
  network: boolean
  deps_install: 'none' | 'auto' | 'command'
  deps_command: string
  created_by: string
  created_at: string
}

export interface Job {
  id: string
  pipeline_id: string
  recipe_id: string
  recipe_version: string
  runner_id: string
  status:
    | 'queued'
    | 'assigned'
    | 'preparing'
    | 'running'
    | 'uploading'
    | 'success'
    | 'failed'
    | 'cancelled'
    | 'timeout'
    | 'lost'
  attempt: number
  error_msg: string
  params: Record<string, string> | null
  env: Record<string, string> | null
  created_by: string
  created_at: string
  started_at?: string
  finished_at?: string
  lease_expires_at?: string
  duration_seconds: number
  peak_memory_bytes: number
}

export interface JobLog {
  id?: string
  seq: number
  ts: string
  level: string
  stage: string
  line: string
}

export interface Artifact {
  id: string
  job_id: string
  path: string
  storage_key: string
  sha256: string
  size: number
  created_at: string
}

export interface Runner {
  id: string
  name: string
  labels: string[] | null
  arch: string
  capabilities: string[] | null
  status: 'online' | 'offline'
  last_heartbeat_at: string
  created_at: string
}

export interface PairToken {
  id: string
  label: string
  created_by: string
  created_at: string
  expires_at: string
  used_at?: string
  revoked_at?: string
}

export interface ValidationResult {
  valid: boolean
  errors: string[]
  warnings?: string[]
  name?: string
  version?: string
  arch?: string
}

export interface DashboardData {
  runners: { total: number; online: number; offline: number; items: Runner[] }
  jobs: { counts: Record<string, number>; queue: number; running: number; success_rate: number }
  recent_jobs: Job[]
}

export interface SettingsData {
  builtin_login_enabled: boolean
  oidc_enabled: boolean
  retention_days: number
  version: string
  lease_seconds: number
  heartbeat_seconds: number
  repo_publish_dir?: string
  repo_index_command?: string
  repo_public_url?: string
}

export interface StorageData {
  provider: string
  read: boolean
  write: boolean
  retention_days: number
  attachment_dir: string
  cleanup?: { deleted: number; scanned: number }
}

export interface SessionInfo {
  id: string
  created_at: string
  expires_at: string
  current?: boolean
}
