// @vitest-environment happy-dom
import { act } from "react";
import { beforeEach, expect, it, vi } from "vitest";
import { componentFixture, input, key, pending, provider, session, type Call } from "../../tests/component-fixture";
import { sessionState } from "../../tests/session-state";
import { useAppStore } from "../store/app-store";
import { useUI } from "../store/ui-store";
import { LeftSidebar } from "./LeftSidebar";
import { SessionDialogs } from "./SessionDialogs";
import { SessionRow } from "./SessionRow";

const row = (native: string, title: string, over = {}) => ({ ...session, native, key: "fixture~" + native, title, ...over });
const [first, second, third] = [row("s1", "첫째"), row("s2", "둘째"), row("s3", "셋째")];
const child = row("kid", "작은 일", { parentNative: "s2" });
let answer: (r: Call) => unknown;
const { render, get, click, button, writes } = componentFixture((r) => answer(r));
beforeEach(() => {
  answer = () => ({});
  vi.spyOn(HTMLElement.prototype, "clientHeight", "get").mockReturnValue(750);
  vi.spyOn(HTMLElement.prototype, "offsetHeight", "get").mockReturnValue(40);
  useAppStore.setState({ ...sessionState([first, second, child, third]),
    providers: [{ ...provider, capabilities: { ...provider.capabilities, manageSessions: true } }] });
});

/** The sidebar, a list of 전체 프로젝트 with the last two sessions, and the dialogs, which the shell keeps. */
function Screen() {
  const dialog = useUI((s) => s.sessionDialog);
  return (
    <>
      <LeftSidebar />
      <main>{[second, third].map((s) => <SessionRow key={s.key} sessionKey={s.key} place="팀 노트, Local" />)}</main>
      {dialog && <SessionDialogs dialog={dialog} />}
    </>
  );
}
const settled = () => act(async () => { await new Promise((done) => setTimeout(done, 5)); });
const at = (place: "list" | "overview", s: { key: string }) =>
  get(place === "list" ? `[data-sidebar-session="${s.key}"]` : `[data-progress-row="${s.key}"]`);
const opener = (place: "list" | "overview", s: { key: string }) => at(place, s).querySelector<HTMLElement>("[data-open-session]")!;
const more = (place: "list" | "overview", s: { key: string }) => at(place, s).querySelector<HTMLElement>("[aria-haspopup=menu]")!;
const entry = (label: string) => {
  const found = Array.from(document.querySelectorAll<HTMLElement>("[role=menuitem]")).find((el) => el.textContent?.startsWith(label));
  expect(found, label).toBeTruthy();
  return found!;
};
/** Opens the menu of a row with its button, or with a right click, and chooses from it. */
async function choose(place: "list" | "overview", s: { key: string }, label: string, how: "button" | "right click" = "button") {
  await act(async () => {
    if (how === "button") {
      more(place, s).focus();
      more(place, s).dispatchEvent(new PointerEvent("pointerdown", { bubbles: true, cancelable: true, button: 0 }));
    } else at(place, s).dispatchEvent(new MouseEvent("contextmenu", { bubbles: true, cancelable: true, button: 2, clientX: 10, clientY: 10 }));
  });
  await click(entry(label));
  await settled();
  expect(get("[role=dialog]").contains(document.activeElement)).toBe(true);
}
const escape = async () => {
  await key(document.activeElement!, "Escape");
  await settled();
  expect(document.querySelector("[role=dialog]")).toBeNull();
};

it("allows a refused rename to be corrected but submits only once while waiting", async () => {
  const reply = pending<unknown>();
  answer = () => reply.promise;
  await render(<Screen />);
  await choose("overview", second, "이름 변경");
  const name = () => get<HTMLInputElement>("[role=dialog] input");
  expect(name().value).toBe(second.title);
  await input(name(), " 수정 ");
  await click("저장");
  await click("저장");
  expect(writes()).toHaveLength(1);
  expect(writes()[0].url).toContain(encodeURIComponent(second.key));
  expect(writes()[0].body).toMatchObject({ action: "rename", title: "수정", project: "p", workspace: "w" });
  await act(async () => { reply.resolve(new Response("busy", { status: 409 })); });
  expect(name().value).toBe(" 수정 ");
  answer = () => ({});
  await click("저장");
  await settled();
  expect(document.querySelector("[role=dialog]")).toBeNull();
  expect(document.activeElement).toBe(more("overview", second));
});

it.each(["list", "overview"] as const)("gives the focus back to where the menu was opened (%s)", async (place) => {
  await render(<Screen />);
  await choose(place, second, "이름 변경");
  await escape();
  expect(document.activeElement).toBe(more(place, second));

  (document.activeElement as HTMLElement).blur();
  await choose(place, second, "세션 영구 삭제", "right click");
  await escape();
  expect(document.activeElement).toBe(opener(place, second));
});

it("goes to the nearest row when the one it was opened from is not drawn any more", async () => {
  await render(<Screen />);
  await choose("list", first, "이름 변경");
  await act(async () => { useUI.getState().setSidebarQuery("셋째"); });
  await escape();
  expect(document.activeElement).toBe(opener("list", third));
});

it("requires the exact title before a permanent deletion, and leaves the focus at the next session", async () => {
  await render(<Screen />);
  await click(at("list", second).querySelector<HTMLElement>("[aria-expanded]")!);
  await choose("list", second, "세션 영구 삭제");
  const name = get<HTMLInputElement>("[role=dialog] input");
  await input(name, first.title);
  expect(button("영구 삭제").disabled).toBe(true);
  // A name given meanwhile does not change what is to be typed.
  await act(async () => { useAppStore.getState().upsertSession({ ...second, title: "새 이름" }); });
  await input(name, second.title);
  await click("영구 삭제");
  await settled();
  expect(writes()).toHaveLength(1);
  expect(writes()[0].body).toMatchObject({ action: "delete", title: second.title, workspace: "w" });
  // The deleted session and its sub-agent are still listed: the Daemon has not said so yet.
  expect(at("list", child)).toBeTruthy();
  expect(document.activeElement).toBe(opener("list", third));
});

it("keeps the focus at a session that could not be deleted", async () => {
  answer = () => new Response("busy", { status: 409 });
  await render(<Screen />);
  await choose("list", third, "세션 영구 삭제");
  await input(get<HTMLInputElement>("[role=dialog] input"), third.title);
  await click("영구 삭제");
  await settled();
  expect(document.activeElement).toBe(more("list", third));
});
