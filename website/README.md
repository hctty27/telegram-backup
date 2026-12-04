# TelegramBackup 官网

本目录是 TelegramBackup 官网与隐私政策的唯一源码入口，由 Cloudflare Worker `tg-backup-site` 提供服务。

## 目录结构

```text
website/
├── public/
│   ├── index.html       # 官网首页
│   ├── privacy.html     # 隐私政策
│   └── robots.txt       # 搜索引擎抓取规则
├── src/
│   └── index.js         # Worker 路由与安全响应头
└── wrangler.toml        # Cloudflare Workers 配置
```

## 本地预览

需要 Node.js 22 或更新版本：

```sh
cd website
npx wrangler@4 dev
```

本地预览地址由 Wrangler 输出，默认使用 `http://localhost:8787`。

## 部署

部署前需要登录有权管理该 Cloudflare 账号的用户：

```sh
cd website
npx wrangler@4 login
npx wrangler@4 deploy
```

Worker 名称固定为 `tg-backup-site`。生产自定义域名由 Cloudflare Worker 现有配置管理；不要在未检查现有域名绑定的情况下另建 Worker 或删除旧绑定。

## URL 路由

- `/`：`public/index.html`
- `/privacy`、`/privacy/`：`public/privacy.html`
- `/robots.txt`：`public/robots.txt`
- 其他路径：返回 HTTP 404
- 仅允许 GET / HEAD；其他方法返回 HTTP 405

静态资源由 Cloudflare Workers Assets 提供，Worker 负责干净的隐私政策路由、404/405 和安全响应头。
