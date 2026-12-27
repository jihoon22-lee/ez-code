import { createHash } from "node:crypto";
import { mkdirSync, readFileSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import { constants, gzipSync, zstdCompressSync, zstdDecompressSync } from "node:zlib";
import { defineConfig, type Plugin } from "vite";
import tailwindcss from "@tailwindcss/vite";

const digest = (bytes: Buffer) => createHash("sha256").update(bytes).digest("hex");

// Keep compression off the first request. HTTP zstd has an 8 MiB maximum
// window (RFC 9659). Only add a variant if it beats gzip by at least 5%.
function encodedAssets(): Plugin {
  return {
    name: "ez-code-encoded-assets",
    apply: "build",
    enforce: "post",
    writeBundle({ dir }, bundle) {
      if (!dir) throw Error("Missing web output directory");
      const target = join(dir, ".encoded");
      mkdirSync(target, { recursive: true });
      const manifest: Record<string, Record<string, string>> = {};
      for (const [name, item] of Object.entries(bundle)) {
        if (!/^assets\/[^/]+-[\w-]{8}\.(?:m?js|css)$/.test(name)) continue;
        const original = readFileSync(join(dir, name));
        if (original.length < 32 * 1024 || original.length > 16 * 1024 * 1024) continue;
        const gzip = gzipSync(original, { level: 9 });
        const zstd = zstdCompressSync(original, { params: {
          [constants.ZSTD_c_compressionLevel]: 19,
          [constants.ZSTD_c_windowLog]: 23,
        } });
        const entry: Record<string, string> = { source: digest(original) };
        if (zstd.length <= gzip.length * 0.95) {
          if (!zstdDecompressSync(zstd).equals(original)) throw Error("Invalid zstd output: " + name);
          entry.zstd = digest(zstd);
          writeFileSync(join(target, entry.zstd), zstd);
        }
        // Precompress the entry and styles for browsers that require gzip.
        // Lazy chunks keep the Gateway's bounded, on-demand gzip cache.
        if ((item.type === "chunk" ? item.isEntry : name.endsWith(".css")) && gzip.length < original.length) {
          entry.gzip = digest(gzip);
          writeFileSync(join(target, entry.gzip), gzip);
        }
        if (entry.zstd || entry.gzip) manifest["/" + name] = entry;
      }
      writeFileSync(join(target, "manifest.json"), JSON.stringify(manifest));
    },
  };
}

export default defineConfig({
  plugins: [tailwindcss(), encodedAssets()],
  worker: { format: "es" },
  // Preserve dynamic import boundaries. A manual vendor chunk can pull
  // entire optional tools into the entry via a shared helper.
  build: { license: { fileName: "web-third-party-licenses.txt" } },
});
