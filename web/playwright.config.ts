import { defineConfig } from "@playwright/test";

// Chromium unless a run names WebKit (scripts/test-stack does, for the specs
// whose behavior differs between engines). Anything else is a typo, and a
// typo must not quietly run Chromium again.
const browser = process.env.EZ_PLAYWRIGHT_BROWSER || "chromium";
if (browser !== "chromium" && browser !== "webkit") {
  throw new Error(`EZ_PLAYWRIGHT_BROWSER must be chromium or webkit, not "${browser}"`);
}

export default defineConfig({
  testDir: "tests",
  testMatch: "**/*.pw.ts",
  workers: 1,
  timeout: 60000,
  // A failed live test leaves its trace and last screen in the --output
  // directory; passing tests leave nothing.
  use: { browserName: browser, trace: "retain-on-failure", screenshot: "only-on-failure" },
  // A skipped test fails the run: see tests/no-skips-reporter.ts.
  reporter: [["list"], ["./tests/no-skips-reporter.ts"]],
});
