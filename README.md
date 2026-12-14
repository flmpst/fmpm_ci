# ForgeCI

ForgeCI 是一个独立、Recipe 驱动的分布式 CI/CD 平台，面向 LFS、Linux Kernel、
自定义源码与通用软件包构建。控制面与构建节点分离部署，Runner 通过 HTTPS
主动拉取任务（control → runner pull），构建在隔离的 rootless OCI 容器中执行。

- **Recipe**：使用 pkgbuilder 兼容的 `recipe.toml`（meta v2），支持源码、
  多阶段命令、`[arch.*]`、`[split.*]`、`post_commit`。
- **Pipeline**：固定 Recipe 版本，选择 OCI 镜像、Runner 标签、附件、环境变量、
  产物 glob、超时；支持手动、Cron、GitHub/GitLab/Gitea Webhook。
- **Runner**：一次性配对令牌 → 长期凭据；心跳、Lease、失联恢复、取消、超时。
- **执行隔离**：每任务独立 workspace 与容器，rootless Podman，rootfs 只读，
  `--network none`（默认）、CPU/内存/PID 限制、无 Runner 凭据、无宿主敏感目录。
- **控制面**：Go + SQLite（默认）/PostgreSQL；REST + SSE；单二进制内嵌 Vue 3 前端。
- **前端**：Vue 3 + TypeScript + Vite + M3UI Vue + Tailwind CSS 4，Material 3，
  明暗主题，响应式。
- **存储**：本地文件系统（默认）+ 可选 HTTP/FTP/FTPS/S3 镜像；SHA256 校验、
  流式上传、保留期清理。
- **认证**：首次启动设置管理员密码（无默认密码）；Argon2id；OIDC；
  内建登录可关闭；Admin/Maintainer/Developer/Viewer RBAC。

## 快速开始

要求：Go 1.27+、Node 20+、rootless Podman（Runner 节点）。

```bash
# 1. 构建（前端嵌入 server 二进制）
make all                      # bin/forgecid, bin/forgerun

# 2. 启动控制面（开发配置：127.0.0.1:8080, ./data）
make dev

# 3. 打开 http://127.0.0.1:8080
#    首次访问进入 Setup 页面，创建管理员账号并设置密码。

# 4. 在 UI 的 Runners 页创建一次性配对令牌，然后在构建节点启动 Runner：
./bin/forgerun \
  --pair-token fpt_xxx \
  --name build-01 \
  --labels linux,x86_64 \
  --arch x86_64 \
  --control-url http://127.0.0.1:8080

# 5. 上传 recipe.toml / .config / 补丁，创建 Pipeline，点击 Run。
```

也可以使用配置文件：

```bash
cp deploy/config/server.toml.example /etc/forgeci/server.toml
cp deploy/config/runner.toml.example /etc/forgeci/runner.toml
forgecid -config /etc/forgeci/server.toml
forgerun -config /etc/forgeci/runner.toml --pair-token fpt_xxx
```

生产部署（systemd、容器、TLS、PostgreSQL、OIDC、升级与备份）见
[docs/DEPLOYMENT.md](docs/DEPLOYMENT.md)；架构与安全模型见
[docs/ARCHITECTURE.md](docs/ARCHITECTURE.md) 与 [docs/SECURITY.md](docs/SECURITY.md)。

## 仓库结构

```
cmd/forgecid/       控制面入口（内嵌 Web UI）
cmd/forgerun/       Runner 入口
internal/
  api/              REST + SSE + Webhook + OIDC
  authn/            Argon2id、会话令牌
  rbac/             角色与权限
  config/           TOML + 环境变量配置
  db/               SQLite/PostgreSQL、迁移、模型
  recipe/           pkgbuilder meta v2 解析/验证
  scheduler/        Cron、离线检测、Lost 恢复
  runner/           配对、心跳、执行引擎、OCI 调用
  runner/oci/       Podman/Docker Runtime 接口
  storage/          Local/Mirror/HTTP/FTP/S3 Provider
  logstream/        SSE 日志广播
web/                Vue 3 前端（构建后 go:embed）
deploy/             配置示例、systemd、容器
docs/               部署、架构、API、安全文档
```

## Recipe 示例

```toml
[package]
name = "hello"
version = "1.0"
release = 1
arch = "x86_64"
licenses = ["MIT"]

[depends]
build = []
run = []

[build]
system = "custom"
compile = """
set -eu
mkdir -p "$PKGDIR"
echo "built $PKGNAME $PKGVER" > "$PKGDIR/hello.txt"
"""
```

Runner 在容器内提供 `WORKSPACE`、`SRCDIR`、`BUILDDIR`、`PKGDIR`、`LIBDIR`、
`PKGNAME`、`PKGVER`、`PKGREL`、`ARCH`、`JOBS`、`HOME` 与 `CACHE_DIR`。
用户级构建缓存按用户隔离挂载在 `/cache`。

## 开发

```bash
make test          # go test ./... -count=1
make lint          # go vet ./...
make web-dev       # Vite 开发服务器，/api 代理到 :8080
```

仅 `pkgbuilder` 的 recipe 格式被兼容；ForgeCI 不复用其源码、二进制或依赖
（`pkgbuilder-v2/` 目录仅作历史参考且被 gitignore）。
