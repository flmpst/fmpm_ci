# ForgeCI 开发文档

ForgeCI 是一个独立的、Recipe 驱动的分布式 CI/CD 构建平台，面向
Linux From Scratch、Linux Kernel、自定义软件包及通用源码构建。

> 注意：仓库中的 `pkgbuilder-v2/` 仅为历史参考目录，ForgeCI **不使用**
> 其任何源码、二进制或实现。ForgeCI 是完全独立的系统。

## 架构总览

```
                 ┌────────────────────────────────────────┐
                 │            forgecid (单二进制)          │
  Web 前端 ──────▶│  REST API + SSE                        │
 (嵌入二进制)     │  认证/RBAC · Recipe · Pipeline · 调度   │
                 │  Runner 管理 · 日志 · Artifact · Storage │
                 │  SQLite(默认)/PostgreSQL · 迁移机制      │
                 └───────▲────────────────────┬───────────┘
                         │ HTTPS 主动连接      │ 任务下发(长轮询)
                 ┌───────┴────────────────────▼───────────┐
                 │              forgerun (Runner)          │
                 │  注册/心跳 · 领取任务(Lease) · OCI 构建   │
                 │  Rootless Podman · 日志上报 · 产物上传   │
                 └─────────────────────────────────────────┘
```

- **Control Server (`forgecid`)**：被动等待 Runner 连接；Runner 无需被入站访问。
- **Runner (`forgerun`)**：独立部署的 Linux 程序，通过 OCI 容器执行构建。
- **Web 前端**：Vue 3 + TypeScript + Vite + M3UI Vue + Tailwind CSS 4，
  构建后通过 `go:embed` 嵌入 server 二进制。

## 目录结构

```
cmd/forgecid/        Control Server 入口
cmd/forgerun/        Runner 入口
internal/
  config/            配置加载（TOML + 环境变量）
  db/                存储层：SQLite/PostgreSQL、迁移、模型 CRUD
  recipe/            Recipe TOML 解析与结构化验证
  authn/             会话、Argon2id、内建 Admin、OIDC
  rbac/              角色权限 (Admin/Maintainer/Developer/Viewer)
  api/               HTTP REST + SSE 处理器
  scheduler/         任务队列、Lease、分配、超时与失联恢复
  runnerproto/       Server↔Runner 协议消息定义（双方共享）
  runner/            Runner 侧实现（配对、心跳、执行循环）
  runner/oci/        OCI Runtime 接口 + Rootless Podman 实现
  storage/           Storage Provider 接口 + Local/HTTP/S3 实现
  logstream/         日志缓冲与 SSE 广播
web/                 Vue 3 前端
deploy/              systemd、容器、配置示例
docs/                本文档及部署/API 文档
```

## Recipe 与 Pipeline

- **Recipe** (`recipe.toml`)：描述*如何构建*——源码 URL+SHA256、依赖、
  环境变量、多阶段命令、超时、附件、产物路径。独立版本管理。
- **Pipeline**：描述*何时/如何触发*——选择 Recipe 版本、Runner 标签、
  OCI 镜像、附件、环境变量、产物处理；支持手动、Cron、Git Webhook。

## Runner 身份与调度

- 一次性 **Pairing Token**（管理员创建、带有效期）→ Runner 注册后获得
  长期身份凭据；凭据可撤销/轮换；支持 Labels/架构/能力声明。
- 任务通过 **Lease** 机制领取，防止重复执行；心跳 + 超时 + 失联恢复。

## 开发里程碑

1. ✅ 数据模型、数据库和 API 骨架
2. Recipe 解析、验证及附件管理
3. Runner 配对和通信协议
4. Job 调度、Lease 和 OCI 执行
5. 日志、Artifact 和 Storage
6. Web 管理界面
7. OIDC、RBAC 和 Webhook
8. 缓存、部署、文档及安全检查

## 常用命令

```bash
make test          # 运行全部 Go 测试
make server        # 构建 forgecid
make runner        # 构建 forgerun
make web           # 构建前端并嵌入 server
make dev           # 开发模式启动 server
```
