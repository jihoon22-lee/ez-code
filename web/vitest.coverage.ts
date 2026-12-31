import { mkdtempSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { defineConfig, mergeConfig } from "vitest/config";
import vite from "./vite.config.ts";

const reportsDirectory = mkdtempSync(join(tmpdir(), "ez-web-coverage-"));
console.info("Coverage", reportsDirectory);

export default mergeConfig(vite, defineConfig({
  test: {
    setupFiles: ["./tests/vitest-setup.ts"],
    css: { include: [/\/src\/theme\.css/] }, // see vitest.config.ts
    coverage: {
      provider: "istanbul",
      include: ["src/**/*.{ts,tsx}"],
      exclude: ["src/**/*.test.{ts,tsx}", "src/**/*.d.ts"],
      reporter: ["text-summary", "json-summary", "json"],
      reportsDirectory,
      thresholds: {
        statements: 80,
        branches: 75,
        functions: 80,
        "src/components/ChatPane.tsx": { statements: 70, branches: 60 },
        "src/components/Composer.tsx": { statements: 65, branches: 60 },
        "src/components/AppShell.tsx": { branches: 60 },
        "src/components/AttentionCard.tsx": { branches: 80 },
        "src/components/approval/**": { branches: 80 },
        "src/components/ProjectBoundary.tsx": { branches: 80 },
        "src/components/tools/ExtensionsPanel.tsx": { branches: 60 },
        "src/components/tools/FilesPanel.tsx": { branches: 65 },
        "src/components/tools/GitPanel.tsx": { branches: 65 },
        "src/components/tools/TerminalPanel.tsx": { branches: 65 },
        "src/lib/inline-ui.ts": { branches: 80 },
        "src/store/app-store.ts": { branches: 75 },
      },
    },
  },
}));
