# Google Drive 上传引擎

## 可选引擎

通过项目目录的 .env 设置：

~~~dotenv
TGB_UPLOAD_ENGINE=native
TGB_UPLOAD_WORKERS=2
~~~

- native（默认）：Go 原生 Google Drive API 可恢复上传，支持持久化上传会话、Drive 确认偏移、文件/目录 ID 意图及不同文件并行上传。
- rclone：恢复原来的 rclone copyto 上传和上传后校验。凭据仍从数据库解密到私有 tmpfs 配置；同一云盘操作由共享远端锁串行化，因此该模式下同一云盘同时只会传输一个文件。

TGB_UPLOAD_ENGINE 与 TGB_UPLOAD_WORKERS 相互独立。Worker 数量为 1 并不会自动切换为 rclone；若要恢复旧上传方式，必须明确设置 TGB_UPLOAD_ENGINE=rclone。rclone 模式建议同时设置 TGB_UPLOAD_WORKERS=1，避免多个 Worker 排队争用同一远端锁。

## 切换方式

修改 .env 后重建 app 容器：

~~~sh
docker compose config | grep -E 'TGB_UPLOAD_(ENGINE|WORKERS):'
docker compose up -d --no-deps app
docker compose exec app printenv TGB_UPLOAD_ENGINE TGB_UPLOAD_WORKERS
~~~

切回 native 时将 TGB_UPLOAD_ENGINE 改为 native，再执行相同的重建命令。只执行 docker compose restart 不会更新容器环境变量。重建不会删除数据库、暂存目录、云端文件或断点。

## Native 与 rclone 的安全交接

native 会在向 Drive 创建对象之前持久化预分配的文件/目录 ID，并将上传会话加密保存。rclone 不支持复用这些 native 预分配 ID，因此不能无条件接管未完成的 native 上传。

切换到 rclone 后：

1. 如果目标文件尚未在 Drive 中出现，但数据库已有 native 预留 ID，rclone 会拒绝上传，避免创建第二个 ID。将引擎切回 native 后重试即可按原 ID 和会话恢复。
2. 如果目标文件已经存在，rclone 会先检查 Drive 对象 ID 是否与 native 意图一致，再使用 immutable/checksum 规则验证内容；不会覆盖不一致的已有文件。
3. 对没有 native 意图的新路径，程序先通过原生 Drive API 创建父目录并持久化目录 ID，再由 rclone 传输文件；目录创建与 native 上传共用命名空间锁。已有 native 文件意图不会阻止创建无关的新目录。切回 native 后，native 会按路径发现并校验这些已有文件。

引擎是进程启动时配置。重建 app 会停止当前进程；未完成的 River 任务会按现有队列恢复机制重试，并使用新进程配置的引擎。若 rclone 无法安全接管某个 native 预留对象，任务会失败并给出切回 native 的提示，不会自动丢弃预留 ID。

## 选择建议

- 想使用当前推荐方案：native，上传并发从 2 开始观察。
- 想复现旧版行为或做性能对照：rclone + TGB_UPLOAD_WORKERS=1。
- 不要为了切换引擎删除 drive_object_intents、上传会话、数据库或 data/ 目录。
