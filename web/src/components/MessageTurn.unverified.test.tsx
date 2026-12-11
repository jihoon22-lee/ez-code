// Static render: an assistant turn whose streamed preview could not be
// verified after a stream gap carries the marker and the notice; a normal turn
// does not. The data derivation is tested in lib/turn-grouping.test.ts.
import { renderToStaticMarkup } from "react-dom/server";
import { describe, expect, it } from "vitest";
import { groupMessagesIntoTurns } from "../lib/turn-grouping";
import type { Message } from "../lib/types";
import { MessageTurn } from "./MessageTurn";

const render = (messages: Message[]) => {
  const turn = groupMessagesIntoTurns(messages)[0]!;
  return renderToStaticMarkup(
    <MessageTurn turn={turn} assistantLabel="어시스턴트" workspaceId="ws1" surfaces={[]} attentionItems={[]} onSurfaceUpdated={() => {}} />,
  );
};

describe("MessageTurn's unverified preview notice", () => {
  it("shows the marker and the notice for a turn whose preview could not be verified", () => {
    const html = render([{ id: "a1", role: "assistant", text: "중간부터 받은 답변", unverified: true }]);
    expect(html).toContain("data-turn-unverified");
    expect(html).toContain("연결이 끊긴 동안 시작된 응답이라 앞부분이 빠져 있을 수 있습니다");
    expect(html).toContain("중간부터 받은 답변");
  });

  it("shows neither for a normal turn", () => {
    const html = render([{ id: "a1", role: "assistant", text: "정상 답변" }]);
    expect(html).toContain("정상 답변");
    expect(html).not.toContain("data-turn-unverified");
    expect(html).not.toContain("앞부분이 빠져 있을 수 있습니다");
  });
});
