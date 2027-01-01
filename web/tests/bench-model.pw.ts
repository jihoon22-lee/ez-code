import { expect, test } from "@playwright/test";
import { readFileSync } from "node:fs";
import { createServer } from "node:http";
import { join, resolve } from "node:path";

// Real built UI, synthetic Gateway and local navigation target. No model or
// other product is required. The tailnet hostname is never resolved.
const sample = JSON.parse(readFileSync(resolve("../internal/ade/testdata/bench-latest-v1.json"), "utf8")).results[0];
const model = sample.model + "/긴-모델-이름".repeat(6);
test.use({ hasTouch: true });
const token = "bench_fixture_cookie";
const session = {
  key: "lab-pi~s1", native: "s1", project: "p", workspace: "w", provider: "lab-pi", model,
  variant: "default", agent: "build", title: "기존 대화", updated: 1000, status: "idle",
  attention: { known: true, permissions: 0, questions: 0 },
};

for (const mobile of [false, true]) for (const draft of [false, true]) {
  const label = (draft ? "draft" : "composer") + (mobile ? "-mobile" : "-desktop");
  test(`선택한 모델의 벤치마크와 명시적 링크 · ${label}`, async ({ page, context }) => {
    const dist = resolve(process.env.EZ_CODE_WEB_DIST ?? "dist");
    const origin = mobile ? "https://lab.synthetic.ts.net" : draft ? "http://localhost:51001" : "http://127.0.0.1:51001";
    const host = mobile ? "lab.synthetic.ts.net" : draft ? "127.0.0.1" : "localhost";
    let navigations = 0;
    let privateHeader = false;
    const server = createServer((req, res) => {
      if (req.url === "/") navigations++;
      if (req.headers.cookie?.includes(token) || req.headers.referer || req.headers.authorization) privateHeader = true;
      res.end("fixture");
    });
    await new Promise<void>((resolve) => server.listen(0, "127.0.0.1", resolve));
    try {
      const address = server.address();
      if (!address || typeof address === "string") throw Error("missing private listener");
      const port = address.port;
      const target = `http://${host}:${port}`;
      const provider = {
        id: "lab-pi", protocol: "v2", name: "Lab", version: "1.10.0", lifecycle: "running", epoch: "e",
        models: [model, "lab/another"], defaultModel: model, agents: ["build"], variants: { [model]: ["low", "medium", "high"] },
        health: { api: true, stream: true, process: true }, capabilities: { reasons: {} },
      };
      const state = {
        epoch: "gen", revision: 1, features: ["provider-catalog-v1"], providers: [provider], sessions: [session],
        projects: [{ id: "p", name: "합성 프로젝트", directory: "/fixture", workspaces: [{ id: "w", directory: "/fixture" }] }],
      };
      const queries: URLSearchParams[] = [];
      let mode = "ok";
      let writes = 0;
      let releaseLow!: () => void;
      const delayed = new Promise<void>((resolve) => { releaseLow = resolve; });
      await context.addCookies([{ name: token, value: "local", httpOnly: true, url: origin, sameSite: "Strict" }]);
      await page.setViewportSize(mobile ? { width: 390, height: 844 } : { width: 1440, height: 900 });
      await page.addInitScript(({ draft, key }) => {
        localStorage.setItem("ez-code-ui-v4", JSON.stringify({
          version: 0, state: draft ? { mainView: "draft", draftProjectId: "p", draftWorkspaceId: "w" }
            : { mainView: "session", openTabs: [key], activeSessionLeft: key, focusedPane: "left" },
        }));
        window.EventSource = class extends EventTarget {
          onopen?: (event: Event) => void;
          constructor() {
            super();
            window.setTimeout(() => this.onopen?.(new Event("open")), 10);
          }
          close() {}
        } as unknown as typeof EventSource;
      }, { draft, key: session.key });
      await page.route("**/*", async (route) => {
        const url = new URL(route.request().url());
        if (url.origin !== origin) return route.abort();
        const path = url.pathname;
        if (!path.startsWith("/api/")) return route.fulfill({ path: join(dist, path === "/" ? "index.html" : path) });
        if (path === "/api/state") return route.fulfill({ json: state });
        if (path === "/api/presets") return route.fulfill({ json: [] });
        if (path.endsWith("/commands")) return route.fulfill({ json: { version: "", commands: [] } });
        if (path.endsWith("/messages")) return route.fulfill({ json: { epoch: "e", revision: 0, messages: [
          { id: "m1", role: "user", text: "테스트 대화", created: 1000 },
          { id: "m2", role: "assistant", text: "합성 응답입니다.", model, created: 1200, completed: 2000, finish: "stop" },
        ] } });
        if (path === "/api/integrations/bench/status") return route.fulfill({ json: { state: mode === "disabled" ? mode : "configured", enabled: mode !== "disabled", port } });
        if (path === "/api/integrations/bench/results") {
          queries.push(url.searchParams);
          if (url.searchParams.get("thinking") === "low") {
            await delayed;
            return route.fulfill({ json: { state: "empty", results: [], enabled: true, port } });
          }
          const base = { ...sample, harness: "opencode", model, thinking: url.searchParams.get("thinking") };
          const results = [
            base,
            { ...base, run_id: "run-b", dataset_version: "2.0", provider_version: "1.0.0", version_status: "mismatch", warnings: ["version_mismatch"] },
            { ...base, run_id: "run-c", benchmark_id: "aider-polyglot", pass_rate: null, wilson_low: null, wilson_high: null,
              evaluated_trials: 0, passed_trials: 0, infra_error_trials: 1, complete_trials: 0, proxy_complete_trials: 1, harness_complete_trials: 1,
              avg_ttft_ms: null, avg_tokens_per_sec: null, tokens_per_solved: null, avg_duration_sec: null, warnings: ["verifier_invalid", "build_failed", "small_sample"] },
          ];
          return route.fulfill({ json: { api_version: 1, enabled: true, port, queriedAt: Date.now(), cached: true, state: mode, results: mode === "ok" ? results : [] } });
        }
        if (route.request().method() !== "GET" && /\/prompt$|\/composer$|\/sessions$/.test(path)) writes++;
        return route.fulfill({ json: { items: [], revision: 0 } });
      });
      const capture = async (name: string) => {
        if (process.env.EZ_BENCH_SCREENS) {
          await page.evaluate(() => document.fonts.ready);
          await page.screenshot({ path: join(process.env.EZ_BENCH_SCREENS, `${label}-${name}.png`), animations: "disabled" });
        }
      };
      await page.goto(origin + "/?unrelated=private#initial");
      const field = draft ? page.getByLabel("새 세션 첫 프롬프트") : page.locator("textarea").first();
      await field.fill("보존할 초안");
      // A new session has a button that says it. A session has it in the menu of its model.
      const button = page.getByRole("button", { name: draft ? "벤치마크 요약" : /^모델: / });
      const summary = draft ? button : page.locator('[data-menu-id="bench"]');
      const showSummary = async () => {
        if (draft) return;
        await button.click();
        await expect(page.getByRole("menu")).toBeVisible();
      };
      await showSummary();
      await expect(summary).toContainText("3개");
      expect(Object.fromEntries(queries.at(-1)!)).toEqual({ provider_id: "lab-pi", harness: "opencode", model, profile: "stock" });
      if (draft) {
        await page.getByLabel("추론 강도 선택").selectOption("low");
        await expect.poll(() => queries.at(-1)?.get("thinking")).toBe("low");
        await page.getByLabel("추론 강도 선택").selectOption("high");
        await expect.poll(() => queries.at(-1)?.get("thinking")).toBe("high");
        releaseLow();
        await expect(summary).toContainText("3개");
      } else {
        await expect(page.getByText("합성 응답입니다.").first()).toBeVisible();
        await expect(page.locator('[data-menu-id="effort"]')).toContainText("추론: 기본");
      }
      expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth)).toBe(true);
      await capture("summary");
      if (mobile) await summary.tap();
      else await summary.press("Enter");
      const panel = page.getByRole("dialog", { name: "벤치마크 결과" });
      await expect(panel.locator("article")).toHaveCount(3);
      await expect(panel).toContainText("버전 불일치");
      await expect(panel).toContainText("점수 없음");
      await expect(panel).toContainText("빌드 실패 관측");
      await expect(panel).toContainText("캐시");
      expect(await panel.evaluate((el) => el.scrollWidth <= el.clientWidth && el.getBoundingClientRect().right <= innerWidth)).toBe(true);
      await capture("results");
      const params = new URLSearchParams({ target: "ezcode:lab-pi", model });
      if (draft) params.set("thinking", "high");
      const links = [
        [panel.getByRole("link", { name: "이 설정으로 벤치마크" }), `${target}/#/new?${params}`],
        [panel.getByRole("link", { name: "결과 상세" }).first(), `${target}/#/runs/${sample.run_id}`],
      ] as const;
      expect(navigations).toBe(0);
      for (const [link, href] of links) {
        await expect(link).toHaveAttribute("href", href);
        await expect(link).toHaveAttribute("rel", "noopener noreferrer");
        if (mobile) continue;
        const [tab] = await Promise.all([context.waitForEvent("page"), link.click()]);
        await expect(tab).toHaveURL(href);
        expect(await tab.evaluate(() => !window.opener && !document.referrer)).toBe(true);
        await tab.close();
      }
      expect(navigations).toBe(mobile ? 0 : 2);
      expect(privateHeader).toBe(false);
      await panel.locator("article").last().scrollIntoViewIfNeeded();
      await capture("unscored");
      if (mobile) await panel.getByRole("button", { name: "닫기" }).tap();
      else await page.keyboard.press("Escape");
      await expect(panel).toHaveCount(0);
      if (!mobile) await expect(button).toBeFocused();
      await expect(field).toHaveValue("보존할 초안");
      if (draft) await expect(page.getByLabel("추론 강도 선택")).toHaveValue("high");
      await showSummary();
      await summary.click();
      mode = "offline";
      await panel.getByRole("button", { name: "다시 조회" }).click();
      await expect(panel).toContainText("연결 실패");
      await expect(panel.getByRole("link")).toHaveCount(0);
      await capture("offline");
      mode = "empty";
      await panel.getByRole("button", { name: "다시 조회" }).click();
      await expect(panel).toContainText("결과 없음");
      await expect(panel.getByRole("link")).toHaveCount(1);
      mode = "disabled";
      const prior = queries.length;
      await page.reload();
      await expect(field).toBeVisible();
      await showSummary();
      await expect(summary).toHaveCount(0);
      expect(queries).toHaveLength(prior);
      expect(writes).toBe(0);
      await capture("disabled");
    } finally {
      server.closeAllConnections();
      server.close();
    }
  });
}
