# 安全模型

ForgeCI 把 Recipe 与 Pipeline 视为 **不可信输入**：任何能创建 Recipe/Pipeline
的用户都可以让 Runner 执行任意命令。因此安全边界不依赖“命令是安全的”，
而是依赖容器、权限与网络隔离。

## 威胁模型

| 威胁 | 缓解 |
| --- | --- |
| 恶意构建命令读取宿主/其他任务数据 | 每任务独立 workspace 与容器；只挂载该任务目录与该用户缓存子目录；rootfs 默认只读（仅依赖安装任务可写）；无特权、无宿主敏感目录、无容器运行时 socket |
| 构建容器窃取 Runner 凭据 | Runner 密钥只存在于 Runner 进程内存/0600 state 文件；不注入构建容器环境 |
| 容器逃逸/提权 | rootless Podman；`--cap-drop ALL`；`no-new-privileges`；非 root 用户；PID/CPU/内存限制 |
| 构建过程对外攻击/下载恶意内容 | 默认 `--network none`；需要联网时必须由运维显式开启 |
| 产物路径穿越 | 仅接受 workspace 相对 glob；拒绝绝对路径、`..`、反斜杠、NUL；解析后校验真实路径仍在 workspace 内（含符号链接） |
| 附件/源码路径穿越 | 文件名与解包目标经 `safeJoin` 校验；归档解包后仍限制在任务目录 |
| 日志/产物越权 | 所有读取都经过会话认证与 RBAC；Runner 接口只允许任务持有者上报 |
| 重复执行 | Lease 条件更新；心跳续约；失联/租约过期后 requeue；完成请求校验 runner_id |
| Webhook 伪造/重放 | 按 provider 校验收据签名（HMAC-SHA256 等）；事件 ID 去重；分支过滤 |
| 会话劫持 | Argon2id 密码哈希；会话令牌仅存哈希；HttpOnly/SameSite=Lax；HTTPS 下 Secure；改密后撤销其他会话 |
| 密码爆破 | 登录速率限制；无默认密码；首次启动强制设置 |
| OIDC 配置错误导致匿名访问 | 配置错误直接拒绝启动；不降级为匿名；state+nonce 校验；可选域名限制 |
| 供应链/镜像风险 | 只允许受控镜像；Runner 可预热镜像；构建容器不接触宿主 Docker socket |

## 构建容器加固参数

Runner 通过 OCI Runtime 调用 rootless Podman（Docker 适配器接口保留）：

- `--rm`、每次任务唯一容器名
- `--network none`（默认；`[oci] network = true` 才放开）
- `--cap-drop ALL`
- `--security-opt no-new-privileges`
- rootfs 只读（启用构建依赖安装时除外），仅 `/workspace` 与 `/cache` 可写，
  `/tmp` 为容器内临时目录
- `--cpus`、`--memory`、`--pids-limit`
- 不使用 `--privileged`（配置中设置会被拒绝启动）
- 不挂载 `/var/run/docker.sock`、`/proc`、`/sys`、宿主 home 等

启用 `deps_install` 时容器 rootfs 必须可写，否则包管理器无法安装软件包。
这只影响该任务的一次性容器层（`--rm`），仍然不挂载宿主敏感目录、不带
Runner 凭据；依赖安装与构建阶段共享同一容器，任务结束即销毁。

构建容器内可用的环境变量：`WORKSPACE`、`SRCDIR`、`BUILDDIR`、`PKGDIR`、
`LIBDIR`、`PKGNAME`、`PKGVER`、`PKGREL`、`ARCH`、`JOBS`、`HOME`、
`CACHE_DIR`（启用缓存时）以及 Pipeline 配置的 `env`。**不包含** Runner ID、
API key、控制面地址或任何宿主凭据。

## 缓存隔离

- 缓存根目录由 Runner `cache_dir` 指定，默认 `<workdir>/cache`。
- 每个任务按 `cache_scope`（创建该任务的用户 ID）映射到独立子目录：
  `<cache_dir>/<sanitized-scope>-<hash>`。
- 容器只挂载该子目录到 `/cache`，无法看到其他用户的缓存。
- 目录名对输入做白名单清洗并追加 SHA-256 前缀，避免 `..`、`/` 或清洗碰撞。
- 缓存可能包含恶意内容（例如被投毒的编译产物）。它只影响同一用户后续
  构建；如担心跨任务污染，可设置 `cache_disabled = true`。

## Runner 身份

- 配对令牌：一次性、带过期时间、仅存哈希；使用后不可复用。
- 长期密钥：`frk_` 前缀，服务端仅存 SHA-256；明文只在注册/轮换响应中出现一次。
- 密钥文件权限 0600，父目录 0700；支持撤销与轮换。
- 心跳超时后标记 offline，其任务按 `lost` requeue；旧持有者的完成请求被拒绝。

## 认证与权限

| 角色 | 能力 |
| --- | --- |
| Viewer | 只读：构建、日志、产物、Recipe/Pipeline 列表 |
| Developer | 触发/取消构建、写 Recipe/附件 |
| Maintainer | 额外管理 Pipeline 与 Runner |
| Admin | 用户、设置、存储清理、全部权限 |

- 首次启动必须创建管理员（无默认账号/密码）。
- 内建登录只有在 OIDC 已配置时才允许关闭，避免自锁。
- OIDC 角色映射按组同步；`default_role` 只能是 viewer/developer。
- 禁用用户后其现有会话在下一次请求失效（会话查询校验用户状态）。

## 部署检查清单

- [ ] 通过 HTTPS 暴露控制面，`public_url` 使用 `https://`
- [ ] Runner 使用独立非 root 用户，启用 linger（systemd）
- [ ] 数据目录权限 0750，配置/密钥文件 0640 或 0600
- [ ] 反向代理限制上传大小并关闭 SSE 缓冲
- [ ] 数据库使用强密码；PostgreSQL 启用 TLS
- [ ] OIDC 客户端 secret 通过环境变量或受保护配置文件注入
- [ ] 定期备份数据库、附件与产物元数据
- [ ] 仅在确有需要时为特定 Runner 开启 `[oci] network`
- [ ] 定期检查 Runner 版本与密钥轮换
- [ ] 保留期清理开启，避免磁盘耗尽

## 报告安全问题

请勿公开提交可利用细节。通过仓库维护者的私密渠道报告，并附上版本、
复现步骤与影响范围；修复发布后再公开披露。
