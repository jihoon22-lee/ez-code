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

describe("the notice at the end of the conversation", () => {
  it("says the answer was cut, and not that the user stopped it", () => {
    const html = renderToStaticMarkup(<CutRunNotice />);
    expect(html).toContain("data-run-cut");
    expect(html).toContain(CUT_RUN.label);
    expect(html).toContain("다시 요청하세요");
    expect(html).not.toContain(INTERRUPTED.text);
  });
});
