# TelegramBackup

Go 自托管 Telegram 媒体备份服务。使用 gotd、PostgreSQL、River、React 19、Tailwind CSS 4 和 rclone。支持用户账号扫码授权、历史及增量扫描、实时消息监听、持久化差量恢复、断点续传、磁盘配额、Google Drive 加密配置及上传验证后清理。

自托管服务仅备份账号有权访问的会话。首次部署请使用独立数据库和授权，实际 Telegram / Google Drive 联调仍需执行。

## 部署

Linux Docker Engine + Docker Compose v2。单应用实例，数据库不对外暴露。默认使用项目目录下的直接挂载（bind mounts）：`data/app` 保存应用数据及下载缓存，`data/postgres` 保存 PostgreSQL 18 数据（实际数据库文件位于 `data/postgres/18/docker`）。两者均不会提交到 Git 或进入镜像构建上下文。

首次启动前在 Compose 文件所在目录执行以下命令（root 用户可省略 sudo）。应用保持 UID/GID 10001 非 root 运行，因此必须预先创建具有正确权限的目录：

```sh
mkdir -p data
sudo install -d -m 0700 -o 10001 -g 10001 data/app
sudo install -d -m 0755 data/postgres
```

PostgreSQL 官方镜像负责初始化并保护其数据库子目录。不要递归放宽数据目录权限。

```sh
umask 077
(set -C; printf 'TGB_DB_PASSWORD=%s\nTGB_ADMIN_TOKEN=%s\nTGB_ENCRYPTION_KEY=%s\n' "$(openssl rand -hex 32)" "$(openssl rand -hex 32)" "$(openssl rand -hex 32)" > .env)
docker compose pull
docker compose up -d --no-build
docker compose ps
```

密钥初始化命令仅适用于首次安装；若 .env 已存在，不要覆盖，应保留原密钥。默认宿主机监听 0.0.0.0:8080，可通过服务器 IP 访问。通过 .env 中的 `TGB_BIND_ADDR` 和 `TGB_PORT` 自定义监听地址及宿主机端口；容器内部 HTTP 端口为 80（默认宿主机映射 8080:80）。固定容器名为 `telegram-backup`（应用）、`telegram-backup-postgres`（数据库）、`telegram-backup-migrate`（一次性迁移任务）。Compose 项目名、服务名保持不变；每台宿主机仅支持一套使用这些固定名称的部署。公网访问请限制防火墙来源并使用可信 HTTPS 反向代理，避免明文传输管理令牌；仅代理访问时可将 TGB_BIND_ADDR 设为 127.0.0.1。使用 .env 中的管理令牌登录。`TGB_ADMIN_TOKEN` 最少 8 字节；建议继续使用 32 字节随机值（64 位十六进制），特别是公网部署。后台会话默认有效 30 天（TGB_ADMIN_SESSION_DAYS，1–90 天），刷新和服务重启后保留，退出立即撤销。默认 Cookie 仅通过 HTTPS 发送；可信本地 HTTP 或 SSH 隧道访问可在 .env 显式设置 TGB_ADMIN_COOKIE_SECURE=false，禁止明文公网登录。升级后需要重新登录一次，原 Bearer API 仍兼容。保留并安全备份数据库、加密密钥和 `data/app`；不要删除生产数据目录。

1. 添加 Telegram API ID / Hash，选择二维码或国际区号手机号验证码登录，并完成可选的 2FA。Telegram 决定站内验证码、短信或电话渠道；不保证短信，官方客户端专属挑战及邮箱设置流程请改用扫码。验证码重发受 Telegram next_type/timeout 和本地次数限制，单次授权最长五分钟。请通过 HTTPS 或可信本地隧道输入敏感凭据。
2. 配置 Google Drive。支持桌面 OAuth Token 导入；直接网页授权需自己的 Web OAuth Client、Drive API 和精确的 HTTPS 回调 `TGB_GOOGLE_REDIRECT_URI`。
3. 刷新群组，选择目标云存储，启用策略。首次扫描历史，之后实时监听及增量补偿。
4. 先用专门测试群验证文件内容、重启恢复和上传校验后本地清理，再扩大备份范围。

Google Drive 默认使用原生 Drive API 上传，`TGB_UPLOAD_ENGINE` 可选 `native`（默认）或 `rclone`。native 使用加密持久化的可恢复上传会话、Drive 确认偏移和持久化文件/目录 ID；rclone 恢复旧版 `copyto` 上传，并通过同一云盘锁串行执行。`TGB_UPLOAD_WORKERS` 独立控制 River 文件级 Worker 并发：native 可并行处理不同文件，rclone 对同一云盘实际仍为单文件传输。两种方式都保留上传后完整性校验，校验成功后才清理本地文件。rclone 启动上传前会核对已有 native 对象意图：若目标已预留 native 文件 ID 但 Drive 尚未出现该对象，rclone 会拒绝接管，必须切回 native 让它按原 ID/断点恢复；若目标对象已存在，则要求 Drive 对象 ID 与持久化 ID 一致，并由 rclone 再次校验内容。rclone 模式下缺失的父目录由原生 Drive API 创建并持久化目录 ID，不会因为云盘中存在其他已完成的 native 文件意图而阻止新目录创建。切换引擎需重建 app 容器，不会删除数据库、云端文件或断点。

新发现的媒体按消息归档：`TelegramBackup/账号名称_ID/会话名称_类型-ID/YYYY-MM-DD/HHMMSS_album_GroupedID/消息ID-媒体ID-文件名`；独立消息使用 `HHMMSS_msg_MessageID`。采用 UTC+8，账号、会话名称及媒体组目录首次确定后保持不变；同组跨天或乱序补录仍使用首次归档目录。历史和实时消息共用规则。已有副本路径不迁移、不重传，旧媒体组若部分已备份则可能分布于旧、新目录。当前只归档媒体，不生成正文或元数据文件。新发现的普通图片优先选择未裁剪的最大像素面积版本（同分辨率优先较大文件，渐进式图片使用完整字节数）；原图文件、视频及其他附件下载完整文档。旧图片归档及已发现任务保持原版本，不自动重传或覆盖；Telegram 已压缩的图片不能恢复为发送端原图。

默认下载缓存 10 GiB，最小剩余磁盘空间 5 GiB；在 .env 中设置 TGB_CACHE_GIB / TGB_MIN_FREE_GIB 后重建应用容器生效。实际磁盘可能被其他服务消耗。当前同账号 RPC 串行；同一云盘的不同目标文件可并行上传，同目标路径及目录创建按路径协调，OAuth 刷新和限流状态共享同步；不是无限并发系统。超出缓存额度或大小未知的媒体会标记受限。

## 传输并发配置

在项目目录的 `.env` 中添加或修改（无需 `docker-compose.override.yml`）：

```dotenv
TGB_DOWNLOAD_WORKERS=5
TGB_UPLOAD_WORKERS=2
TGB_UPLOAD_ENGINE=native
```

两个参数均默认为 2，范围为 1–16。主 `docker-compose.yml` 显式将它们传入 app 容器。上传并发控制的是不同文件之间的并行度，不会直接提高单个文件的链路速度；如果服务器 CPU、内存仍有余量且 Drive 没有返回限流，可将 `TGB_UPLOAD_WORKERS` 从 2 逐步试到 3 或 4，观察总吞吐和失败率，不建议直接调到上限。已有部署如果只拉取过镜像而未更新 Compose 文件，请先同步仓库的主 Compose 文件（Git 部署执行 `git pull --ff-only origin main`；手工部署则更新主 Compose 文件并保留原 `.env`、`data/` 和本地网络/端口 override）。

```sh
docker compose config | grep -E 'TGB_(DOWNLOAD|UPLOAD)_(WORKERS|ENGINE):'
docker compose up -d --no-deps app
docker compose exec app printenv TGB_DOWNLOAD_WORKERS TGB_UPLOAD_WORKERS TGB_UPLOAD_ENGINE
```

确认容器输出与配置一致，再刷新系统设置页面。仅 `docker compose restart app` 不会刷新容器环境变量。重建 app 会短暂中断传输，但不删除数据库或断点。若 override 已有并发映射，可删除其中重复的映射，保留其他自定义配置。不要覆盖已有 `.env` 或公开完整的 `docker compose config` 输出（其中可能含密钥）。

## 更新与源码构建

默认使用 `ghcr.io/hctty27/telegram-backup:latest`，无需在服务器编译。先确认 [Actions](https://github.com/hctty27/telegram-backup/actions) 发布任务通过。首次创建的 GHCR 包可能是私有的，仓库管理员需要在 Package settings 将其设为 Public 才能匿名拉取；私有部署可使用具备 read:packages 的凭据执行 docker login ghcr.io。不要提交令牌。

已有目录挂载部署更新（保留 .env 与 data/）：

旧版命名卷不会自动迁移至 `data/`。如需保留旧数据，先停止服务、备份旧卷与密钥并单独迁移；如明确要全新开始，先停止旧部署，再按首次启动命令创建空目录并更新。旧卷不会被自动删除；新数据库需要重新授权和配置备份。普通更新不要删除 `data/`。

先确认包含容器端口变更的镜像已经发布，再更新 Compose 文件并拉取对应镜像，避免新端口映射与旧镜像不匹配。若使用 Docker 内部网络的反向代理，将应用上游改为 `app:80`（或 `telegram-backup:80`）；宿主机 8080 上游不变。

```sh
git pull --ff-only origin main
docker compose pull
docker compose up -d --no-build
docker compose ps
```

CI 对 linux/amd64 和 linux/arm64 分别构建并验证实际镜像。PR、合并 main、推送代码仅运行 security 和 browser，不运行耗时的双架构 verify，也不发布镜像；推送 Git 标签不触发发布。仅仓库所有者显式触发 Release（手动选择 main、勾选 publish，或创建下述精确 Issue 请求）且所有检查通过后，才会发布 latest 与完整 sha 标签。可选 version 输入 vX.Y.Z，同时发布对应版本镜像标签。其他分支、Git 标签、普通 Issue 和未勾选 publish 的普通手动验证不会执行 verify 或发布镜像。Issue 入口只发布默认 main 提交版本；如需稳定版本标签仍使用手动 version 参数。CI 与 Release 使用独立并发组，普通提交或 PR 不会取消 Release；正式发布串行排队（最多 100 个等待任务），发布前仍检查 main 未变化，过期提交禁止更新发布标签。可设置 TGB_IMAGE 为指定标签或 digest 以固定版本。发布失败时不应假定最新镜像已可用。

手动发布（在 Actions 中选择 Release，或使用仓库所有者的 GitHub CLI 登录）：

```sh
gh workflow run release.yml --ref main -f publish=true
# 可选指定稳定镜像版本：gh workflow run release.yml --ref main -f publish=true -f version=v1.0.0
```

合并和发布是独立操作；不要在未收到所有者明确发布指令时运行上述命令。

GitHub 插件等不支持 workflow_dispatch 的客户端：在收到仓库所有者明确发布指令后，读取 main 当前完整 SHA，使用仓库所有者身份创建一个 Issue，标题精确为 `Release main <完整SHA>`，正文精确为 `Explicitly publish current main to GHCR.`。只接受新建 Issue 事件（不接受评论或编辑），并校验事件 actor、triggering_actor、Issue 作者及 OWNER 关联、默认分支 main、标题内 SHA 与事件 SHA 一致。普通 Issue 不会运行 verify。发布请求不修改代码；若 main 已变化或身份不符，请重新读取 main 并由所有者明确发起新请求。创建 Issue 后检查 Actions 中 Release 任务是否成功，Issue 可在完成后关闭。

开发者需要从源码构建时：

```sh
docker compose -f docker-compose.yml -f docker-compose.build.yml build app
docker compose -f docker-compose.yml -f docker-compose.build.yml up -d --no-build --pull never
```

上述源码启动要求 PostgreSQL 基础镜像已在本机（首次先执行 `docker compose pull postgres`）。BuildKit 缓存 npm、Go modules 和 Go 编译产物。

## 开发及验收

- [架构](docs/architecture.md)
- [安装、限制和验证状态](docs/operations.md)
- [Google Drive 上传引擎选择](docs/upload-engines.md)
- [Telegram 独立联调工具](docs/telegram-probe.md)

Go 1.27.4 / Node 22；正式发布时 Release 的 verify 执行前端构建、Go build/vet/race、数据库迁移、模拟备份集成、Docker 和全新 Compose 启动检查。日常 PR 和 main 推送仍执行安全及浏览器测试，完整编译、竞态与容器集成测试请在本地执行或在发布时验证。依赖锁文件已入库；完整自动化测试、安全扫描和容器部署检查由 CI 执行。前端 CI 使用 Chromium/WebKit 设备模拟检查 320px 小屏、iPhone、Android、iPad 与桌面布局、表单、导航、主题及横向溢出；通过后才允许发布镜像。浏览器测试使用模拟接口，不代替真实设备或真实服务验收，实际服务验收需使用授权测试账号。

```sh
(cd web && npm ci && npm run build)
go mod tidy -diff
go mod verify
go build ./...
go vet ./...
go test -race ./...
```

### 更新依赖

更新 Go 依赖后执行 `go mod tidy`，更新前端依赖后在 `web` 中执行 `npm install --package-lock-only --ignore-scripts`。将依赖声明与对应锁文件放入同一个 PR，复核并执行本地测试；完整 CI 在明确发布时运行。依赖锁生成工作流仅提供只读构建产物，不再自动写入分支。不要为了通过测试关闭漏洞扫描或手工伪造校验值。

## 版本管理

手动发布主分支镜像默认使用 `main-<12位提交>` 作为构建版本，保留 `latest` 与 `sha-<完整提交>` 镜像标签；手动指定 `version=vX.Y.Z` 时生成对应稳定版本镜像标签及版本信息，不自动创建 Git 标签。未指定稳定版本的构建不冒充正式发行版本。应用和前端展示同一二进制的版本、完整 Git Commit、UTC 构建时间、Go 版本与平台；不同 CPU 架构的实际构建时间可以不同。

```sh
docker compose exec app server --version
curl -fsS -H "Authorization: Bearer $TGB_ADMIN_TOKEN" http://127.0.0.1:8080/api/version
```

`/api/version` 要求管理令牌，`/api/health` 仅返回服务名与存活状态。未配置数据库时服务启动失败，而不是启动无业务功能的预览服务；明确设置 `TGB_ENABLE_WORKERS=false` 的只读运维模式仍保留。本地未注入构建参数时显示 local、unknown 和空构建时间。

## 官网与隐私政策

官网、隐私政策和 React 管理后台由同一个 Go 服务提供，源码位于 [`website/`](./website/) 与 [`web/`](./web/)：
- 唯一官网及服务域名：<https://tg-backup.hcsi.cc/>
- 隐私政策：<https://tg-backup.hcsi.cc/privacy>
- 管理后台：<https://tg-backup.hcsi.cc/admin/>
- 后端 API：`/api/*`
- 页面、路由与部署说明：[website/README.md](./website/README.md)

官网静态文件与管理后台一起嵌入 TelegramBackup Go Docker 镜像。Cloudflare 只负责 DNS、Tunnel、CDN 和安全防护，不部署 Worker；香港服务器上的同一个 `telegram-backup` 容器提供官网、管理后台和 API。
