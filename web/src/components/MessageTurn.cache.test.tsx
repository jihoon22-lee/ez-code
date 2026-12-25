import MarkdownIt from "markdown-it";
import { renderToStaticMarkup } from "react-dom/server";
import { afterEach, expect, it, vi } from "vitest";
import { renderMarkdownHtml } from "../lib/markdown";
import { groupMessagesIntoTurns } from "../lib/turn-grouping";
import { MessageTurn } from "./MessageTurn";

function render(text: string, streaming: boolean) {
  const turn = groupMessagesIntoTurns([{ id: "live", role: "assistant", text }])[0]!;
  return renderToStaticMarkup(
    <MessageTurn turn={turn} assistantLabel="응답" workspaceId="w" streaming={streaming} surfaces={[]} attentionItems={[]} onSurfaceUpdated={() => {}} />,
  );
}

afterEach(() => { vi.restoreAllMocks(); });

it("keeps completed turns reusable without retaining intermediate answers", () => {
  const parse = vi.spyOn(MarkdownIt.prototype, "render");
  const stable = "먼저 완료한 **응답**";
  const first = render(stable, false);
  for (let i = 0; i < 270; i++) render("작성 중인 본문 " + i, true);
  expect(render(stable, false)).toBe(first);
  expect(parse.mock.calls.filter(([text]) => text === stable)).toHaveLength(1);
  const final = "작성 중인 본문 269";
  expect(render(final, false)).toContain(final);
  render(final, false);
  // The live preview and the first completed render ran the parser.
  expect(parse.mock.calls.filter(([text]) => text === final)).toHaveLength(2);
});

it("keeps both parts of a growing answer out of the shared cache", () => {
  const parse = vi.spyOn(MarkdownIt.prototype, "render");
  const prefix = "긴 문단 ".repeat(100) + "\n\n";
  const tail = "지금 상태\n아직 작성 중인 **마지막 문단**";
  const first = render(prefix + tail, true);
  expect(first).toContain("<strong>마지막 문단</strong>");
  expect(render(prefix + tail, true)).toBe(first);
  for (const part of [prefix, tail]) {
    expect(parse.mock.calls.filter(([text]) => text === part)).toHaveLength(2);
  }
});

it("evicts long completed messages by size even before the item limit", () => {
  const parse = vi.spyOn(MarkdownIt.prototype, "render");
  const long = "보관한 본문 ".repeat(5_000);
  const first = renderMarkdownHtml(long);
  for (let i = 0; i < 20; i++) renderMarkdownHtml(long + i);
  expect(renderMarkdownHtml(long)).toBe(first);
  expect(parse.mock.calls.filter(([text]) => text === long)).toHaveLength(2);
});
