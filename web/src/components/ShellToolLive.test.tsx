// Static renders (no DOM): a running shell tool shows the end of its output
// and the move to the background without a click, and nothing of it once the
// command has finished. The names and hooks here are the ones the live spec
// (tests/native-live.pw.ts) looks for.
import { renderToStaticMarkup } from "react-dom/server";
import { describe, expect, it, vi } from "vitest";
import { StepChoices } from "../lib/step-choices";
import { buildAssistantTimeline } from "../lib/tool-grouping";
import type { AttentionItem, ConversationPart } from "../lib/types";
import { BackgroundButton, ShellOutput, type ShellBackground } from "./ShellToolLive";
import { StepLine } from "./turn/ToolLines";

const part = (over: Partial<ConversationPart> = {}): ConversationPart => ({
  id: "live-tool-call_probe_16",
  kind: "tool",
  call: "call_probe_16",
  name: "shell",
  status: "running",
  title: "for i in 1 2 3 4 5 6; do echo probe-$i; sleep 1; done",
  output: "probe-1\nprobe-2\n",
  ...over,
});

const line = (p: ConversationPart, background?: ShellBackground, waitsFor?: "permission" | "form") => {
  const choices = new StepChoices();
  const attentionItems = waitsFor ? [{ id: "ask", call: p.call, kind: waitsFor } as AttentionItem] : [];
  const entry = buildAssistantTimeline({ parts: [p], turnText: "", stopped: new Map(), cutShort: false, live: true, choices, surfaces: [], panels: [], attentionItems })[0];
  if (entry.kind !== "step") throw new Error("no step");
  return renderToStaticMarkup(<StepLine step={entry.step} place={{ workspaceId: "ws1", onJump: () => {}, background, choices }} />);
};

const offer = (pending = false): ShellBackground => ({ pending, run: vi.fn() });

describe("ShellOutput", () => {
  it("is a bounded monospace box that wraps long lines instead of scrolling sideways", () => {
    const html = renderToStaticMarkup(<ShellOutput text={"probe-1\n" + "x".repeat(400)} live />);
    expect(html).toContain('data-shell-output="live"');
    expect(html).toContain("font-mono");
    expect(html).toContain("max-h-60");
    expect(html).toContain("overflow-y-auto");
    expect(html).toContain("overflow-x-hidden");
    expect(html).toContain("whitespace-pre-wrap");
    expect(html).toContain("[overflow-wrap:anywhere]");
    // Theme colors, readable in both themes.
    expect(html).toContain("bg-code-bg");
    expect(html).toContain("text-dim");
  });

  it("is marked live only while the command runs", () => {
    expect(renderToStaticMarkup(<ShellOutput text="done" live={false} />)).not.toContain("data-shell-output");
  });
});

it("says of a call that it was allowed without a question, and why", () => {
  expect(line(part())).not.toContain("자동 허용");
  const html = line(part({ auto: "access", status: "completed" }));
  expect(html).toContain("data-tool-auto");
  expect(html).toContain("자동 허용");
  expect(html).toContain('title="허락한 프로젝트를 쓰는 요청이라 묻지 않고 허용했습니다."');
  expect(line(part({ auto: "auto", status: "completed" }))).toContain('title="이 프로젝트에서 ‘묻지 않고 진행’을 켜 두어 묻지 않고 허용했습니다."');
  expect(line(part({ auto: "turn", status: "completed" }))).toContain("이번 실행이 끝날 때까지 유지됩니다.");
});

describe("a call that waits for the user", () => {
  it("does not say it runs, and offers nothing that needs it to", () => {
    const waiting = line(part({ output: undefined }), offer(), "permission");
    expect(waiting).toContain("승인 대기");
    expect(waiting).not.toContain("실행 중");
    expect(waiting).not.toContain("data-background-tool");
    expect(waiting).not.toContain("data-shell-output");
    expect(line(part({ name: "question" }), undefined, "form")).toContain("답변 대기");
    const running = line(part({ output: undefined }), offer());
    expect(running).toContain("실행 중");
    expect(running).toContain("data-background-tool");
  });

  it("has nothing to open until there is something to see", () => {
    const waiting = line(part({ output: undefined, input: { command: "sleep 6" } }), undefined, "permission");
    expect(waiting).not.toContain("<button");
    expect(waiting).not.toContain("aria-expanded");
    for (const more of [{ output: "probe-1\n" }, { intent: "세부 내용" }, { name: "read", input: { limit: 20 } }]) {
      expect(line(part({ output: undefined, ...more }), undefined, "permission"), JSON.stringify(more)).toContain("aria-expanded");
    }
  });
});

describe("BackgroundButton", () => {
  it("offers the move, then says it is under way and cannot be pressed again", () => {
    const idle = renderToStaticMarkup(<BackgroundButton pending={false} onClick={() => {}} />);
    expect(idle).toContain("백그라운드로 전환");
    expect(idle).toContain("data-background-tool");
    expect(idle).not.toContain('disabled=""');
    const pending = renderToStaticMarkup(<BackgroundButton pending onClick={() => {}} />);
    expect(pending).toContain("전환하는 중…");
    expect(pending).not.toContain("백그라운드로 전환");
    expect(pending).toContain('disabled=""');
    expect(pending).toContain('aria-busy="true"');
  });
});

describe("a command in the transcript", () => {
  it("shows a running command's output and the move to the background without a click", () => {
    const html = line(part(), offer());
    expect(html).toContain('data-tool-status="running"');
    expect(html).toContain('data-tool-shell="true"');
    expect(html).toContain('data-tool-call="call_probe_16"');
    expect(html).toContain('data-shell-output="live"');
    expect(html).toContain("probe-1\nprobe-2\n");
    expect(html).toContain("백그라운드로 전환");
    expect(html).toContain("실행 중");
  });

  it("offers the move before the command printed anything, with no empty output box", () => {
    const html = line(part({ name: "bash", title: "sleep 45; echo bg-done", output: undefined }), offer());
    expect(html).toContain("sleep 45; echo bg-done");
    expect(html).toContain("백그라운드로 전환");
    expect(html).not.toContain("data-shell-output");
    expect(html).not.toContain("<pre");
  });

  it("shows the pending move", () => {
    expect(line(part(), offer(true))).toContain("전환하는 중…");
  });

  it("has no move when the session does not offer it (older Daemon, Provider, idle session)", () => {
    const html = line(part());
    expect(html).toContain('data-shell-output="live"');
    expect(html).not.toContain("백그라운드로 전환");
    // A running command with nothing printed has no empty body.
    expect(line(part({ output: undefined }))).not.toContain("<pre");
  });

  it("drops the live box and the move once the command finished", () => {
    const html = line(part({ status: "completed", output: "probe-1\nprobe-6\n" }), offer());
    expect(html).toContain('data-tool-status="done"');
    expect(html).not.toContain("data-shell-output");
    expect(html).not.toContain("백그라운드로 전환");
    expect(line(part({ status: "error", error: "exit 1" }), offer())).not.toContain("백그라운드로 전환");
  });

  it("offers the move on shell tools only", () => {
    const html = line(part({ name: "read", title: "README.md", output: "# x" }), offer());
    expect(html).not.toContain("백그라운드로 전환");
    expect(html).not.toContain("data-tool-shell");
    expect(html).not.toContain("data-shell-output");
  });
});
