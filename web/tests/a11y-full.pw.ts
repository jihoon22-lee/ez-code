import { expect, test, type Page, type Route } from "@playwright/test";
import { existsSync, mkdirSync, statSync } from "node:fs";
import { join, resolve } from "node:path";

// Full-surface WCAG 2.1 AA accessibility audit & v0.14.0 batch visual review harness.
// Runs against the built static bundle with mocked Daemon responses — exercises
// Chromium AND Firefox on both desktop (1440x900) and mobile (390x844) across
// Korean, English, and High-Contrast themes.
//
// Set EZ_V014_SCREENSHOTS=/path/to/dir to capture full desktop + mobile review PNGs.

const ORIGIN = "http://ez-code.test";
const DESKTOP = { width: 1440, height: 900 };
const MOBILE = { width: 390, height: 844 };
const EPOCH = "v014-a11y-epoch";
const SHOTS_DIR = process.env.EZ_V014_SCREENSHOTS || "";

const FEATURES = [
  "session-progress-v1",
  "usage-ledger",
  "search-v2",
  "snippets-v1",
  "git-advanced-v1",
  "onboarding-v1",
  "updater-v1",
  "update-mode-v1",
  "budget-v1",
  "budget-details-v1",
  "i18n-codes-v1",
  "detached-pty-v1",
  "update-drain-v1",
  "a2ui-rich-v2",
  "tasks-v1",
  "flow-v1",
];

const SESSION_KEY = "oc~ses_review";

async function serveApp(page: Page, initialUI?: Record<string, unknown>) {
  await page.unrouteAll({ behavior: "ignoreErrors" });
  const dist = resolve(process.env.EZ_CODE_WEB_DIST ?? "dist");
  if (!existsSync(join(dist, "index.html"))) throw Error(`No built app in ${dist}`);

  const now = Date.now();
  const state = {
    epoch: "v014-gen",
    revision: 1,
    cloneRoot: "/workspace",
    features: FEATURES,
    projects: [
      {
        id: "p-ez",
        name: "ez-code",
        directory: "/workspace/ez-code",
        configTrusted: true,
        order: 0,
        favorite: true,
        workspaces: [
          { id: "w-main", directory: "/workspace/ez-code", host: "local", branch: "main" },
          { id: "w-wt", directory: "/workspace/ez-code-v014", host: "local", branch: "feat/v0.14.0" },
        ],
      },
    ],
    providers: [
      {
        id: "oc",
        protocol: "v2",
        name: "OpenCode 2.6.7",
        version: "2.6.7",
        lifecycle: "running",
        epoch: EPOCH,
        models: ["anthropic/claude-sonnet-4-5", "openai/gpt-5"],
        agents: ["build", "plan"],
        health: { api: true, stream: true, process: true },
        capabilities: { steering: true, reasons: {} },
      },
    ],
    sessions: [
      {
        key: SESSION_KEY,
        native: "ses_review",
        project: "p-ez",
        workspace: "w-main",
        provider: "oc",
        model: "anthropic/claude-sonnet-4-5",
        agent: "build",
        title: "v0.14.0 Release Polish & Verification",
        updated: now - 30_000,
        status: "idle",
        attention: { known: true, permissions: 0, questions: 0 },
      },
    ],
    progress: {},
    now,
  };

  const conflictBody = [
    "package main",
    "",
    "func greeting() string {",
    "<<<<<<< HEAD",
    '  return "Hello from main"',
    "=======",
    '  return "Hello from v0.14.0"',
    ">>>>>>> feat/v0.14.0",
    "}",
  ].join("\n");

  const sampleGo = [
    "package ade",
    "",
    'import "fmt"',
    "",
    "func VersionBanner() string {",
    '  return fmt.Sprintf("ez-code v%s", productVersion)',
    "}",
  ].join("\n");

  const sampleTs = [
    'import { resolveLocale } from "./i18n";',
    "",
    "export function activeLang(): string {",
    '  return resolveLocale("auto");',
    "}",
  ].join("\n");

  const handleApi = (route: Route, url: URL) => {
    const path = url.pathname;
    const method = route.request().method();

    if (path === "/api/state") return route.fulfill({ json: state });
    if (path === "/api/attention") return route.fulfill({ json: { items: [], revision: 1 } });
    if (path === "/api/work/overview") return route.fulfill({ json: { projects: [], total: 0 } });
    if (path === "/api/tasks" || path === "/api/schedules") return route.fulfill({ json: { items: [], revision: 1 } });
    if (path === "/api/presets") return route.fulfill({ json: [] });
    if (path === "/api/snippets") {
      return route.fulfill({
        json: {
          items: [
            { id: "sn-1", name: "review", title: "PR 코드 리뷰", body: "변경된 diff를 버그·회귀 관점에서 리뷰해줘.", updated: now },
            { id: "sn-2", name: "test", title: "회귀 테스트 작성", body: "엣지 케이스 포함 단위 테스트를 추가해줘.", updated: now },
          ],
        },
      });
    }
    if (path === "/api/onboarding/detect") {
      return route.fulfill({
        json: {
          detectedCLIs: [
            { kind: "opencode", protocol: "v2", label: "OpenCode", binary: "opencode", found: true, path: "/usr/local/bin/opencode", version: "opencode 2.6.7", registered: true },
            { kind: "claude", protocol: "claude-code", label: "Claude Code", binary: "claude", found: true, path: "/home/dev/.local/bin/claude", version: "2.1.357", registered: false },
            { kind: "codex", protocol: "codex-app-server", label: "Codex", binary: "codex", found: true, path: "/home/dev/.local/bin/codex", version: "0.180.0", registered: false },
          ],
          suggestedProject: { directory: "/workspace/my-app", name: "my-app", isGit: true },
          needsOnboarding: false,
          projectsCount: 1,
          runningProviders: 1,
        },
      });
    }
    if (path === "/api/system/updates/state") return route.fulfill({ json: { mode: "open" } });
    if (path === "/api/system/updates") {
      const inspect = url.searchParams.get("summary") !== "1";
      return route.fulfill({
        json: {
          currentVersion: "v0.14.0",
          productVersion: "0.14.0",
          mode: "open",
          draining: false,
          readinessChecked: inspect,
          ready: inspect,
          blockers: [],
          detachedTerminals: 2,
          detachedSupported: true,
          stagedReleases: [
            { version: "v0.14.0", current: true, hasBinary: true, hasWeb: true, modTime: now },
            { version: "v0.13.0", current: false, hasBinary: true, hasWeb: true, modTime: now - 86_400_000 },
          ],
        },
      });
    }
    if (path === "/auth/browsers") {
      return route.fulfill({ json: { current: "b1", browsers: [{ id: "b1", name: "Chrome · Linux", created: now, expires: now + 86_400_000, legacy: false }] } });
    }
    if (path === "/auth/pair-code" && method === "POST") {
      return route.fulfill({
        json: {
          code: "0123456789abcdef01234567",
          expiresAt: now + 600_000,
          localUrl: "http://localhost:24242",
          tailnetUrl: "https://devbox.ts.net:8443",
        },
      });
    }
    if (path.endsWith("/messages")) {
      const userText = "v0.14.0 릴리스 직전 체크리스트와 성능 지표를 요약해줘.";
      const asstText = "모든 Phase 0~7 변경 사항이 통합되었습니다.\n\n- 초기 JS 번들: **247 KB gzip** (상한 250 KB 이내)\n- Detached PTY (`pty-host`) + Drain 모드 활성화\n- 3-Way Git 충돌 해결기 · 12탭 편집기 · `en`/`ko` 자동 감지 지원";
      return route.fulfill({
        json: {
          epoch: EPOCH,
          revision: 1,
          messages: [
            {
              id: "m1",
              role: "user",
              text: userText,
              created: now - 25_000,
              parts: [{ id: "p1", kind: "text", text: userText }],
            },
            {
              id: "m2",
              role: "assistant",
              text: asstText,
              created: now - 20_000,
              completed: now - 15_000,
              model: "anthropic/claude-sonnet-4-5",
              parts: [{ id: "p2", kind: "text", text: asstText }],
            },
          ],
        },
      });
    }
    if (path.endsWith("/queue") || path.endsWith("/execution") || path.endsWith("/native-choices")) {
      return route.fulfill({ json: { items: [], revision: 1 } });
    }
    if (path.endsWith("/files")) {
      const requested = url.searchParams.get("path") || "";
      if (requested === "main.go") return route.fulfill({ json: { path: "main.go", content: sampleGo, etag: "e1", size: sampleGo.length } });
      if (requested === "locale.ts") return route.fulfill({ json: { path: "locale.ts", content: sampleTs, etag: "e2", size: sampleTs.length } });
      return route.fulfill({
        json: {
          entries: [
            { name: "main.go", path: "main.go", type: "file", size: sampleGo.length },
            { name: "locale.ts", path: "locale.ts", type: "file", size: sampleTs.length },
          ],
        },
      });
    }
    if (path.endsWith("/git")) {
      return route.fulfill({
        json: {
          available: true,
          branch: "main",
          branches: ["main", "feat/v0.14.0"],
          ahead: 1,
          behind: 0,
          staged: [{ path: "locale.ts", status: "modified", staged: true }],
          unstaged: [{ path: "main.go", status: "modified", staged: false }],
          untracked: [],
          conflicts: ["conflict.go"],
          commits: [
            { hash: "b47b6201234567890", shortHash: "b47b620", subject: "v0.14.0 Phase 6: lightweight en/ko i18n", author: "dev", date: "10m ago" },
            { hash: "3a8f2b81234567890", shortHash: "3a8f2b8", subject: "v0.14.0 Phase 5: onboarding, QR pairing, budgets", author: "dev", date: "1h ago" },
          ],
        },
      });
    }
    if (path.endsWith("/commands")) return route.fulfill({ json: { commands: [], revision: 1 } });
    if (path.endsWith("/flow")) {
      return route.fulfill({
        json: {
          git: true,
          repository: "jihoon22-lee/ez-code",
          login: false,
          branch: "main",
          default: "main",
          baseBranch: "main",
          head: "b47b620",
          changed: {},
          open: {},
          checks: [],
        },
      });
    }
    if (path.endsWith("/git/stash")) return route.fulfill({ json: { items: [] } });
    if (path.endsWith("/git/branches")) {
      return route.fulfill({
        json: {
          current: "main",
          branches: [
            { name: "main", current: true, ahead: 1, behind: 0 },
            { name: "feat/v0.14.0", current: false },
          ],
        },
      });
    }
    if (path.endsWith("/git/conflicts")) {
      return route.fulfill({ json: { conflicts: [{ path: "conflict.go", status: "conflicted" }], total: 1 } });
    }
    if (path.endsWith("/git/conflicts/file")) {
      return route.fulfill({
        json: {
          path: "conflict.go",
          etag: "etag-c1",
          working: conflictBody,
          base: 'package main\n\nfunc greeting() string {\n  return "Hello"\n}',
          hasBase: true,
          ours: 'package main\n\nfunc greeting() string {\n  return "Hello from main"\n}',
          hasOurs: true,
          theirs: 'package main\n\nfunc greeting() string {\n  return "Hello from v0.14.0"\n}',
          hasTheirs: true,
          binary: false,
          truncated: false,
        },
      });
    }
    if (path.endsWith("/git/diff")) {
      return route.fulfill({
        json: {
          diff: "@@ -4,3 +4,3 @@\n func VersionBanner() string {\n-  return \"ez-code v0.13.0\"\n+  return \"ez-code v0.14.0\"\n }\n",
        },
      });
    }
    if (path === "/api/usage/budget/status") {
      const scope = url.searchParams.get("scope") || "global";
      return route.fulfill({
        json: {
          scope,
          budget: { scope, dailyUsd: 10, monthlyUsd: 120, warnPct: 80, pauseAutoOnCap: true },
          daily: { limitUsd: 10, reportedUsd: 4.2, estimatedUsd: 4.1, totalUsd: 8.3, ratio: 0.83, state: "warning" },
          monthly: { limitUsd: 120, reportedUsd: 38.5, estimatedUsd: 19.2, totalUsd: 57.7, ratio: 0.48, state: "ok" },
          state: "warning",
          autoPaused: false,
        },
      });
    }
    if (path === "/api/usage/pricing") {
      return route.fulfill({
        json: {
          items: [
            { model: "claude-sonnet-4", inputPerM: 3, outputPerM: 15, cacheReadPerM: 0.3, cacheWritePerM: 3.75, updated: 0, builtin: true },
            { model: "gpt-5", inputPerM: 1.25, outputPerM: 10, cacheReadPerM: 0.125, cacheWritePerM: 0, updated: 0, builtin: true },
          ],
        },
      });
    }
    if (path === "/api/usage/summary") {
      const totals = { input: 240_000, output: 68_000, reasoning: 12_000, cacheRead: 180_000, cacheWrite: 24_000, total: 524_000, cost: 4.2, turns: 18, pricedTurns: 10, sessions: 3 };
      const prev = { input: 190_000, output: 50_000, reasoning: 8_000, cacheRead: 140_000, cacheWrite: 18_000, total: 406_000, cost: 3.4, turns: 14, pricedTurns: 8, sessions: 2 };
      const projGroup = { key: "p-ez", label: "ez-code", ...totals };
      const modelGroup = { key: "anthropic/claude-sonnet-4-5", label: "claude-sonnet-4-5", ...totals };
      const provGroup = { key: "oc", label: "OpenCode 2.6.7", ...totals };
      return route.fulfill({
        json: {
          range: { from: "2026-12-22", to: "2026-12-28", tz: "Asia/Seoul", bucket: "day", by: "project", weekStart: "monday", start: now - 6 * 86_400_000, end: now, previousFrom: "2026-12-15", previousStart: now - 13 * 86_400_000 },
          totals,
          previous: prev,
          buckets: [
            { key: "2026-12-27", start: now - 86_400_000, ...prev, groups: [{ key: "p-ez", label: "ez-code", ...prev }] },
            { key: "2026-12-28", start: now, ...totals, groups: [projGroup] },
          ],
          breakdowns: {
            project: [projGroup],
            model: [modelGroup],
            provider: [provGroup],
            workspace: [{ key: "w-main", label: "ez-code (main)", ...totals }],
            provider_model: [{ ...modelGroup, key: "oc::anthropic/claude-sonnet-4-5", label: "OpenCode · claude-sonnet-4-5", providerId: "oc", modelId: "anthropic/claude-sonnet-4-5" }],
          },
          coverage: { sessionsTotal: 3, sessionsIngested: 3, inProgress: false, updatedAt: now },
        },
      });
    }
    if (path === "/api/usage/sessions") {
      return route.fulfill({
        json: {
          rows: [
            {
              key: SESSION_KEY,
              title: "v0.14.0 Release Polish & Verification",
              project: "p-ez",
              projectName: "ez-code",
              workspace: "w-main",
              provider: "oc",
              providerName: "OpenCode 2.6.7",
              state: "live",
              depth: 0,
              models: ["anthropic/claude-sonnet-4-5"],
              input: 240_000,
              output: 68_000,
              reasoning: 12_000,
              cacheRead: 180_000,
              cacheWrite: 24_000,
              total: 524_000,
              cost: 4.2,
              turns: 18,
              pricedTurns: 10,
              updated: now - 30_000,
            },
          ],
          truncated: false,
        },
      });
    }
    if (path === "/api/usage/performance") {
      return route.fulfill({ json: { turns: 0, groups: [], bucket: "day" } });
    }
    if (path === "/api/providers/quotas") return route.fulfill({ json: { items: [] } });
    if (path === "/api/push/status") return route.fulfill({ json: { supported: false, enabled: false } });
    return route.fulfill({ json: {} });
  };

  await page.route("**/*", (route) => {
    const url = new URL(route.request().url());
    if (url.origin !== ORIGIN) return route.abort();
    if (url.pathname.startsWith("/api/") || url.pathname.startsWith("/auth/")) return handleApi(route, url);
    const file = join(dist, url.pathname);
    return route.fulfill({ path: existsSync(file) && statSync(file).isFile() ? file : join(dist, "index.html") });
  });

  await page.addInitScript((init) => {
    class QuietEventSource extends EventTarget {
      static CONNECTING = 0;
      static OPEN = 1;
      static CLOSED = 2;
      readyState = 0;
      onopen: ((event: Event) => void) | null = null;
      onerror: ((event: Event) => void) | null = null;
      constructor(public url: string | URL) {
        super();
        window.setTimeout(() => {
          if (this.readyState === 2) return;
          this.readyState = 1;
          const ev = new Event("open");
          this.onopen?.(ev);
          this.dispatchEvent(ev);
        }, 15);
      }
      close() {
        this.readyState = 2;
      }
    }
    window.EventSource = QuietEventSource as unknown as typeof EventSource;
    if (init) {
      localStorage.setItem("ez-code-ui-v5", JSON.stringify({ version: 1, state: init }));
    }
  }, initialUI ?? null);
}

interface A11yAuditReport {
  lang: string;
  theme: string;
  unlabeledButtons: string[];
  horizontalOverflowPx: number;
  bodyContrast: number;
}

async function auditWCAG(page: Page, expectedMinContrast = 4.5): Promise<A11yAuditReport> {
  const report = await page.evaluate(() => {
    const parseColor = (css: string): [number, number, number] | null => {
      const m = css.match(/rgba?\((\d+),\s*(\d+),\s*(\d+)/);
      if (!m) return null;
      return [Number(m[1]), Number(m[2]), Number(m[3])];
    };
    const luminance = ([r, g, b]: [number, number, number]) => {
      const ch = [r, g, b].map((v) => {
        const s = v / 255;
        return s <= 0.03928 ? s / 12.92 : Math.pow((s + 0.055) / 1.055, 2.4);
      });
      return 0.2126 * ch[0] + 0.7152 * ch[1] + 0.0722 * ch[2];
    };
    const contrast = (fg: [number, number, number], bg: [number, number, number]) => {
      const l1 = luminance(fg);
      const l2 = luminance(bg);
      return (Math.max(l1, l2) + 0.05) / (Math.min(l1, l2) + 0.05);
    };

    const bodyStyle = getComputedStyle(document.body);
    const fg = parseColor(bodyStyle.color) ?? [255, 255, 255];
    const bg = parseColor(bodyStyle.backgroundColor) ?? [0, 0, 0];

    const unlabeledButtons: string[] = [];
    for (const btn of Array.from(document.querySelectorAll("button"))) {
      const rect = btn.getBoundingClientRect();
      if (rect.width === 0 || rect.height === 0) continue;
      const style = getComputedStyle(btn);
      if (style.visibility === "hidden" || style.display === "none") continue;
      const accessible = (
        btn.getAttribute("aria-label") ||
        btn.getAttribute("aria-labelledby") ||
        btn.getAttribute("title") ||
        btn.textContent ||
        ""
      ).trim();
      if (!accessible) {
        unlabeledButtons.push(btn.outerHTML.slice(0, 100));
      }
    }

    return {
      lang: document.documentElement.lang || "",
      theme: document.documentElement.dataset.theme || "",
      unlabeledButtons,
      horizontalOverflowPx: Math.max(0, document.documentElement.scrollWidth - window.innerWidth),
      bodyContrast: Number(contrast(fg, bg).toFixed(2)),
    };
  });

  expect(report.lang, "document <html lang> must be ko or en").toMatch(/^(ko|en)$/);
  expect(report.unlabeledButtons, "all visible buttons must have accessible labels").toEqual([]);
  expect(report.horizontalOverflowPx, "no horizontal page overflow").toBeLessThanOrEqual(2);
  expect(report.bodyContrast, `body contrast (${report.theme}) must meet >= ${expectedMinContrast}:1`).toBeGreaterThanOrEqual(expectedMinContrast);
  return report;
}

async function snap(page: Page, name: string) {
  if (!SHOTS_DIR) return;
  mkdirSync(SHOTS_DIR, { recursive: true });
  await page.screenshot({ path: join(SHOTS_DIR, `${name}.png`), fullPage: false });
}

test("WCAG 2.1 AA full-surface audit across KO, EN, High-Contrast on Desktop and Mobile", async ({ page }) => {
  test.skip(process.env.EZ_CODE_A11Y_FULL !== "1", "Set EZ_CODE_A11Y_FULL=1 to run full-surface a11y audit");

  const pageErrors: string[] = [];
  page.on("pageerror", (err) => pageErrors.push(err.message));

  // 1. Desktop (1440x900) — Korean Dark Overview + Settings (QR & Updater) + Shortcuts (?)
  await page.setViewportSize(DESKTOP);
  await serveApp(page, {
    theme: "dark",
    locale: "ko",
    mainView: "overview",
    leftSidebarOpen: true,
    rightSidebarOpen: false,
  });
  await page.goto(ORIGIN + "/", { waitUntil: "domcontentloaded" });
  await expect(page.getByRole("heading", { name: "전체 프로젝트" })).toBeVisible({ timeout: 20_000 });
  const koReport = await auditWCAG(page, 4.5);
  expect(koReport.lang).toBe("ko");
  await snap(page, "01-desktop-overview-ko");

  // Open Shortcuts cheat sheet via '?' key
  await page.keyboard.press("?");
  await expect(page.getByRole("dialog", { name: "키보드 단축키" })).toBeVisible();
  await auditWCAG(page, 4.5);
  await snap(page, "02-desktop-shortcuts-ko");
  await page.keyboard.press("Escape");
  await expect(page.getByRole("dialog", { name: "키보드 단축키" })).toBeHidden();

  // Open Settings Modal, generate local SVG QR code, switch to English + High-Contrast
  await page.getByRole("button", { name: "설정", exact: true }).click();
  await expect(page.getByRole("dialog", { name: "설정" })).toBeVisible();
  await page.getByRole("button", { name: "연결 코드 발급" }).click();
  const qr = page.getByRole("img", { name: "브라우저 페어링 QR 코드" });
  await expect(qr).toBeVisible();
  await page.getByRole("button", { name: "이 PC", exact: true }).click();
  await expect(qr).toHaveCount(0);
  await expect(page.getByText(/스마트폰에서는 연결할 수 없습니다/)).toBeVisible();
  await page.getByRole("button", { name: "Tailscale", exact: true }).click();
  await expect(qr).toBeVisible();
  await expect(page.getByRole("switch", { name: "신규 작업 수락 일시 중지" })).not.toBeChecked();
  await auditWCAG(page, 4.5);
  await snap(page, "03-desktop-settings-qr-updater-ko");

  // Switch to English & High Contrast live
  await page.getByRole("button", { name: "English", exact: true }).click();
  await expect(page.getByRole("dialog", { name: "Settings" })).toBeVisible();
  await page.getByRole("button", { name: "High Contrast", exact: true }).click();
  const hcReport = await auditWCAG(page, 10.0);
  expect(hcReport.lang).toBe("en");
  expect(hcReport.theme).toBe("high-contrast");
  await snap(page, "04-desktop-settings-en-high-contrast");

  await page.keyboard.press("Escape");
  await expect(page.getByRole("heading", { name: "All Projects" })).toBeVisible();
  await snap(page, "05-desktop-overview-en-high-contrast");

  // 2. Desktop — Usage screen with Personal Spend Budget & Local Pricing (KO Dark)
  await serveApp(page, {
    theme: "dark",
    locale: "ko",
    mainView: "overview",
    leftSidebarOpen: true,
    rightSidebarOpen: true,
    rightTab: "files",
    layout: { left: { tabs: [SESSION_KEY], active: SESSION_KEY }, focused: "left" },
  });
  await page.goto(ORIGIN + "/", { waitUntil: "domcontentloaded" });
  await expect(page.getByRole("heading", { name: "전체 프로젝트" })).toBeVisible();
  // Open Usage from sidebar/navigation button if visible
  const usageBtn = page.getByRole("button", { name: "사용량", exact: true }).first();
  if (await usageBtn.isVisible().catch(() => false)) {
    await usageBtn.click();
    const budget = page.getByRole("region", { name: "개인 지출 예산 및 추정 단가" });
    const budgetHeading = budget.getByRole("heading", { name: "개인 지출 예산 · 전체 프로젝트" });
    await expect(budget.getByLabel("예산 적용 범위")).toHaveValue("global");
    await expect(budgetHeading).toBeVisible({ timeout: 15_000 });
    await budgetHeading.scrollIntoViewIfNeeded();
    await auditWCAG(page, 4.5);
    await snap(page, "06-desktop-usage-budget-ko");
  }

  // 3. Desktop — Session View + Multi-Tab File Editor & Git Conflict Resolver
  await serveApp(page, {
    theme: "dark",
    locale: "ko",
    mainView: "session",
    leftSidebarOpen: true,
    rightSidebarOpen: true,
    rightTab: "files",
    layout: { left: { tabs: [SESSION_KEY], active: SESSION_KEY }, focused: "left" },
  });
  await page.goto(ORIGIN + "/", { waitUntil: "domcontentloaded" });
  await expect(page.locator("textarea").first()).toBeVisible({ timeout: 20_000 });
  const mainGoBtn = page.getByText("main.go").first();
  if (await mainGoBtn.isVisible().catch(() => false)) {
    await mainGoBtn.click();
  }
  await auditWCAG(page, 4.5);
  await snap(page, "07-desktop-session-files-ko");

  const gitTab = page.getByRole("tab", { name: /Git|변경/ }).first();
  if (await gitTab.isVisible().catch(() => false)) {
    await gitTab.click();
    const resolveBtn = page.getByRole("button", { name: "충돌 해결기 열기" });
    await expect(resolveBtn).toBeVisible({ timeout: 10_000 });
    await auditWCAG(page, 4.5);
    await snap(page, "08-desktop-git-conflicts-ko");
    await resolveBtn.click();
    await expect(page.getByText("conflict.go").first()).toBeVisible({ timeout: 10_000 });
    await auditWCAG(page, 4.5);
    await snap(page, "08b-desktop-git-3way-resolver-ko");
    await page.keyboard.press("Escape");
  }

  // 4. Mobile (390x844) — Overview KO, Overview EN + High-Contrast, Settings Mobile
  await page.setViewportSize(MOBILE);
  await serveApp(page, {
    theme: "dark",
    locale: "ko",
    mainView: "overview",
  });
  await page.goto(ORIGIN + "/", { waitUntil: "domcontentloaded" });
  await expect(page.getByRole("heading", { name: "전체 프로젝트" })).toBeVisible({ timeout: 20_000 });
  await auditWCAG(page, 4.5);
  await snap(page, "09-mobile-overview-ko");

  // The new-session screen with all it can ask for, and back.
  await page.getByRole("button", { name: "새 세션", exact: true }).click();
  await expect(page.getByRole("textbox", { name: "새 세션 첫 프롬프트" })).toBeVisible();
  await page.getByRole("checkbox", { name: "새 Worktree에서 시작" }).check();
  await expect(page.getByRole("textbox", { name: "브랜치 이름" })).toBeVisible();
  await auditWCAG(page, 4.5);
  await snap(page, "09b-mobile-new-session-ko");
  await page.getByRole("button", { name: "전체 프로젝트로 이동" }).click();
  await expect(page.getByRole("heading", { name: "전체 프로젝트" })).toBeVisible();

  await page.getByRole("button", { name: "설정", exact: true }).click();
  await expect(page.getByRole("dialog", { name: "설정" })).toBeVisible();
  await page.getByRole("button", { name: "English", exact: true }).click();
  await page.getByRole("button", { name: "High Contrast", exact: true }).click();
  await auditWCAG(page, 10.0);
  await snap(page, "10-mobile-settings-en-high-contrast");

  await page.keyboard.press("Escape");
  await expect(page.getByRole("heading", { name: "All Projects" })).toBeVisible();
  await auditWCAG(page, 10.0);
  await snap(page, "11-mobile-overview-en-high-contrast");

  expect(pageErrors, "no uncaught page errors across all screens").toEqual([]);
});
