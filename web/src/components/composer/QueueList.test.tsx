// @vitest-environment happy-dom
import { beforeEach, expect, it, vi } from "vitest";
import { componentFixture, openMenu } from "../../../tests/component-fixture";
import { queueViews } from "../../lib/queue-state";
import type { QueueItem } from "../../lib/types";
import { QueueList } from "./QueueList";

const pointer = vi.hoisted(() => ({ coarse: false }));
vi.mock("../../ui/use-coarse-pointer", () => ({ useCoarsePointer: () => pointer.coarse }));

const { button, click, get, render } = componentFixture();
const acts = { onAct: vi.fn(), onEdit: vi.fn(), onSettle: vi.fn(), onForget: vi.fn() };
beforeEach(() => {
  pointer.coarse = false;
  for (const act of Object.values(acts)) act.mockClear();
});
const item = (id: string, change: Partial<QueueItem> = {}): QueueItem => ({
  id, text: `요청 ${id}`, state: "waiting", revision: 1, generation: "gen", epoch: "ep", session: "s", project: "p", workspace: "w", ...change,
} as QueueItem);
const show = (items: QueueItem[], unsettled: { id: string; text: string }[] = []) => render(
  <QueueList items={items} views={queueViews(items, { generation: "gen", providerEpoch: "ep", providerOnline: true })} unsettled={unsettled} {...acts} />,
);
const rows = () => Array.from(document.querySelectorAll<HTMLElement>("[data-queue-phase]"));
const names = (row: HTMLElement) => Array.from(row.querySelectorAll("button"), (b) => b.getAttribute("aria-label") ?? b.textContent);

it("lists what waits, and moves only what can be moved", async () => {
  await show([]);
  expect(document.querySelector("[role=group]")).toBeNull();
  await show([item("1", { state: "sending" }), item("2"), item("3")]);
  expect(get("[role=group]").textContent).toContain("대기 중인 후속 요청 (3)");
  expect(rows().map(names)).toEqual([
    ["대기열 항목 삭제"],
    ["대기열 아래로 이동", "대기열 항목 편집", "대기열 항목 삭제"],
    ["대기열 위로 이동", "대기열 항목 편집", "대기열 항목 삭제"],
  ]);
  await click(button("대기열 위로 이동"));
  expect(acts.onAct).toHaveBeenCalledExactlyOnceWith(expect.objectContaining({ id: "3" }), "up");
});

it("has the same in one menu where a finger points", async () => {
  pointer.coarse = true;
  await show([item("1"), item("2")]);
  expect(rows().map(names)).toEqual([["대기열 항목 메뉴"], ["대기열 항목 메뉴"]]);
  const entries = await openMenu(rows()[1].querySelector("button")!);
  expect(entries.map((el) => el.textContent)).toEqual(["위로 이동", "입력창으로 가져오기", "삭제"]);
  await click(entries[1]);
  expect(acts.onEdit).toHaveBeenCalledExactlyOnceWith(expect.objectContaining({ id: "2" }));
});

it("says in words what can be done with one that stopped, and with one nobody confirmed", async () => {
  await show([item("1", { epoch: "before" }), item("2")], [{ id: "x", text: "알 수 없음" }]);
  expect(rows().map((row) => row.dataset.queuePhase)).toEqual(["unsettled", "stopped", "waiting"]);
  expect(names(rows()[0])).toEqual([" 다시 확인", " 지우기"]);
  expect(names(rows()[1])).toEqual(["대기열 아래로 이동", " 다시 보내기", " 편집", " 삭제"]);
  expect(rows()[2].textContent).toContain("앞 항목이 중단되어 기다리고 있습니다");
  await click(rows()[0].querySelectorAll("button")[0]);
  await click(rows()[0].querySelectorAll("button")[1]);
  expect(acts.onSettle).toHaveBeenCalledOnce();
  expect(acts.onForget).toHaveBeenCalledExactlyOnceWith("x");
  await click(rows()[1].querySelectorAll("button")[1]);
  expect(acts.onAct).toHaveBeenCalledExactlyOnceWith(expect.objectContaining({ id: "1" }), "resume");
});
