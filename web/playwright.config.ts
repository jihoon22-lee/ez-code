import { defineConfig } from "@playwright/test";
export default defineConfig({
  testDir: "tests",
  testMatch: "**/*.pw.ts",
  workers: 1,
  timeout: 60000,
  use: { browserName: "chromium", trace: "off", screenshot: "off" },
  reporter: "list",
});
