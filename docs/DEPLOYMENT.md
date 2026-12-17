# 部署与运维

## 1. 系统要求

| 组件 | 要求 |
| --- | --- |
| 控制面 | Linux，2 vCPU / 2 GB 内存起；Go 1.27+ 仅构建时需要 |
| 数据库 | SQLite（默认，单机推荐）或 PostgreSQL 13+ |
| Runner | Linux，rootless Podman；每任务按配置分配 CPU/内存；建议独立节点 |
| 浏览器 | 现代 Chromium/Firefox/Safari（SSE、ES2022） |
| 网络 | Runner 只需出站访问控制面 HTTPS；控制面无需访问 Runner |

构建容器默认 `--network none`。联网可以在两个层面放开：Runner 配置
`[oci] network = true`（该节点所有任务）或 Pipeline 的 `network = true`
（仅该 Pipeline 的任务）。构建依赖安装通常需要后者，见下文。

## 2. 安装控制面

### 2.1 二进制 + systemd

```bash
# 构建（包含前端）
make all
sudo install -m 0755 bin/forgecid /usr/local/bin/forgecid

sudo useradd --system --home /var/lib/forgeci --shell /usr/sbin/nologin forgeci
sudo install -d -o forgeci -g forgeci -m 0750 /var/lib/forgeci /etc/forgeci

sudo cp deploy/config/server.toml.example /etc/forgeci/server.toml
sudo install -m 0644 deploy/systemd/forgecid.service /etc/systemd/system/
sudo install -m 0644 deploy/systemd/forgecid.env.example /etc/forgeci/forgecid.env
# 编辑 /etc/forgeci/server.toml（public_url、路径、OIDC、TLS）
sudo chown root:forgeci /etc/forgeci/server.toml
sudo chmod 0640 /etc/forgeci/server.toml

sudo systemctl daemon-reload
sudo systemctl enable --now forgecid
sudo systemctl status forgecid
curl -fsS http://127.0.0.1:8443/api/v1/health
```

首次打开 Web 界面会进入 **Setup** 页面创建管理员。系统没有默认密码；
若未完成初始化，所有 API 只允许 setup/health。

### 2.2 容器（Docker / Podman）

```bash
docker compose -f deploy/containers/compose.yaml up -d --build
# 或
podman-compose -f deploy/containers/compose.yaml up -d --build
```

容器以非 root（UID 10001）、只读 rootfs、`no-new-privileges`、丢弃全部
capabilities 运行；数据在 `forgeci-data` volume。TLS 由外层反向代理终止。

### 2.3 反向代理（TLS）

Nginx 示例：

```nginx
server {
    listen 443 ssl http2;
    server_name ci.example.com;

    ssl_certificate     /etc/letsencrypt/live/ci.example.com/fullchain.pem;
    ssl_certificate_key /etc/letsencrypt/live/ci.example.com/privkey.pem;

    client_max_body_size 2g;          # 附件/产物上传

    location / {
        proxy_pass http://127.0.0.1:8443;
        proxy_http_version 1.1;
        proxy_set_header Host $host;
        proxy_set_header X-Forwarded-Proto $scheme;
        proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;

        # SSE 实时日志
        proxy_buffering off;
        proxy_cache off;
        proxy_read_timeout 1h;
    }
}

server {
    listen 80;
    server_name ci.example.com;
    return 301 https://$host$request_uri;
}
```

配置中把 `public_url` 设为 `https://ci.example.com`，使会话 Cookie 带上
`Secure`，OIDC 重定向地址也正确。若由 forgecid 自身终止 TLS，设置
`[tls] enabled = true` 及证书路径。

### 2.4 PostgreSQL（可选）

```sql
CREATE USER forgeci WITH PASSWORD 'change-me';
CREATE DATABASE forgeci OWNER forgeci;
```

```toml
[database]
driver = "postgres"
dsn = "postgres://forgeci:change-me@127.0.0.1:5432/forgeci?sslmode=require"
max_open_conns = 20
max_idle_conns = 10
```

DSN 也可通过 `FORGECI_DB_DSN` 注入。迁移在启动时自动执行；
`forgecid -migrate-only -config ...` 可只迁移后退出（适合发布流水线）。

### 2.5 OIDC

```toml
[oidc]
issuer_url = "https://id.example.com/realms/main"
client_id = "forgeci"
client_secret = "..."                  # 或 FORGECI_OIDC_CLIENT_SECRET
redirect_url = "https://ci.example.com/api/v1/auth/oidc/callback"
scopes = ["openid", "profile", "email", "groups"]
username_key = "preferred_username"
groups_key = "groups"
allowed_domains = ["example.com"]
allow_signup = true
default_role = "developer"             # 仅允许 viewer/developer

[oidc.role_mapping]
"ci-admins" = "admin"
"ci-maintainers" = "maintainer"
"ci-developers" = "developer"
"ci-viewers" = "viewer"
```

- OIDC 配置错误会 **阻止启动**，不会退回本地登录或匿名访问。
- 每次登录按 `groups` 同步角色，最高匹配角色生效；不在任何映射组中的用户
  保留手工分配的角色。
- 确认 OIDC 可用后，可在 Settings 中关闭内建密码登录。为避免把自己锁在
  外面，只有在 OIDC 已配置时该开关才可用。

## 3. 安装 Runner

Runner 必须非 root 运行，且使用 rootless Podman。

```bash
sudo useradd --system --create-home --home-dir /var/lib/forgeci-runner forgeci-runner
sudo install -m 0755 bin/forgerun /usr/local/bin/forgerun
sudo install -d -o forgeci-runner -g forgeci-runner -m 0750 \
  /var/lib/forgeci-runner/work /var/lib/forgeci-runner/cache /etc/forgeci

sudo cp deploy/config/runner.toml.example /etc/forgeci/runner.toml
sudo chown root:forgeci-runner /etc/forgeci/runner.toml
sudo chmod 0640 /etc/forgeci/runner.toml

# 一次性配对：在 UI → Runners → Pair a runner 生成令牌
sudo -u forgeci-runner forgerun -config /etc/forgeci/runner.toml \
  --pair-token fpt_xxxxxxxxxxxxxxxx
# 看到 "pairing succeeded" 后 Ctrl-C；凭据已写入 state_file (0600)

sudo loginctl enable-linger forgeci-runner
sudo install -m 0644 deploy/systemd/forgerun.service /etc/systemd/system/
sudo systemctl daemon-reload
sudo systemctl enable --now forgerun
```

Runner 可独立升级：滚动重启各节点即可；正在运行的任务会被终止并按
`lost` 重新排队（或等待超时）。

### Runner 关键配置

| 配置 | 说明 |
| --- | --- |
| `control_url` | 控制面地址；HTTPS 推荐配置 `[tls] ca_file` |
| `labels` / `arch` | 调度匹配；Pipeline 要求的标签必须全部具备 |
| `max_parallel` | 并发任务数；每个任务一个容器 |
| `workdir` | 任务 workspace；任务结束即删除 |
| `cache_dir` | 每用户隔离缓存，容器内 `/cache`；`cache_disabled = true` 可关闭 |
| `job_timeout_seconds` | 本机允许的最大任务时长（与 Pipeline 超时取较小值） |
| `[oci] cpus/memory_mb/pids_limit` | 容器资源限制 |
| `[oci] network` | 默认 false（`--network none`） |
| `[oci] warm_images` | 预热镜像列表 |

Runner 密钥轮换：UI → Runners → Rotate key，把新 key 写入 state 文件
（或 `FORGERUN_API_KEY`）后重启。撤销会立即使旧 key 失效并 requeue 其任务。

### 构建依赖安装

Recipe 的 `[depends].build` 是 pkgbuilder 兼容的元数据，列出编译期依赖；
安装策略属于运行环境，在 Pipeline 的 **Build environment** 中配置：

| `deps_install` | 行为 |
| --- | --- |
| `none`（默认） | 不安装；镜像必须已包含 gcc/make 等工具 |
| `auto` | Runner 在构建容器内用镜像自带的包管理器安装 `[depends].build`（apk、apt-get、dnf、microdnf、yum、pacman、zypper）。必须同时 `network = true` |
| `command` | 原样执行 `deps_command`；适合包名与发行版不一致、需要本地附件或自定义仓库的场景 |

例如 Debian 系镜像把 pkgbuilder 的 `zlib` 映射为 `zlib1g-dev`：

```json
{
  "deps_install": "command",
  "network": true,
  "deps_command": "apt-get update && DEBIAN_FRONTEND=noninteractive apt-get install -y --no-install-recommends gcc make zlib1g-dev"
}
```

Runner 会先执行依赖安装，再在同一容器内依次执行 recipe 阶段，因此安装的
工具、导出的环境变量和 rootfs 变更对后续阶段可见；每个 recipe 阶段开始时
回到 `$SRCDIR`。任务结束后容器销毁。启用依赖安装时 rootfs 可写；未启用时
保持只读。Runner 进程的 `HTTPS_PROXY` 用于节点侧拉取镜像；若容器内的包
管理器需要代理，请在 Pipeline 的 `env` 中设置 `HTTP_PROXY`/`HTTPS_PROXY`
（并启用 `network`）。

## 4. 存储

本地主存储：

```toml
[artifacts]
provider = "local"
local_dir = "/var/lib/forgeci/artifacts"
retention_days = 90
```

S3/MinIO 镜像：

```toml
[artifacts.remote]
provider = "s3"
s3_endpoint = "https://minio.example.com"
s3_bucket = "forgeci"
s3_access_key = "..."
s3_secret_key = "..."
s3_path_style = true
```

- 写入顺序：本地成功 → 远端镜像；远端失败只告警，不影响构建。
- `http` 只能作为只读镜像，不能作为主存储（配置校验会拒绝）。
- 保留期清理：Settings → Artifact storage → Run cleanup，或由外部定时调用
  `POST /api/v1/storage/cleanup`。清理先删数据库行与本地 blob。

## 5. 升级

1. 阅读发行说明，确认数据库迁移为向前兼容（本项目只追加迁移）。
2. 备份数据库与数据目录（见下）。
3. 停止调度：等待运行中任务结束，或接受它们被 requeue。
4. 替换 `forgecid` 二进制，`systemctl restart forgecid`。启动时自动迁移。
5. 滚动升级 Runner；新旧 Runner 可同时连接同一控制面（协议字段向后兼容）。
6. 验证：`/api/v1/health`、登录、触发一次试构建。

回滚：恢复上一版本二进制与 **升级前** 的数据库备份。不要用旧二进制直接
启动已迁移的新数据库（迁移只保证向前）。

## 6. 备份与恢复

需要备份：

- SQLite：数据库文件（建议使用在线备份，而不是直接拷贝正在写的文件）
- PostgreSQL：`pg_dump`
- 附件目录：`<data_dir>/attachments`
- 本地产物：`<artifacts.local_dir>`（可选；丢失只影响历史产物下载）
- 配置文件与 systemd 单元

SQLite 在线备份：

```bash
sqlite3 /var/lib/forgeci/forgeci.db ".backup '/backup/forgeci-$(date +%F).db'"
tar czf /backup/forgeci-data-$(date +%F).tar.gz \
  -C /var/lib/forgeci attachments artifacts
```

PostgreSQL：

```bash
pg_dump --format=custom --file=/backup/forgeci-$(date +%F).dump forgeci
```

恢复：

```bash
systemctl stop forgecid
# SQLite：用备份文件覆盖 forgeci.db（删除 -wal/-shm）
# PostgreSQL：pg_restore --clean --if-exists -d forgeci /backup/forgeci-*.dump
tar xzf /backup/forgeci-data-*.tar.gz -C /var/lib/forgeci
chown -R forgeci:forgeci /var/lib/forgeci
systemctl start forgecid
```

Runner 状态文件（`runner-state.json`）也应纳入节点备份，否则需重新配对。

## 7. 故障排查

| 现象 | 排查 |
| --- | --- |
| 首次访问仍显示 Setup | 数据库路径是否被重建；`forgecid` 日志中的迁移结果 |
| Runner 一直 offline | 出站 HTTPS、时间同步、`systemctl status forgerun`、密钥是否被撤销 |
| 任务长期 queued | 标签/架构是否匹配；Runner 是否达到 `max_parallel`；`/api/v1/runners` |
| 构建失败 "OCI runtime check" | rootless Podman 是否可用：`podman info`；Runner 用户需能运行容器 |
| 镜像拉取失败 | Runner 节点需能访问镜像仓库；可配置代理或预热 `warm_images` |
| SSE 日志不刷新 | 反向代理关闭缓冲并延长读超时；检查浏览器网络面板 |
| 附件上传 413 | 反向代理 `client_max_body_size` |
| 登录后立刻 401 | `public_url` 是否为 HTTPS；Cookie Secure 与访问协议是否一致 |
