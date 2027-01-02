// @vitest-environment happy-dom
import { act } from "react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { componentFixture, key, openMenu } from "../../../tests/component-fixture";
import { groupMessagesIntoTurns, type GroupedTurn } from "../../lib/turn-grouping";
import type { Message } from "../../lib/types";
import { formatClockTime } from "../../lib/utils";
import { MessageTurn } from "../MessageTurn";

// The kind of pointer is asked once, when the module is loaded.
const pointer = vi.hoisted(() => ({ coarse: false }));
vi.mock("../../ui/use-coarse-pointer", () => ({ useCoarsePointer: () => pointer.coarse }));

const AT = Date.UTC(2026, 11, 31, 3, 21);
const answer = groupMessagesIntoTurns([
  {
    id: "a1", role: "assistant", text: "고쳤습니다.", created: AT, completed: AT + 12_000, model: "anthropic/claude-sonnet-4-5", finish: "stop",
    usage: { input: 900, output: 400, total: 1300 }, timing: { source: "live", durationMs: 12_000, ttftMs: 2000, genMs: 10_000 },
    parts: [{ id: "x", kind: "text", start: 0, end: 6 }],
  },
])[0]!;
const question = groupMessagesIntoTurns([{ id: "u1", role: "user", text: "고쳐줘.", created: AT }])[0]!;

const copied: string[] = [];
const does = {
  onRetry: vi.fn(),
  onRestoreCheckpoint: vi.fn(),
  onCopyFromHere: vi.fn(),
  onCopyWithQuestion: vi.fn(),
  onStartSelect: vi.fn(),
  onPendingRetry: vi.fn(),
};
const ttsTarget = { providerId: "fixture", model: "mock/say", storageScope: "s", project: "p", workspace: "w" };

let speech = () => new Response(new Blob(["sound"]));
const { get, button, render, click, calls } = componentFixture(({ url }) => (url.endsWith("/audio/speech") ? speech() : undefined));

beforeEach(() => {
  pointer.coarse = false;
  copied.length = 0;
  for (const made of Object.values(does)) made.mockClear();
  Object.defineProperty(navigator, "clipboard", { configurable: true, value: { writeText: async (text: string) => void copied.push(text) } });
});

type Props = Partial<Parameters<typeof MessageTurn>[0]>;
const show = (turn: GroupedTurn, props: Props = {}) =>
  render(<MessageTurn key={turn.key} turn={turn} assistantLabel="Claude Code" workspaceId="w" surfaces={[]} attentionItems={[]} onSurfaceUpdated={() => {}} {...does} {...props} />);

const head = () => get("[data-turn-head]");
/** What of the head is seen without pointing at the turn. */
const atRest = () => [...head().children].filter((el) => !el.className.includes("opacity-0")).map((el) => el.textContent);
const names = (entries: HTMLElement[]) => entries.map((el) => el.textContent);
const time = formatClockTime(AT);

describe("the line above a turn", () => {
  it("says who answered, when, with what and how fast, and is seen once the turn is pointed at", async () => {
    await show(answer);
    expect(get("article").getAttribute("aria-label")).toBe(`응답 · claude-sonnet-4-5 · ${time}`);
    expect(head().textContent).toContain(`claude-sonnet-4-5· Claude Code · ${time} · 1.3k tok ·TTFT 2.0s · 40.0 tok/s · 12.0s`);
    expect(atRest()).toEqual([]);
    for (const el of head().children) expect(el.className).toContain("group-hover/turn:opacity-100");
  });

  it("keeps the model in sight where it is another one than before", async () => {
    await show(answer, { modelChanged: true });
    expect(atRest()).toEqual(["claude-sonnet-4-5"]);
  });

  it("stays in sight while its details are open", async () => {
    await show(answer);
    await click(get("[data-turn-perf]"));
    expect(get("[data-turn-perf-detail]").textContent).toContain("총 소요 시간");
    expect(atRest()).toHaveLength(head().children.length);
    await click(get("[data-turn-perf]"));
    expect(document.querySelector("[data-turn-perf-detail]")).toBeNull();
    expect(atRest()).toEqual([]);
  });

  it("stays in sight while the answer is read aloud, and stops it", async () => {
    const played: string[] = [];
    vi.stubGlobal("Audio", class { play = async () => void played.push("play"); pause = () => void played.push("pause"); });
    vi.stubGlobal("URL", Object.assign(URL, { createObjectURL: () => "blob:x", revokeObjectURL: () => {} }));
    await show(answer, { ttsTarget });
    await click("음성으로 듣기");
    expect(calls.at(-1)).toMatchObject({ method: "POST", body: { text: "고쳤습니다.", model: "mock/say" } });
    expect(played).toEqual(["play"]);
    expect(atRest()).toHaveLength(head().children.length);
    await click("음성 재생 정지");
    expect(played).toEqual(["play", "pause"]);
    expect(atRest()).toEqual([]);
  });

  it("copies, asks again and brings files back with a button each", async () => {
    await show(answer);
    await click("응답 복사 (Markdown)");
    expect(copied).toEqual(["고쳤습니다."]);
    expect(button("응답 복사 (Markdown)").textContent).toBe("복사됨");
    await click("질문을 입력창에 다시 불러오기");
    expect(does.onRetry).toHaveBeenLastCalledWith("a1", "");

    await show(question, { checkpointId: "cp1" });
    expect(get("article").getAttribute("aria-label")).toBe(`내 메시지 · ${time}`);
    expect(head().textContent).toBe(`${time}다시 시도이전으로 복원복사`);
    await click("질문을 입력창에 다시 불러오기");
    expect(does.onRetry).toHaveBeenLastCalledWith("u1", "고쳐줘.");
    await click("파일을 이 메시지를 보내기 전으로 되돌리기");
    expect(does.onRestoreCheckpoint).toHaveBeenCalledWith("cp1", "고쳐줘.");

    await show(question, { checkpointId: "cp1", checkpointUnavailable: "복원할 수 없음" });
    expect(button("복원할 수 없음").disabled).toBe(true);
    // Why is always in sight, not only while the turn is pointed at.
    expect([...get("article").querySelectorAll("p")].map((el) => el.textContent)).toEqual(["복원할 수 없음"]);
  });

  it("is an empty place while a message is on its way, whose state and ways out are in sight", async () => {
    const failed: Message = { id: "u2", role: "user", text: "보내는 중", pending: "failed", pendingError: "연결이 끊겼습니다" };
    await show(groupMessagesIntoTurns([failed])[0]!);
    expect(document.querySelector("[data-turn-head], [data-turn-menu]")).toBeNull();
    expect(get("article").textContent).toContain("연결이 끊겼습니다");
    await click("다시 시도");
    expect(does.onPendingRetry).toHaveBeenCalledWith("u2");
  });
});

describe("the menu of a turn", () => {
  it("does all that the buttons do, with the keyboard too", async () => {
    await show(answer, { ttsTarget });
    const opener = button("응답 메뉴");
    await act(async () => opener.focus());
    await key(opener, "Enter");
    const entries = [...document.querySelectorAll<HTMLElement>("[role=menuitem], [role=menuitemcheckbox]")];
    expect(names(entries)).toEqual([
      "Markdown으로 복사 (제목·코드 서식 유지)", "텍스트로 복사 (서식 없이)", "질문과 함께 복사", "여기부터 끝까지 복사 (Markdown)", "메시지 선택…",
      "다시 시도질문을 입력창에 다시 불러오기", "음성으로 듣기", "응답 성능 상세",
    ]);
    await act(async () => entries.find((el) => el.textContent === "응답 성능 상세")!.click());
    expect(get("[data-turn-perf-detail]")).toBeTruthy();
  });

  it.each([
    ["질문과 함께 복사", does.onCopyWithQuestion, ["a1"]],
    ["여기부터 끝까지 복사", does.onCopyFromHere, ["a1"]],
    ["메시지 선택…", does.onStartSelect, ["a1"]],
    ["다시 시도", does.onRetry, ["a1", ""]],
  ])("%s", async (label, done, given) => {
    await show(answer);
    const entry = (await openMenu(button("응답 메뉴"))).find((el) => el.textContent?.startsWith(label))!;
    await act(async () => entry.click());
    expect(done).toHaveBeenCalledWith(...given);
  });
});

describe("a turn on a touch screen", () => {
  beforeEach(() => { pointer.coarse = true; });

  it("has one button, whose menu says all that the line says and does all that it does", async () => {
    await show(answer, { ttsTarget });
    expect(document.querySelector("[data-turn-head]")).toBeNull();
    expect([...get("article").querySelectorAll("button")].map((el) => el.getAttribute("aria-label"))).toEqual(["응답 메뉴"]);
    const entries = names(await openMenu(button("응답 메뉴")));
    const menu = get("[role=menu]");
    expect(menu.getAttribute("aria-label")).toBe(`응답 · ${time}`);
    expect(menu.textContent).toContain("claude-sonnet-4-5 · Claude Code · 1.3k tok · TTFT 2.0s · 40.0 tok/s · 12.0s");
    expect(entries).toContain("음성으로 듣기");
    expect(entries.some((name) => name?.startsWith("다시 시도"))).toBe(true);
  });

  it("says how fast the answer comes while it is written", async () => {
    const now = Date.now();
    const written = { ...answer, created: now - 5200, performance: undefined, liveTiming: { startedAt: now - 5200, firstTokenAt: now - 4000, chars: 800 } } as GroupedTurn;
    await show(written, { streaming: true });
    await openMenu(button("응답 메뉴"));
    expect(get("[role=menu] [data-live-perf]").textContent).toMatch(/^TTFT 1\.2\ds · ~[\d.]+ tok\/s · 5s$/);
    // Once it is written no clock runs on.
    await show(written);
    expect(get("[role=menu]").textContent).toContain("claude-sonnet-4-5");
    expect(document.querySelector("[data-live-perf]")).toBeNull();
  });

  it("offers the same for an own message", async () => {
    await show(question, { checkpointId: "cp1" });
    const entries = await openMenu(button("내 메시지 메뉴"));
    await act(async () => entries.find((el) => el.textContent?.startsWith("이전으로 복원"))!.click());
    expect(does.onRestoreCheckpoint).toHaveBeenCalledWith("cp1", "고쳐줘.");
  });

  it("names the model above the answer where it is another one than before", async () => {
    await show(answer);
    expect(get("article").textContent?.trim()).toBe("고쳤습니다.");
    await show(answer, { modelChanged: true });
    expect(get("article").textContent?.trim()).toBe("claude-sonnet-4-5고쳤습니다.");
  });
});
