# TelegramBackup 官网

本目录是 TelegramBackup 官网与隐私政策的唯一源码入口。静态页面由项目自己的 Go 服务提供，与 React 管理后台一起打包进同一个 Docker 镜像，不部署到 Cloudflare Workers。

## 目录结构

```text
website/
├── public/
│   ├── index.html       # 官网首页
│   ├── privacy.html     # 隐私政策
│   ├── robots.txt       # 搜索引擎抓取规则
│   └── sitemap.xml      # 公开页面站点地图
├── assets.go            # Go embed 入口
└── scripts/
    └── verify.mjs       # 页面、域名与路由检查
```

## URL 路由

- `/`：`public/index.html`
- `/privacy`、`/privacy/`：`public/privacy.html`
- `/robots.txt`：`public/robots.txt`
- `/sitemap.xml`：`public/sitemap.xml`
- `/admin/`：React 管理后台
- `/api/*`：Go 后端 API
- 官网其他未知路径：HTTP 404

## 本地检查

需要 Node.js 22 或更新版本：

```sh
node website/scripts/verify.mjs
(cd web && npm ci --no-audit --no-fund && npm run build)
go test ./...
```

生产环境使用仓库根目录的 Dockerfile 构建一个镜像；官网、管理后台和 API 随同一个 Go 容器发布。香港服务器通过 Cloudflare Tunnel 将唯一公开域名 `tg-backup.hcsi.cc` 转发到 `http://telegram-backup:80`。Cloudflare 仅承担 DNS、Tunnel、CDN 和安全防护，不运行官网 Worker。
