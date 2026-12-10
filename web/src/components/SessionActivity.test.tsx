// Static renders (the web suite has no DOM): what each state shows, and every
// name and hook the live spec (tests/native-live.pw.ts) looks for, so a rename
// fails here first. The question's dialog is rendered in place of its portal,
// and the controls store is read at its current state.
import type { ReactNode } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { afterEach, describe, expect, it, vi } from "vitest";

vi.mock("../lib/session-controls", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../lib/session-controls")>();
  type State = ReturnType<typeof actual.useSessionControls.getState>;
  const current = Object.assign(<T,>(selector: (s: State) => T) => selector(actual.useSessionControls.getState()), actual.useSessionControls);
  return { ...actual, useSessionControls: current };
});
vi.mock("@radix-ui/react-dialog", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@radix-ui/react-dialog")>();
  return { ...actual, Portal: ({ children }: { children?: ReactNode }) => <>{children}</> };
});

import { askCompaction, cancelCompaction } from "../lib/session-controls";
import { CompactionBanner, CompactionConfirm, RetryIndicator } from "./SessionActivity";

const NOW = 1_800_000_000_000;

afterEach(() => {
  vi.useRealTimers();
  cancelCompaction();
});

describe("CompactionBanner", () => {
  it("shows nothing without a compaction", () => {
    expect(renderToStaticMarkup(<CompactionBanner />)).toBe("");
  });

  it("shows a compaction in progress with the app's spinner", () => {
    const html = renderToStaticMarkup(<CompactionBanner compaction={{ state: "running", reason: "manual", started: NOW }} />);
    expect(html).toContain("대화를 압축하는 중…");
    expect(html).toContain('role="status"');
    expect(html).toContain('data-compaction="running"');
    expect(html).toContain("animate-spin");
  });

  it("says when it is done and what changes", () => {
    const html = renderToStaticMarkup(<CompactionBanner compaction={{ state: "ended", reason: "manual" }} />);
    expect(html).toContain("대화를 압축했습니다. 다음 요청부터 요약을 사용합니다.");
    expect(html).toContain('data-compaction="ended"');
    expect(html).not.toContain("animate-spin");
  });

  it("reports a failure as an alert with the Native's message", () => {
    const html = renderToStaticMarkup(
      <CompactionBanner compaction={{ state: "failed", reason: "manual", message: "Compaction summary did not match the required template" }} />,
    );
    expect(html).toContain('role="alert"');
    expect(html).toContain('data-compaction="failed"');
    expect(html).toContain("대화를 압축하지 못했습니다.");
    expect(html).toContain("Compaction summary did not match the required template");
    expect(html).toContain("text-danger");
  });
});

describe("RetryIndicator", () => {
  it("counts down to the attempt with its reason; the seconds stay out of the live region", () => {
    vi.useFakeTimers();
    vi.setSystemTime(NOW);
    const html = renderToStaticMarkup(<RetryIndicator retry={{ attempt: 2, at: NOW + 6000, status: 429, kind: "provider.rate-limit" }} />);
    expect(html).toContain('data-session-retry="waiting"');
    expect(html).toContain('role="status"');
    expect(html).toContain("다시 시도 예정 · 2번째 시도");
    expect(html).toContain('<span aria-hidden="true"> · 6초 후</span>');
    expect(html).toContain("요청 제한");
  });

  it("says the attempt is running once its time has passed", () => {
    vi.useFakeTimers();
    vi.setSystemTime(NOW + 7000);
    const html = renderToStaticMarkup(<RetryIndicator retry={{ attempt: 3, at: NOW + 6000, status: 502 }} />);
    expect(html).toContain('data-session-retry="retrying"');
    expect(html).toContain("다시 시도하는 중…");
    expect(html).not.toContain("초 후");
    expect(html).toContain("서버 오류");
  });

  it("wraps a long Native message instead of widening the pane", () => {
    vi.useFakeTimers();
    vi.setSystemTime(NOW);
    const html = renderToStaticMarkup(<RetryIndicator retry={{ attempt: 2, at: NOW + 3000, message: "a".repeat(120) }} />);
    expect(html).toContain("flex-wrap");
    expect(html).toContain("[overflow-wrap:anywhere]");
    expect(html).toContain(`${"a".repeat(79)}…`);
  });
});

describe("CompactionConfirm", () => {
  it("is closed until a menu asks", () => {
    expect(renderToStaticMarkup(<CompactionConfirm />)).not.toContain("대화를 압축할까요?");
  });

  it("asks before compacting, with 압축 and 취소", () => {
    askCompaction("pv~s1");
    const html = renderToStaticMarkup(<CompactionConfirm />);
    expect(html).toContain("대화를 압축할까요?");
    expect(html).toContain("지금까지의 대화를 요약해 다음 요청부터 그 요약을 씁니다. 대화 기록은 그대로 남습니다.");
    expect(html).toMatch(/<button[^>]*>압축<\/button>/);
    expect(html).toMatch(/<button[^>]*>취소<\/button>/);
  });
});

describe("where the pieces are mounted", () => {
  const raw = import.meta.glob<string>(["./ChatPane.tsx", "./AppShell.tsx"], { query: "?raw", import: "default", eager: true });
  const chatPane = raw["./ChatPane.tsx"];
  const appShell = raw["./AppShell.tsx"];

  it("the conversation pane shows the compaction, the retry and offers the background move", () => {
    expect(chatPane).toContain("<CompactionBanner compaction={session.compaction} />");
    expect(chatPane).toContain("<RetryIndicator retry={session.retry} />");
    expect(chatPane).toContain("background={background}");
  });

  it("AppShell asks once for every menu, and skips a compaction-only run in its notification", () => {
    expect(appShell).toContain("<CompactionConfirm />");
    expect(appShell).toContain("finishedRuns(prevRunningKeysRef.current, sessions)");
  });
});
