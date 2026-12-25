// Check the JS the HTML asks a browser to load before any tool opens.
// Compare the same compressor across builds. Gateway wire bytes are checked separately.
import assert from "node:assert/strict";
import { createHash } from "node:crypto";
import { readFileSync } from "node:fs";
import { join } from "node:path";
import { constants, gunzipSync, gzipSync, zstdDecompressSync } from "node:zlib";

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
// Decompress every variant, including lazy chunks. Check the same hashes
// the Gateway uses before it sends the bytes.
const variants = join(dist, ".encoded");
const manifest = JSON.parse(readFileSync(join(variants, "manifest.json"), "utf8"));
const digest = (data) => createHash("sha256").update(data).digest("hex");
function readVariant(id) {
  assert.match(id, /^[0-9a-f]{64}$/);
  const data = readFileSync(join(variants, id));
  assert.equal(digest(data), id);
  return data;
}
let extra = 0;
for (const [path, entry] of Object.entries(manifest)) {
  assert.match(path, /^\/assets\/[\w.-]+\.(?:m?js|css)$/);
  const source = readFileSync(join(dist, path));
  assert.equal(digest(source), entry.source, path);
  const gzip = entry.gzip ? readVariant(entry.gzip) : gzipSync(source, { level: 9 });
  if (entry.gzip) {
    assert.ok(gunzipSync(gzip).equals(source), path);
    extra += gzip.length;
  }
  if (entry.zstd) {
    const encoded = readVariant(entry.zstd);
    assert.ok(encoded.length <= gzip.length * 0.95, path);
    const decoded = zstdDecompressSync(encoded, { params: { [constants.ZSTD_d_windowLogMax]: 23 } });
    assert.ok(decoded.equals(source), path);
    extra += encoded.length;
  }
}

let raw = 0;
let gzip = 0;
let zstd = 0;
for (const path of files) {
  const data = readFileSync(join(dist, path));
  const entry = manifest[path];
  const gz = Math.min(data.length, gzipSync(data, { level: 9 }).length);
  raw += data.length;
  gzip += gz;
  zstd += entry?.zstd ? readVariant(entry.zstd).length : gz;
}
console.log(JSON.stringify({ files: [...files], raw, gzip, zstd, extra }));
assert(raw <= 900_000 && gzip <= 300_000 && zstd <= 270_000, "Initial JavaScript size exceeds the build budget");
assert(zstd <= gzip * 0.95, "Entry zstd saving under 5%");
