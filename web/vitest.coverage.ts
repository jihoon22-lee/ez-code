import { mkdtempSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { defineConfig, mergeConfig } from "vitest/config";
import vite from "./vite.config.ts";

const reportsDirectory = mkdtempSync(join(tmpdir(), "ez-web-coverage-"));
console.info("Coverage", reportsDirectory);

export default mergeConfig(vite, defineConfig({
  test: {
    coverage: {
      provider: "istanbul",
      include: ["src/**/*.{ts,tsx}"],
      exclude: ["src/**/*.test.{ts,tsx}", "src/**/*.d.ts"],
      reporter: ["text-summary", "json-summary", "json"],
      reportsDirectory,
      thresholds: {
        statements: 60,
        branches: 55,
        "src/components/ChatPane.tsx": { statements: 35 },
        "src/components/Composer.tsx": { statements: 35 },
      },
    },
  },
}));
