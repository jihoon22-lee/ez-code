// @vitest-environment happy-dom
import { beforeEach, expect, it, vi } from "vitest";
import { choose, closeMenu, componentFixture, openMenu } from "../../../tests/component-fixture";
import { AddMenu } from "./AddMenu";

const { button, render } = componentFixture();
const acts = { files: vi.fn(), references: vi.fn(), commands: vi.fn(), voice: vi.fn(), set: vi.fn(), retry: vi.fn() };
beforeEach(() => { for (const act of Object.values(acts)) act.mockClear(); });
const guide = { supported: true, ready: true, failed: false, busy: false, enabled: false, set: acts.set, retry: acts.retry };
const show = (props: Partial<Parameters<typeof AddMenu>[0]> = {}) => render(
  <AddMenu offline={false} readOnly={false} files={{ hint: "텍스트와 이미지", usable: true, onChoose: acts.files }} guide={guide}
    onReferences={acts.references} onCommands={acts.commands} onVoice={acts.voice} {...props} />,
);
const plus = () => button("메시지에 추가");
/** What the menu says, entry by entry; `off` for one that cannot be used. */
async function read() {
  const entries = (await openMenu(plus())).map((el) => ({
    id: el.dataset.menuId, text: el.textContent, off: el.hasAttribute("data-disabled"), on: el.getAttribute("aria-checked"),
  }));
  await closeMenu();
  return entries;
}
const names = async () => (await read()).map(({ text }) => text);

it("has what the row of icons had, and each does the same", async () => {
  await show();
  expect(await names()).toEqual([
    "파일 첨부텍스트와 이미지",
    "다른 작업 경로·세션의 내용 참조",
    "스니펫과 명령/",
    "A2UI 카드표, 차트, 다이어그램을 카드로 그리게 합니다.",
    "음성 모델",
  ]);
  const doing = { "파일 첨부": acts.files, "다른 작업 경로": acts.references, "스니펫": acts.commands, "음성 모델": acts.voice };
  for (const [name, act] of Object.entries(doing)) {
    await choose(plus(), name);
    await vi.waitFor(() => expect(act, name).toHaveBeenCalledOnce());
  }
  await choose(plus(), "A2UI 카드");
  expect(acts.set).toHaveBeenCalledExactlyOnceWith(true);
});

it("leaves out what the Provider or the Daemon does not have", async () => {
  await show({ onReferences: undefined, onVoice: undefined, guide: { ...guide, supported: false } });
  expect(await names()).toEqual(["파일 첨부텍스트와 이미지", "스니펫과 명령/"]);
});

it("says why something cannot be used now", async () => {
  await show({ files: { hint: "이 모델은 파일을 받지 않습니다.", usable: false, onChoose: acts.files } });
  expect((await read())[0]).toMatchObject({ text: "파일 첨부이 모델은 파일을 받지 않습니다.", off: true });
  await show({ offline: true });
  expect((await read()).slice(0, 3)).toMatchObject([
    { text: "파일 첨부Provider가 오프라인입니다.", off: true },
    { text: "다른 작업 경로·세션의 내용 참조Provider가 오프라인입니다.", off: true },
    { text: "스니펫과 명령Provider가 오프라인입니다./", off: true },
  ]);
  await show({ readOnly: true });
  expect(await names()).toEqual(["파일 첨부읽기 전용 리뷰에서는 파일을 첨부할 수 없습니다.", "다른 작업 경로·세션의 내용 참조", "음성 모델"]);
});

it("shows whether the cards are on, and only what is known of it", async () => {
  const card = async () => (await read()).find(({ id }) => id === "rich-ui");
  await show({ guide: { ...guide, enabled: true } });
  expect(await card()).toMatchObject({ on: "true", off: false });
  await show({ guide: { ...guide, ready: false } });
  expect(await card()).toMatchObject({ on: null, off: true });
  await show({ guide: { ...guide, ready: false, failed: true } });
  expect(await card()).toMatchObject({ text: "A2UI 카드 상태 다시 확인켜져 있는지 확인하지 못했습니다.", on: null, off: false });
  await choose(plus(), "A2UI 카드 상태 다시 확인");
  expect(acts.retry).toHaveBeenCalledOnce();
  expect(acts.set).not.toHaveBeenCalled();
});
