import assert from "node:assert/strict";
import { readFile } from "node:fs/promises";

const [home, privacy, robots, sitemap, router, main, vite, dockerfile] = await Promise.all([
  readFile(new URL("../public/index.html", import.meta.url), "utf8"),
  readFile(new URL("../public/privacy.html", import.meta.url), "utf8"),
  readFile(new URL("../public/robots.txt", import.meta.url), "utf8"),
  readFile(new URL("../public/sitemap.xml", import.meta.url), "utf8"),
  readFile(new URL("../../internal/api/dashboard.go", import.meta.url), "utf8"),
  readFile(new URL("../../cmd/server/main.go", import.meta.url), "utf8"),
  readFile(new URL("../../web/vite.config.ts", import.meta.url), "utf8"),
  readFile(new URL("../../Dockerfile", import.meta.url), "utf8"),
]);

function block(source, startMarker, endMarker) {
  const start = source.indexOf(startMarker);
  const end = source.indexOf(endMarker, start);
  assert.ok(start >= 0 && end >= 0, `Missing block: ${startMarker}`);
  return source.slice(start, end + endMarker.length);
}

assert.match(home, /<title>TelegramBackup/);
assert.match(home, /https:\/\/tg-backup\.hcsi\.cc\//);
assert.match(privacy, /<title>隐私政策/);
assert.match(privacy, /https:\/\/tg-backup\.hcsi\.cc\/privacy/);
assert.match(privacy, /https:\/\/www\.googleapis\.com\/auth\/drive/);
assert.match(privacy, /Google API Services User Data Policy/);
assert.match(privacy, /Cloudflare DNS、Tunnel/);
assert.doesNotMatch(home, /testnb\.me|tgb\.hcsi\.cc/i);
assert.doesNotMatch(privacy, /testnb\.me|tgb\.hcsi\.cc|Cloudflare Workers/i);

const homeHeader = block(home, "<header>", "</header>");
const privacyHeader = block(privacy, "<header>", "</header>");
assert.equal(
  homeHeader.replace('href="#features"', 'href="/#features"'),
  privacyHeader,
  "Privacy page header must match the homepage header",
);
assert.equal(
  block(home, "<footer", "</footer>"),
  block(privacy, "<footer", "</footer>"),
  "Privacy page footer must match the homepage footer",
);

assert.match(robots, /User-agent: \*/);
assert.ok(robots.includes("Allow: /"));
assert.ok(robots.includes("Disallow: /admin"));
assert.ok(robots.includes("Disallow: /api/"));
assert.ok(robots.includes("Sitemap: https://tg-backup.hcsi.cc/sitemap.xml"));
assert.ok(!robots.includes("testnb.me"));
assert.ok(!robots.includes("tgb.hcsi.cc"));
const sitemapURLs = [...sitemap.matchAll(new RegExp("<loc>([^<]+)</loc>", "g"))].map((match) => match[1]);
assert.deepEqual(sitemapURLs, [
  "https://tg-backup.hcsi.cc/",
  "https://tg-backup.hcsi.cc/privacy",
]);
assert.ok(!sitemap.includes("testnb.me"));
assert.ok(!sitemap.includes("tgb.hcsi.cc"));
assert.ok(router.includes('r.Get("/admin/*",adminHandler)'));
assert.ok(router.includes('r.Get("/",siteHandler)'));
assert.doesNotMatch(router, /u\.Path="\/index\.html"/);
assert.ok(router.includes('r.Get("/*",siteHandler)'));
assert.match(router, /\/privacy\.html/);
assert.match(main, /website\.Assets\(\)/);
assert.match(main, /NewApplicationRouter/);
assert.match(vite, /base:"\/admin\/"/);
assert.match(dockerfile, /COPY website\/assets\.go/);
assert.match(dockerfile, /COPY website\/public\//);

console.log("TelegramBackup website and unified-route checks passed.");
