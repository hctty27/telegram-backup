import assert from "node:assert/strict";
import { readFile } from "node:fs/promises";

const [home, privacy, robots, worker, wrangler] = await Promise.all([
  readFile(new URL("../public/index.html", import.meta.url), "utf8"),
  readFile(new URL("../public/privacy.html", import.meta.url), "utf8"),
  readFile(new URL("../public/robots.txt", import.meta.url), "utf8"),
  readFile(new URL("../src/index.js", import.meta.url), "utf8"),
  readFile(new URL("../wrangler.toml", import.meta.url), "utf8"),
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
assert.doesNotMatch(home, /testnb\.me/i);
assert.doesNotMatch(privacy, /testnb\.me/i);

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
assert.match(robots, /Allow: \/\s*$/);
assert.match(worker, /env\.ASSETS\.fetch/);
assert.match(worker, /\/index\.html/);
assert.match(worker, /\/privacy\.html/);
assert.match(worker, /Method Not Allowed/);
assert.match(worker, /404 Not Found/);
assert.match(worker, /content-security-policy/);
assert.match(wrangler, /name = "tg-backup-site"/);
assert.match(wrangler, /directory = "\.\/public"/);
assert.match(wrangler, /run_worker_first = true/);
assert.match(wrangler, /\[previews\]/);

console.log("TelegramBackup website checks passed.");
