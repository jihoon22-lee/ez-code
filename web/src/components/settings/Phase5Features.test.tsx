// @vitest-environment happy-dom
import { describe, expect, it } from "vitest";
import { componentFixture, input } from "../../../tests/component-fixture";
import { QrPairSection } from "./QrPairSection";
import { UpdateSection } from "./UpdateSection";
import { OnboardingWizard } from "../modals/OnboardingWizard";
import { BudgetPricingSection } from "../usage/BudgetPricingSection";

describe("QrPairSection", () => {
  const { render, click, writes } = componentFixture((req) => {
    if (req.url.endsWith("/auth/pair-code")) {
      return {
        code: "0123456789abcdef01234567",
        expiresAt: Date.now() + 600_000,
        localUrl: "http://localhost:24242",
        tailnetUrl: "https://dev.ts.net:8443",
      };
    }
    return {};
  });

  it("issues a one-time pair code and renders a local SVG QR code", async () => {
    await render(<QrPairSection />);
    await click("연결 코드 발급");
    expect(writes()[0].url).toBe("/auth/pair-code");
    expect(document.querySelector('svg[aria-label="브라우저 페어링 QR 코드"] path')).toBeTruthy();
    expect(document.body.textContent).toContain("0123456789abcdef01234567");
  });
});

describe("UpdateSection", () => {
  let draining = false;
  const { render, click, get, calls, writes } = componentFixture((req) => {
    if (req.url.includes("/api/system/updates/drain")) {
      draining = Boolean(req.body.enabled);
      return {
        currentVersion: "v0.13.0",
        productVersion: "0.13.0",
        draining,
        ready: true,
        blockers: [],
        detachedTerminals: 1,
        detachedSupported: true,
        stagedReleases: [{ version: "v0.14.0", current: false, hasBinary: true, hasWeb: true, modTime: 1 }],
      };
    }
    if (req.url.includes("/api/system/updates")) {
      const remote = req.url.includes("checkRemote=1")
        ? { version: "v0.14.0", url: "https://example.com/v0.14.0", available: true }
        : undefined;
      return {
        currentVersion: "v0.13.0",
        productVersion: "0.13.0",
        draining,
        ready: true,
        blockers: [],
        detachedTerminals: 1,
        detachedSupported: true,
        stagedReleases: [{ version: "v0.14.0", current: false, hasBinary: true, hasWeb: true, modTime: 1 }],
        remote,
      };
    }
    return {};
  });

  it("shows staged releases, toggles Drain mode, and supports opt-in remote check", async () => {
    draining = false;
    await render(<UpdateSection />);
    expect(document.body.textContent).toContain("현재 실행 중: v0.13.0");
    expect(document.body.textContent).toContain("Detached 터미널 1개");
    expect(calls.some((c) => c.url.includes("checkRemote=1"))).toBe(false);

    await click("최신 버전 확인");
    expect(calls.some((c) => c.url.includes("checkRemote=1"))).toBe(true);
    expect(document.body.textContent).toContain("새 릴리스 v0.14.0 사용 가능");

    await click(get('button[role="switch"]'));
    expect(writes().some((w) => w.url.endsWith("/api/system/updates/drain") && w.body.enabled === true)).toBe(true);
  });
});

describe("OnboardingWizard", () => {
  const { render, click, writes } = componentFixture((req) => {
    if (req.url.endsWith("/api/onboarding/detect")) {
      return {
        detectedCLIs: [
          {
            kind: "opencode",
            protocol: "v2",
            label: "OpenCode",
            binary: "opencode",
            found: true,
            path: "/usr/local/bin/opencode",
            version: "opencode 2.6.7",
            registered: false,
          },
        ],
        suggestedProject: { directory: "/home/dev/app", name: "app", isGit: true },
        needsOnboarding: true,
        projectsCount: 0,
        runningProviders: 0,
      };
    }
    if (req.url.endsWith("/api/state")) return { projects: [], providers: [], sessions: [] };
    return {};
  });

  it("detects official CLIs and lets the user register them and a suggested project", async () => {
    await render(<OnboardingWizard open={true} onOpenChange={() => {}} />);
    expect(document.body.textContent).toContain("opencode 2.6.7");
    await click("등록하기");
    expect(writes().find((w) => w.url === "/api/providers")?.body).toMatchObject({
      id: "opencode",
      protocol: "v2",
      management: "external",
    });
    await click("다음 단계");
    expect(document.body.textContent).toContain("/home/dev/app");
    await click("프로젝트 등록");
    // The older fixture does not advertise project-trust-v1. No checkbox
    // was shown, so registration must not imply consent on this user's behalf.
    expect(document.querySelector('[data-project-trust="answer"]')).toBeNull();
    expect(writes().find((w) => w.url === "/api/projects")?.body).toEqual({ directory: "/home/dev/app" });
  });
});

describe("BudgetPricingSection", () => {
  const { render, click, get, writes } = componentFixture((req) => {
    if (req.url.includes("/api/usage/budget/status")) {
      return {
        scope: "global",
        budget: { scope: "global", dailyUsd: 5, monthlyUsd: 50, warnPct: 80, pauseAutoOnCap: true },
        daily: { limitUsd: 5, reportedUsd: 2.0, estimatedUsd: 3.5, totalUsd: 5.5, ratio: 1.1, state: "exceeded" },
        monthly: { limitUsd: 50, reportedUsd: 10, estimatedUsd: 5, totalUsd: 15, ratio: 0.3, state: "ok" },
        state: "exceeded",
        autoPaused: true,
      };
    }
    if (req.url.endsWith("/api/usage/pricing") && req.method === "GET") {
      return {
        items: [{ model: "claude-sonnet-4", inputPerM: 3, outputPerM: 15, cacheReadPerM: 0.3, cacheWritePerM: 3.75, updated: 0, builtin: true }],
      };
    }
    if (req.url.endsWith("/api/usage/pricing") && req.method === "PUT") {
      return {
        ok: true,
        items: [{ model: "custom-llm", inputPerM: 3, outputPerM: 15, cacheReadPerM: 0.3, cacheWritePerM: 0, updated: 1 }],
      };
    }
    return {};
  });

  it("shows reported vs estimated spend, cap pause notice, and edits budget/pricing", async () => {
    await render(<BudgetPricingSection scope="global" />);
    expect(document.body.textContent).toContain("자동 예약·재시도 일시 중지됨");
    expect(document.body.textContent).toContain("수동 프롬프트는 계속 보낼 수 있습니다");
    await click("로컬 단가표 (1)");
    await input(get<HTMLInputElement>('input[placeholder*="claude-sonnet-4"]'), "custom-llm");
    await input(get<HTMLInputElement>('input[placeholder="미지정"]'), "3");
    const submitBtn = get<HTMLButtonElement>('button[type="submit"]');
    expect(submitBtn.disabled).toBe(false);
    await click(submitBtn);
    expect(writes().find((w) => w.url === "/api/usage/pricing")?.body).toMatchObject({ model: "custom-llm" });
  });
});
