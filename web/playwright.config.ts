import { defineConfig } from "@playwright/test";
export default defineConfig({
  testDir: "tests",
  testMatch: "**/*.pw.ts",
  workers: 1,
  timeout: 60000,
  // A failed live test leaves its trace and last screen in the --output
  // directory; passing tests leave nothing.
  use: { browserName: "chromium", trace: "retain-on-failure", screenshot: "only-on-failure" },
  reporter: "list",
});
