// Static render: in the answer of a run that ended with its Provider process
// a step Native still records as running reads as unfinished, not as running;
// in any other turn it reads as running. The notice at the end of the
// conversation says what happened without calling it the user's stop.
import { renderToStaticMarkup } from "react-dom/server";
import { describe, expect, it } from "vitest";
import { CUT_RUN, INTERRUPTED } from "../lib/conversation-format";
import { groupMessagesIntoTurns } from "../lib/turn-grouping";
import type { Message } from "../lib/types";
import { CutRunNotice } from "./CutRunNotice";
import { MessageTurn } from "./MessageTurn";

const answer: Message[] = [
  {
    id: "a1",
    role: "assistant",
    text: "파일을 고치는 중이었습니다",
    parts: [
      { id: "p1", kind: "tool", name: "bash", status: "running", input: { command: "make test" } },
      { id: "p2", kind: "tool", name: "read", status: "completed", path: "/w/a.ts" },
      { id: "p3", kind: "tool", name: "bash", status: "error", error: "exit 1", input: { command: "false" } },
    ],
  } as Message,
];

const render = (cutShort: boolean) => {
  const turn = groupMessagesIntoTurns(answer)[0]!;
  return renderToStaticMarkup(
    <MessageTurn turn={turn} assistantLabel="어시스턴트" workspaceId="ws1" surfaces={[]} attentionItems={[]} cutShort={cutShort} onSurfaceUpdated={() => {}} />,
  );
};
const statuses = (html: string) => [...html.matchAll(/data-tool-status="([a-z]+)"/g)].map((m) => m[1]);

describe("the answer of a run that ended with its Provider", () => {
  it("shows the step that was running as unfinished and leaves the others as they ended", () => {
    const html = render(true);
    expect(statuses(html)).toContain("unfinished");
    expect(statuses(html)).not.toContain("running");
    expect(statuses(html)).toContain("error");
    expect(html).toContain(CUT_RUN.step);
    expect(html).not.toContain("실행 중");
  });

  it("is the only turn treated so: elsewhere a running step reads as running", () => {
    const html = render(false);
    expect(statuses(html)).toContain("running");
    expect(statuses(html)).not.toContain("unfinished");
    expect(html).not.toContain(CUT_RUN.step);
  });
});

// What the pinned versions send for a reply stopped while its shell command
// ran (2.4.3 and 2.5.1: the command printed "started"; 2.2.5 closes the call
// with "Tool execution interrupted"), journey steps o and m.
const stopPart = { id: "error", kind: "error", name: "aborted", detail: "Step interrupted", error: "Step interrupted" };
const closing = "started\n\n[full output saved to /srv/x/sh_1.out]\n\nCommand interrupted by the user (shell ID: sh_1).";
const stoppedShell = {
  id: "t2",
  kind: "tool",
  call: "c2",
  name: "shell",
  status: "error",
  input: { command: "echo started; sleep 300" },
  detail: `echo started; sleep 300\n${closing}`,
  error: closing,
};
const failedLint = { id: "t1", kind: "tool", call: "c1", name: "bash", status: "error", input: { command: "make lint" }, error: "exit status 2" };
const renderParts = (parts: Message["parts"], cutShort = false, message: Partial<Message> = {}, streaming = false) => {
  const turn = groupMessagesIntoTurns([{ id: "a1", role: "assistant", text: "", parts, ...message } as Message])[0]!;
  return renderToStaticMarkup(
    <MessageTurn turn={turn} assistantLabel="어시스턴트" workspaceId="ws1" surfaces={[]} attentionItems={[]} cutShort={cutShort} streaming={streaming} onSurfaceUpdated={() => {}} />,
  );
};
const card = (html: string, call: string) => html.match(new RegExp(`<div data-tool-card="true" data-tool-status="[a-z]+" data-tool-call="${call}".*?(?=<div data-tool-card|<div data-turn-interrupted|$)`, "s"))?.[0] ?? "";

describe("the call that ran when its reply was stopped", () => {
  it("reads 중단됨 with what it printed, without Native's closing words, and counts as no failure", () => {
    const html = renderParts([failedLint, stoppedShell, stopPart]);
    expect(statuses(html)).toEqual(["error", "stopped"]);
    const stopped = card(html, "c2");
    expect(stopped).toContain(INTERRUPTED.label);
    expect(stopped).not.toContain("오류");
    // What the command printed before the stop stays in sight.
    expect(stopped).toContain("started");
    for (const words of ["full output saved", "/srv/x", "Command interrupted"]) expect(html).not.toContain(words);
    // The earlier failure of the same reply still reads 오류.
    expect(card(html, "c1")).toContain("오류");
    expect(card(html, "c1")).toContain("exit status 2");
  });

  it("is not counted as a failure: alone it leaves the steps closed", () => {
    const html = renderParts([{ ...stoppedShell, error: "Tool execution interrupted", detail: "sleep 300\nTool execution interrupted" }, stopPart]);
    expect(statuses(html)).toEqual(["stopped"]);
    expect(html).not.toContain("오류");
    expect(html).not.toContain("Tool execution interrupted");
  });

  it("reads 끝나지 않음 in the answer of a cut run", () => {
    const html = renderParts([{ ...stoppedShell, name: "write", input: {}, error: "Tool execution interrupted", detail: "Tool execution interrupted" }, stopPart], true);
    expect(statuses(html)).toEqual(["unfinished"]);
    expect(html).toContain(CUT_RUN.step);
    expect(html).not.toContain("오류");
    expect(html).not.toContain("Tool execution interrupted");
  });

  // Journey step m on 2.5.1 and a busy machine: the process closed the call
  // and was gone before it closed the reply.
  it("reads 끝나지 않음 in a cut run whose reply Native did not close", () => {
    const html = renderParts([stoppedShell], true);
    expect(statuses(html)).toEqual(["unfinished"]);
    expect(html).toContain(CUT_RUN.step);
    expect(html).toContain("started");
    for (const words of ["오류", "full output saved", "/srv/x", "Command interrupted"]) expect(html).not.toContain(words);
    // After another run it reads like every older call that was stopped. In a
    // run that goes on, the words are about that one command.
    expect(statuses(renderParts([stoppedShell]))).toEqual(["stopped"]);
    expect(statuses(renderParts([stoppedShell], false, {}, true))).toEqual(["error"]);
  });

  it("leaves a failure followed by more of the reply, and any failure of a reply that was not stopped, as 오류", () => {
    expect(statuses(renderParts([failedLint, { id: "x", kind: "text", end: 4 }, stopPart], false, { text: "실패함" }))).toEqual(["error"]);
    expect(statuses(renderParts([stoppedShell], false, { completed: 5 }))).toEqual(["error"]);
    expect(statuses(renderParts([failedLint], true))).toEqual(["error"]);
  });
});

describe("the notice at the end of the conversation", () => {
  it("says the answer was cut, and not that the user stopped it", () => {
    const html = renderToStaticMarkup(<CutRunNotice />);
    expect(html).toContain("data-run-cut");
    expect(html).toContain(CUT_RUN.label);
    expect(html).toContain("다시 요청하세요");
    expect(html).not.toContain(INTERRUPTED.text);
  });
});
