// Check the JS the HTML asks a browser to load before any tool opens.
// Compare the same compressor across builds. Gateway wire bytes are checked separately.
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { join } from "node:path";
import { gzipSync } from "node:zlib";

const dist = process.env.EZ_CODE_WEB_DIST ?? "dist";
const html = readFileSync(join(dist, "index.html"), "utf8");
const files = new Set();
for (const [tag] of html.matchAll(/<(?:script|link)\b[^>]*>/gi)) {
  if (tag.startsWith("<link") && !/rel=["']modulepreload["']/.test(tag)) continue;
  const path = /(?:src|href)=["']([^"']+)["']/.exec(tag)?.[1];
  assert.match(path ?? "", /^\/assets\/[\w.-]+\.m?js$/, tag);
  files.add(path);
}
assert(files.size > 0, "No entry scripts found");
let raw = 0;
let gzip = 0;
for (const path of files) {
  const data = readFileSync(join(dist, path));
  raw += data.length;
  gzip += Math.min(data.length, gzipSync(data, { level: 9 }).length);
}
console.log(JSON.stringify({ files: [...files], raw, gzip }));
assert(raw <= 3_400_000 && gzip <= 1_150_000, "Initial JavaScript size exceeds the build budget");
