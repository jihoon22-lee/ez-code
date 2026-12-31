import { defineConfig, mergeConfig } from "vitest/config";
import vite from "./vite.config.ts";

export default mergeConfig(vite, defineConfig({
  test: {
    setupFiles: ["./tests/vitest-setup.ts"],
    // Without this a stylesheet is an empty string, also for text-size.test.ts,
    // which reads it.
    css: { include: [/\/src\/theme\.css/] },
  },
}));
