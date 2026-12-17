# 架构

## 组件

```
┌──────────────────────────── forgecid（单二进制） ───────────────────────────┐
│  Vue 3 前端（go:embed）                                                     │
│  REST /api/v1 + SSE /api/v1/jobs/{id}/logs/stream                          │
│  认证会话 · RBAC · OIDC · Webhook 验签/去重                                 │
│  Recipe 解析/验证 · Pipeline 快照 · 附件（内容寻址）                        │
│  Scheduler：Cron、Lease、离线检测、Lost 恢复、会话/令牌清理                     │
│  SQLite（默认）/ PostgreSQL · 内嵌迁移                                      │
└──────────────▲────────────────────────────────────┬────────────────────────┘
               │ HTTPS：注册/心跳/轮询/日志/产物      │ 下发 JobSpec
               │ （Runner 主动发起，控制面从不入站）  │
┌──────────────┴────────────────────────────────────▼────────────────────────┐
│ forgerun（独立二进制/节点）                                                 │
│  配对令牌 → 长期密钥（0600 state 文件）                                     │
│  心跳 + Lease 续约 + 取消检查                                               │
│  Job 工作区：源码下载/校验/解包、附件放置、每用户缓存                        │
│  OCI Runtime（rootless Podman 默认；Docker 适配器预留）                     │
│  依赖安装 + 共享容器阶段、日志批量上报、产物收集/上传                        │
└─────────────────────────────────────────────────────────────────────────────┘
```

控制面只保存状态、调度任务、汇总日志和产物元数据；构建负载全部在 Runner。
Server 与 Runner 可独立升级，协议由 `internal/runnerproto` 定义。

## 数据模型

| 表 | 说明 |
| --- | --- |
| `users` | 本地/OIDC 用户、Argon2id 哈希、角色、禁用状态 |
| `sessions` | 会话令牌（仅存 SHA-256 哈希），7 天 TTL |
| `pair_tokens` | 一次性配对令牌（哈希、过期、使用/撤销时间） |
| `runners` | Runner 身份、标签、架构、能力、在线状态、密钥哈希 |
| `recipes` | recipe.toml 内容与解析后的名称/版本/架构；独立版本 |
| `attachments` | SHA-256 内容寻址的上传文件元数据 |
| `pipelines` | Recipe 版本 + 镜像 + 标签 + 附件 + 产物 glob + 触发配置 |
| `jobs` | 任务快照（params/env）、状态机、Lease、耗时、资源峰值 |
| `job_logs` | 按 `(job_id, seq)` 持久化的日志行，含 stage/level/时间戳 |
| `job_artifacts` | 产物路径、存储 key、SHA-256、大小 |
| `webhook_events` | 事件去重键，防止重复投递触发多次构建 |
| `settings` | 运行时设置（如内建登录开关） |

所有主键为 UUID 文本，时间为 RFC3339Nano UTC。SQLite 与 PostgreSQL 共用
同一套 SQL，`db.DB` 在 PostgreSQL 下把 `?` 重绑定为 `$1..$n`。

## Job 生命周期

```
queued → assigned → preparing → running → uploading → success
                                                 ↘ failed
   ↘ cancelled / timeout / lost（任一阶段）
```

- **queued**：创建时快照 pipeline 配置；不随后续 pipeline 修改而变化。
- **assigned**：Runner 轮询领取任务，`LeaseJob` 以条件 UPDATE 原子占用，
  并设置 `lease_expires_at`。
- **preparing**：下载源码（校验 SHA-256）、解包、放置附件、准备缓存。
- **running**：在同一构建容器内依次执行（可选）依赖安装与 recipe 的
  `prepare/configure/compile/check/install` 阶段。阶段之间用控制字符标记
  分隔，日志仍按阶段归类；共享容器意味着依赖安装、导出变量和 rootfs 变更
  对后续阶段可见。每步失败即中止，Runner 持续检查取消/超时。
- **uploading**：按 pipeline 的 glob 收集 workspace 内文件，逐个计算 SHA-256
  并流式上传到存储 Provider。

产物保留期清理由 `POST /api/v1/storage/cleanup`（Settings 页或外部定时任务）
触发，Scheduler 负责过期会话、配对令牌和 Webhook 去重记录的清理。
- **终态**：Runner 通过 `complete` 上报；服务端拒绝非持有者的完成请求，
  且终态不可被覆盖。

### Lease 与恢复

- Runner 心跳携带正在运行的任务 ID，服务端续约并返回需要取消的任务。
- 心跳超时 → Runner 标记 offline；其未完成任务 requeue 为 `lost`，
  attempt 递增，可被其他 Runner 重新领取。
- Lease 到期而未完成 → 由调度器回收。同一任务通过条件 UPDATE 保证
  最多只有一个 Runner 持有租约。

### 取消与超时

- UI/API 取消写入取消标记；Runner 在下一次心跳获知并取消任务上下文，
  容器被终止，终态为 `cancelled`。
- 超时由 Runner 用 `context.WithTimeout` 控制，取 pipeline 超时与
  Runner `job_timeout_seconds` 的较小值；容器被杀后终态为 `timeout`。

## Recipe 解析

`internal/recipe` 独立实现 pkgbuilder meta v2 的兼容解析：

- `[package]`（name/version/release/arch/licenses/tags…）
- `[[sources]]`（url/sha256/filename/extract…）
- `[depends]`、`[build]`、`[arch.<arch>]`、`[split.<name>]`、`post_commit`
- `ResolveTarget(arch)` 合并架构覆盖并给出阶段命令与环境
- 验证失败返回字段级错误（API `details` 数组），Runner 收到 Recipe 后
  会再次解析，拒绝被篡改的内容。

## 日志链路

Runner 以 batch 方式把 stdout/stderr 行（带 stage、level、时间戳）上报；
服务端按 seq 持久化并广播到 `logstream` Hub。SSE 支持：

- `after_seq` 断线重放；
- 实时推送（默认 `message` 事件）；
- 终态时发送 `event: end`，前端停止重连；
- 历史下载 `GET /api/v1/jobs/{id}/logs/download`。

## 存储

`storage.Provider` 统一 `Put/Get/Delete/Exists`，实现：

- `local`：默认，路径在配置的 `local_dir` 下，key 不允许绝对路径/`..`。
- `http`：只读镜像目标。
- `ftp` / `ftps`、`s3`（兼容 MinIO）。
- `mirror`：本地主存储写成功后再复制到远端；远端失败只记录日志，
  本地产物不受影响；读取优先本地，未命中时回退远端并尽力回填。

附件独立存放在 `data/attachments/<sha256[:2]>/<sha256>`，数据库记录元数据。

## 前端

Vue 3 + TypeScript + Vite，M3UI Vue 提供 Material 3 组件与主题，Tailwind CSS 4
负责布局。构建产物通过 `web/embed.go` 的 `go:embed` 进入 `forgecid`；
未构建前端时回退到 `web/fallback/index.html` 提示页，保证 `go build` 可用。

主要页面：Dashboard、Pipelines、Builds（实时日志/产物）、Recipes（TOML 高亮
与验证）、Attachments、Runners（配对/轮换/撤销）、Users、Settings、Account。
