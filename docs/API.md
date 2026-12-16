# API 参考（/api/v1）

除特别说明外：

- 请求与响应均为 JSON（上传为 `multipart/form-data`，产物/日志下载为二进制）。
- 浏览器会话使用 Cookie `forgeci_session`（HttpOnly、SameSite=Lax、HTTPS 下 Secure）。
- 错误格式：`{"error": "...", "details": [...], "code": "..."}`；
  字段级验证错误放在 `details`。
- 角色：`viewer` < `developer` < `maintainer` < `admin`。

## 公开端点

| 方法 | 路径 | 说明 |
| --- | --- | --- |
| GET | `/api/v1/health` | `{"status":"ok","uptime_seconds":..,"version":".."}` |
| GET | `/api/v1/setup/status` | `initialized`、`builtin_enabled`、`oidc_enabled` |
| POST | `/api/v1/setup` | 首次创建管理员，仅当尚无用户时可用 |
| GET | `/api/v1/auth/config` | 登录方式（内建/OIDC） |
| POST | `/api/v1/auth/login` | `{"username","password"}` → `{"user":{...}}` + Cookie |
| POST | `/api/v1/auth/logout` | 清除会话 |
| GET | `/api/v1/auth/oidc/login` | 跳转身份提供方 |
| GET | `/api/v1/auth/oidc/callback` | OIDC 回调（state + nonce 校验） |

登录失败有速率限制；OIDC 配置错误时服务不会启动，也不会回退匿名访问。

## 当前用户

| 方法 | 路径 | 说明 |
| --- | --- | --- |
| GET | `/api/v1/auth/me` | 当前用户 |
| POST | `/api/v1/auth/password` | `{"old_password","new_password"}`；使其他会话失效 |
| GET | `/api/v1/auth/sessions` | 会话列表（`current` 标记） |
| DELETE | `/api/v1/auth/sessions/{id}` | 撤销自己的某个会话 |

## Dashboard

`GET /api/v1/dashboard` 返回：

```json
{
  "runners": {"total": 2, "online": 1, "offline": 1, "items": [ ... ]},
  "jobs": {"counts": {"success": 10, "failed": 1}, "queue": 0, "running": 1, "success_rate": 90.9},
  "recent_jobs": [ ... ]
}
```

## Recipe

| 方法 | 路径 | 权限 | 说明 |
| --- | --- | --- | --- |
| GET | `/recipes` | viewer | 列表（不含全文） |
| POST | `/recipes` | developer | `{"content":"<recipe.toml>"}` |
| POST | `/recipes/validate` | developer | 校验但不保存；返回 `validation{valid,errors}` |
| GET | `/recipes/{id}` | viewer | 含 `content` |
| PUT | `/recipes/{id}` | developer | 更新内容（名称/版本随内容变化） |
| DELETE | `/recipes/{id}` | developer | 删除 |

Recipe 为 pkgbuilder meta v2 兼容格式；创建时服务端解析并保存
`name/version/description/arch`。

## 附件

| 方法 | 路径 | 说明 |
| --- | --- | --- |
| GET | `/attachments` | 列表 |
| POST | `/attachments` | `multipart/form-data` 字段 `file`；按 SHA-256 去重 |
| GET | `/attachments/{id}` | 元数据 |
| GET | `/attachments/{id}/download` | 下载原始文件 |
| DELETE | `/attachments/{id}` | 若被 pipeline 引用返回 409 |

## Pipeline

| 方法 | 路径 | 权限 | 说明 |
| --- | --- | --- | --- |
| GET | `/pipelines` | viewer | 列表 |
| POST | `/pipelines` | maintainer | 创建 |
| GET | `/pipelines/{id}` | viewer | 详情 |
| PUT | `/pipelines/{id}` | maintainer | 更新 |
| DELETE | `/pipelines/{id}` | maintainer | 删除（历史构建保留） |
| POST | `/pipelines/{id}/run` | developer | 手动触发 → `{"job": ...}` |

创建请求：

```json
{
  "name": "kernel-6.12",
  "recipe_id": "uuid",
  "oci_image": "alpine:3.20",
  "runner_labels": ["linux", "x86_64"],
  "env": {"CFLAGS": "-O2"},
  "cron": "0 3 * * *",
  "git_provider": "github",
  "webhook_secret": "secret",
  "branch_filter": "main",
  "attachments": ["attachment-uuid"],
  "artifacts": ["out/*.tar.gz", "pkg/**/*.pkg.tar.*"],
  "timeout_seconds": 21600,
  "network": false,
  "deps_install": "none",
  "deps_command": ""
}
```

约束：`timeout_seconds` 30–604800；产物 glob 必须为 workspace 相对路径
（拒绝绝对路径、反斜杠、`..`、NUL）。

依赖安装字段：

- `deps_install`：`none`（默认）、`auto` 或 `command`。
- `auto` 由 Runner 用镜像的包管理器安装 recipe 的 `[depends].build`，必须
  `network = true`，否则返回 422。
- `command` 需要非空 `deps_command`（≤8192 字节），在第一个构建阶段前执行。
- `network`：允许构建容器联网；默认 false（`--network none`）。
- 这些字段在触发构建时快照进 job，后续修改 Pipeline 不影响已排队任务。

## Job / 日志 / 产物

| 方法 | 路径 | 说明 |
| --- | --- | --- |
| GET | `/jobs?status=&pipeline_id=&runner_id=&limit=&offset=` | 列表 |
| GET | `/jobs/{id}` | `{job, recipe, pipeline, runner, artifacts}` |
| POST | `/jobs/{id}/cancel` | 请求取消（Runner 心跳时执行） |
| GET | `/jobs/{id}/logs` | 历史日志（JSON 数组） |
| GET | `/jobs/{id}/logs/stream?after_seq=N` | SSE 实时/重放 |
| GET | `/jobs/{id}/logs/download` | 纯文本下载 |
| GET | `/jobs/{id}/artifacts` | 产物列表 |
| GET | `/artifacts/{id}/download` | 下载产物（流式） |

状态：`queued`、`assigned`、`preparing`、`running`、`uploading`、
`success`、`failed`、`cancelled`、`timeout`、`lost`。

SSE 帧：

```
event: message
data: {"seq":12,"ts":"2026-01-01T00:00:00Z","level":"info","stage":"build","line":"..."}

event: end
data: {"status":"success"}
```

`after_seq` 用于断线重连；终态后服务端发送 `end` 并关闭连接。

## Runner 管理（用户会话）

| 方法 | 路径 | 权限 | 说明 |
| --- | --- | --- | --- |
| GET | `/runners` | viewer | 列表与在线状态 |
| GET | `/runners/{id}` | viewer | 详情 |
| POST | `/runners/{id}/rotate` | maintainer | 返回一次性新 `api_key` |
| POST | `/runners/{id}/revoke` | maintainer | 立即使密钥失效并 requeue 任务 |
| DELETE | `/runners/{id}` | maintainer | 删除记录 |
| GET | `/pair-tokens` | maintainer | 配对令牌列表 |
| POST | `/pair-tokens` | maintainer | `{"label","expires_minutes"}` → 明文令牌仅返回一次 |
| DELETE | `/pair-tokens/{id}` | maintainer | 撤销未使用的令牌 |

## Runner 协议（Runner 主动调用）

注册使用一次性配对令牌；其余使用 `Authorization: Bearer frk_...`。

| 方法 | 路径 | 说明 |
| --- | --- | --- |
| POST | `/runner/register` | `pair_token`、`name`、`labels`、`arch`、`capabilities` → `runner_id`、`api_key` |
| POST | `/runner/heartbeat` | `running_jobs` → `cancel_jobs`；同时续约 Lease |
| POST | `/runner/poll` | `free_slots` → `job`（至多一个）或重试间隔 |
| POST | `/runner/jobs/{id}/status` | `status`、`stage`、`error` |
| POST | `/runner/jobs/{id}/logs` | `{"lines":[{seq,ts,level,stage,line}]}` |
| PUT | `/runner/jobs/{id}/artifacts` | 流式上传单个产物（`X-Artifact-Path`、`X-Artifact-SHA256`） |
| POST | `/runner/jobs/{id}/complete` | 终态、产物元数据、耗时、内存峰值 |
| GET | `/runner/attachments/{sha256}` | 下载附件（校验 SHA-256） |

服务端只允许任务当前持有者上报完成/状态，终态不可覆盖。
`JobSpec` 额外包含 `cache_scope`（用户 ID）、`network`、`deps_install` 与
`deps_command`。Runner 据此决定是否联网、是否先安装构建依赖以及是否允许
写容器 rootfs。

## Webhook

| 方法 | 路径 | 校验 |
| --- | --- | --- |
| POST | `/webhooks/github/{pipelineID}` | `X-Hub-Signature-256: sha256=<HMAC>` |
| POST | `/webhooks/gitlab/{pipelineID}` | `X-Gitlab-Token` |
| POST | `/webhooks/gitea/{pipelineID}` | `X-Gitea-Signature` / `X-Hub-Signature-256` |

- 每个 Pipeline 可配置独立 secret 与分支过滤。
- 事件按 provider + delivery ID（或 payload 哈希）去重，重复投递只触发一次。
- 签名错误返回 401；未启用的 provider 返回 404。

## 用户 / 设置

| 方法 | 路径 | 权限 | 说明 |
| --- | --- | --- | --- |
| GET | `/users` | admin | 用户列表 |
| POST | `/users` | admin | `{"username","password","role"}` |
| PATCH | `/users/{id}` | admin | 修改 `role` / `disabled` |
| DELETE | `/users/{id}` | admin | 删除（不能删除最后一个管理员） |
| GET | `/settings` | viewer | 版本、心跳/Lease、保留期、登录开关 |
| PUT | `/settings` | admin | 目前支持 `builtin_login_enabled`；未配置 OIDC 时禁止关闭 |
| GET | `/storage` | viewer | Provider、读写能力、保留期、附件目录 |
| POST | `/storage/cleanup` | admin | 按保留期清理过期产物 |

## 示例

```bash
BASE=http://127.0.0.1:8080

# 初始化 + 登录
curl -X POST $BASE/api/v1/setup -H 'Content-Type: application/json' \
  -d '{"username":"admin","password":"..."}'
curl -c jar -X POST $BASE/api/v1/auth/login -H 'Content-Type: application/json' \
  -d '{"username":"admin","password":"..."}'

# 触发构建
curl -b jar -X POST $BASE/api/v1/pipelines/$PIPELINE_ID/run

# 实时日志
curl -N -b jar "$BASE/api/v1/jobs/$JOB_ID/logs/stream?after_seq=0"
```
