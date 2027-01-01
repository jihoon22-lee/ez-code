// @vitest-environment happy-dom
import { act } from "react";
import { describe, expect, it, vi } from "vitest";
import { componentFixture } from "../../../tests/component-fixture";
import { ApiError } from "../api";
import { useUI } from "../../store/ui-store";
import { useToasts } from "../../store/toast-store";
import { DashboardView } from "../../components/DashboardView";
import { SettingsModal } from "../../components/modals/SettingsModal";
import { toastApiError } from "../use-t";
import {
  detectBrowserLocale,
  ensureLocaleLoaded,
  formatLocaleDate,
  formatLocaleDateTime,
  formatLocaleNumber,
  formatLocaleUSD,
  interpolate,
  intlTag,
  resolveLocale,
  translate,
} from "./index";
import { koMessages, type MessageKey } from "./ko";
import { enMessages } from "./en";
import { describeApiError } from "./error-codes";

function extractPlaceholders(text: string): string[] {
  return Array.from(text.matchAll(/\{(\w+)\}/g))
    .map((m) => m[1])
    .sort();
}

describe("i18n catalog integrity", () => {
  it("keeps 100% identical keys and placeholder variables between ko and en", () => {
    const koKeys = Object.keys(koMessages).sort();
    const enKeys = Object.keys(enMessages).sort();
    expect(enKeys).toEqual(koKeys);
    for (const key of koKeys as MessageKey[]) {
      expect(enMessages[key].trim().length, `empty en translation for ${key}`).toBeGreaterThan(0);
      expect(extractPlaceholders(enMessages[key]), `placeholder mismatch for ${key}`).toEqual(
        extractPlaceholders(koMessages[key]),
      );
    }
  });
});

describe("locale detection, dynamic loading, and Intl formatting", () => {
  it("auto-detects ko vs en from browser language tags and respects manual overrides", () => {
    expect(detectBrowserLocale("ko-KR")).toBe("ko");
    expect(detectBrowserLocale("ko")).toBe("ko");
    expect(detectBrowserLocale("en-US")).toBe("en");
    expect(detectBrowserLocale("en-GB")).toBe("en");
    expect(detectBrowserLocale("ja-JP")).toBe("en");
    expect(detectBrowserLocale("")).toBe("ko");

    expect(resolveLocale("auto", "en-US")).toBe("en");
    expect(resolveLocale("auto", "ko-KR")).toBe("ko");
    expect(resolveLocale("ko", "en-US")).toBe("ko");
    expect(resolveLocale("en", "ko-KR")).toBe("en");
  });

  it("loads English dynamically, interpolates placeholders, and formats with Intl", async () => {
    const loaded = await ensureLocaleLoaded("en");
    expect(loaded["nav.overview"]).toBe("All Projects");
    expect(translate("en", "overview.providersRunning", { online: 2, registered: 3 })).toBe("Providers 2/3 running");
    expect(translate("ko", "overview.providersRunning", { online: 2, registered: 3 })).toBe("Provider 2/3 실행 중");
    expect(interpolate("hello {missing}", {})).toBe("hello {missing}");

    expect(intlTag("ko")).toBe("ko-KR");
    expect(intlTag("en")).toBe("en-US");
    const ts = Date.UTC(2026, 11, 28, 9, 30);
    expect(formatLocaleDateTime(ts, "en").length).toBeGreaterThan(0);
    expect(formatLocaleDate(ts, "ko").length).toBeGreaterThan(0);
    expect(formatLocaleDateTime(Number.NaN, "en")).toBe("");
    expect(formatLocaleDate(Number.NaN, "ko")).toBe("");
    expect(formatLocaleNumber(12345, "en")).toBe("12,345");
    expect(formatLocaleUSD(1.5, "en")).toContain("1.50");
    expect(formatLocaleUSD(0.0025, "en")).toContain("0.0025");
  });
});

describe("actionable Ez-Error localization", () => {
  it("maps structured error codes and params to localized messages and actions", () => {
    const offline = new ApiError(409, "Provider가 오프라인입니다.", undefined, "provider-offline", undefined, {
      provider: "opencode",
    });
    const ko = describeApiError(offline, "ko");
    expect(ko.title).toBe("Provider가 오프라인입니다");
    expect(ko.detail).toContain("opencode");
    expect(ko.action?.kind).toBe("providers");

    const en = describeApiError(offline, "en");
    expect(en.title).toBe("Provider is offline");
    expect(en.detail).toContain("opencode");
    expect(en.action?.kind).toBe("providers");

    const drain = new ApiError(503, "drain", undefined, "update-draining");
    expect(describeApiError(drain, "en").action?.kind).toBe("settings");

    const budget = new ApiError(409, "budget", undefined, "budget-auto-paused");
    expect(describeApiError(budget, "en").action?.kind).toBe("usage");

    const fallback = describeApiError(new Error("boom"), "en");
    expect(fallback.title).toBe("Request failed");
    expect(fallback.detail).toBe("boom");
  });

  it("pushes actionable toasts via toastApiError and triggers action callbacks", () => {
    useToasts.setState({ items: [] });
    useUI.setState({ locale: "en", settingsOpen: false, mainView: "overview" });

    const onRetry = vi.fn();
    toastApiError(new ApiError(409, "busy", undefined, "prompt-in-flight"), undefined, { onRetry });
    const retryToast = useToasts.getState().items.at(-1);
    expect(retryToast?.action?.label).toBe("Retry");
    retryToast?.action?.run();
    expect(onRetry).toHaveBeenCalledTimes(1);

    toastApiError(new ApiError(503, "draining", undefined, "update-draining"));
    const settingsToast = useToasts.getState().items.at(-1);
    settingsToast?.action?.run();
    expect(useUI.getState().settingsOpen).toBe(true);

    toastApiError(new ApiError(409, "budget", undefined, "budget-auto-paused"));
    const usageToast = useToasts.getState().items.at(-1);
    usageToast?.action?.run();
    expect(useUI.getState()).toMatchObject({ mainView: "usage", usageOf: { projects: [], budget: true } });

    toastApiError(new ApiError(409, "offline", undefined, "provider-offline", undefined, { provider: "codex" }));
    const provToast = useToasts.getState().items.at(-1);
    provToast?.action?.run();
    expect(useUI.getState()).toMatchObject({ mainView: "providers", providerShown: { id: "codex" } });
  });
});

describe("live locale switching in DashboardView and SettingsModal", () => {
  const { render, click } = componentFixture((req) => {
    if (req.url.endsWith("/auth/browsers")) return { current: "b1", browsers: [] };
    if (req.url.includes("/api/system/updates")) {
      return { currentVersion: "v0.13.0", productVersion: "0.13.0", draining: false, ready: true, blockers: [], detachedTerminals: 0, detachedSupported: true, stagedReleases: [] };
    }
    return {};
  });

  it("switches UI copy live between Korean and English via SettingsModal", async () => {
    await ensureLocaleLoaded("en");
    useUI.setState({ locale: "ko", settingsOpen: true });
    await render(
      <>
        <DashboardView />
        <SettingsModal />
      </>,
    );
    expect(document.body.textContent).toContain("전체 프로젝트");
    expect(document.body.textContent).toContain("표시 언어");

    await click("English");
    await act(async () => {});
    expect(useUI.getState().locale).toBe("en");
    expect(document.body.textContent).toContain("All Projects");
    expect(document.body.textContent).toContain("Display Language");

    await click("한국어");
    await act(async () => {});
    expect(useUI.getState().locale).toBe("ko");
    expect(document.body.textContent).toContain("전체 프로젝트");
  });
});
