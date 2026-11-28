# 运维与验收

## 配置

首次安装按 [README](../README.md) 生成独立密钥。不要覆盖已存在的 .env 或删除生产数据目录。默认宿主机地址 0.0.0.0:8080，容器内 HTTP 端口 80，单应用实例。应用、数据库、迁移容器分别固定命名为 telegram-backup、telegram-backup-postgres、telegram-backup-migrate；Compose 服务仍为 app、postgres、migrate，默认使用项目目录内的 bind mounts。固定容器名不支持同一宿主机并行部署多个实例。应用继续以非 root 用户运行，容器网络命名空间的非特权端口起点设为 80，不增加 Linux capabilities。

- TGB_IMAGE：应用与迁移容器共用的镜像，默认 ghcr.io/hctty27/telegram-backup:latest；可用固定 tag 或 digest。
- TGB_BIND_ADDR：宿主机监听地址（默认 0.0.0.0，可设为 127.0.0.1 限制本机访问）。
- TGB_PORT：宿主机监听端口（默认 8080）。公网访问应使用防火墙限制来源及 HTTPS 代理。
- TGB_DB_PASSWORD：数据库密码（推荐随机十六进制）。
- TGB_ADMIN_TOKEN：管理令牌。
- TGB_ENCRYPTION_KEY：32 字节随机密钥的十六进制表示，务必安全备份。
- TGB_ENABLE_WORKERS：是否启动备份任务。
- TGB_CACHE_GIB / TGB_MIN_FREE_GIB：缓存上限与磁盘保留空间。
- TGB_GOOGLE_REDIRECT_URI：可选 Google Web OAuth 完整回调 URL。

应用默认数据目录 /var/lib/telegram-backup，Compose 项目 telegram-backup，宿主机持久目录 `data/app` → `/var/lib/telegram-backup`、`data/postgres` → `/var/lib/postgresql`（PG18 数据位于 `18/docker`），数据库 telegram_backup。首次部署需按 README 初始化目录及权限；应用以 UID/GID 10001 运行，不允许 Compose 隐式创建 root 所有的应用目录。管理接口统一为 /api/，健康检查 /api/health、/api/ready。

## Google Drive

创建专用云盘目录并启用 Drive API。可通过可信桌面执行 rclone authorize drive 后导入 OAuth Token JSON（需包含 refresh_token），或配置 Web OAuth client，回调填写 https://YOUR-HOST/api/oauth/google/callback，设置 TGB_GOOGLE_REDIRECT_URI 后重建应用。仪表盘与回调必须使用同一 origin。反向代理不得记录授权回调查询字符串。不要公开密钥、会话、授权令牌或 QR。

服务端加密存储 OAuth 配置，使用私有 tmpfs 配置执行 rclone，并持久化刷新后的令牌。注册时检查列表访问，不保证写权限；必须实际上传测试。使用专属归档目录，避免其它程序并发修改同名对象。

## 验收

正式发布的完整自动化验证覆盖前端构建、Go 编译/Vet/Race、依赖安全扫描、数据库迁移、模拟备份、真实本地 rclone 防覆盖回归及 Docker Compose 空库启动。日常 PR 和 main 推送仅运行 security、browser；双架构 verify 仅在仓库所有者明确触发 main Release 时执行（手动勾选 publish，或新建标题和正文完全符合 README 规定且绑定当前 main SHA 的 Issue），所有检查通过后才发布镜像。普通 CI 与 Release 使用独立并发组，发布串行排队，不会因日常提交而取消；过期 main 提交仍禁止发布。security 与 browser 通过 checks.yml 共用同一套定义。参见 [Actions](https://github.com/hctty27/telegram-backup/actions)。

真实服务联调由有权限的操作员完成：独立测试账号及群组，完成 QR/2FA，配置专用 Drive 文件夹，测试历史扫描、新图片/视频、断线恢复、下载中断重启、文件内容校验、本地自动清理、磁盘压力暂停和失败任务重试。真实 Telegram/Drive 联调尚未完成。

未知大小或超过缓存上限的文件标为 blocked。缓存不足时暂停下载并继续上传和清理；非活跃未验证部分文件可能被回收。未支持的媒体格式、消息编辑和超出差量窗口后已删除的消息无法保证备份。前端分页、筛选、配置热更新仍可继续改善。

## 数据保护

旧命名卷不再用于默认部署，不会自动迁移或删除。需要保留历史数据时先停止旧服务、备份数据库及应用数据并保留原密钥，再单独迁移；明确全新部署时初始化空的 data/ 目录即可。`docker compose down` 不会删除直接挂载的 data/，请勿手动删除生产数据。

## 群组传输控制与队列背压

管理页面统一使用启用、暂停、恢复备份操作；暂停和恢复通过独立接口事务性设置三个阶段，保存扫描间隔不会改变运行状态。旧版 API 和数据库字段暂时兼容保留，部分启用的旧策略明确显示且不会自动变更，管理员可以主动统一为启用或暂停。暂停不取消 River 任务，已开始的传输允许完成，之后不开始新传输；已校验媒体仍可清理。暂停扫描期间 Telegram 新消息依赖恢复后的历史补偿。恢复保留历史游标、下载断点和已有云端校验记录。

实时媒体先持久化，历史扫描按群组积压 500/200 高低水位调节；每轮最多分派 500 个新下载任务，每群组最多约 500 个活跃媒体（旧积压、手动重试和阶段交接可短暂超出）。实时发现的持久化元数据不受这个上限限制，避免在队列满时丢消息。暂停的群组不会占用其他群组的分派额度。历史扫描按页检查水位，一页可使发现数量略超上限。群组管理展示实际任务及源文件大小，不是剩余网络传输字节数。Google Drive 上传中断后的字节级续传取决于存储适配器，不能承诺。

## 任务取消与群组停止

取消请求在数据库事务中锁定媒体及相关活跃 River Job，并持久化取消标记。运行中任务通过 River 的协作式取消信号请求退出；在任务退出前显示取消中，拒绝重试。下载交接和上传验证提交时重新检查取消标记。若远端验证已提交并进入待清理状态，则保留原有安全清理流程。取消不删除本地文件、断点或云端副本；已取消记录不再自动入队，管理员可主动重试。上传中断后重试须重新检查远端文件。

群组停止同时关闭扫描、下载和上传，并取消该群组所有未完成且可取消的媒体，保留已完成、待清理及受限记录。运行中任务尚未退出时显示停止中；退出后显示已停止。重新启动继续沿用原游标，不自动恢复已取消任务。大量积压群组的停止操作在单事务中执行，需验证大规模数据下的锁等待与性能。

取消后的本地残留仍占用磁盘容量，需后续明确安全清理机制；未验证的部分文件仍受现有缓存回收规则约束。迁移回滚前必须处理取消及停止记录，避免旧版本恢复已取消任务。
