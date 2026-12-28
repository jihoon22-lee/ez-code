import { defineConfig } from "@playwright/test";

// Chromium unless a run names WebKit or Firefox (scripts/test-stack and CI
// exercise all three engines). Anything else is a typo, and a typo must not
// quietly run Chromium again.
const browser = process.env.EZ_PLAYWRIGHT_BROWSER || "chromium";
if (browser !== "chromium" && browser !== "webkit" && browser !== "firefox") {
  throw new Error(`EZ_PLAYWRIGHT_BROWSER must be chromium, webkit, or firefox, not "${browser}"`);
}

export default defineConfig({
  testDir: "tests",
  testMatch: "**/*.pw.ts",
  workers: 1,
  timeout: 60000,
  // A failed live test leaves its trace and last screen in the --output
  // directory; passing tests leave nothing.
  // Default browser locale is ko-KR for existing Korean E2E specs; English E2E specs
  // override via EZ_PLAYWRIGHT_LOCALE=en-US or per-context { locale: "en-US" }.
  use: {
    browserName: browser,
    locale: process.env.EZ_PLAYWRIGHT_LOCALE || "ko-KR",
    trace: "retain-on-failure",
    screenshot: "only-on-failure",
  },
  // A skipped test fails the run: see tests/no-skips-reporter.ts.
  reporter: [["list"], ["./tests/no-skips-reporter.ts"]],
});
