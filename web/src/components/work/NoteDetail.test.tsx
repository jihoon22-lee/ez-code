// @vitest-environment happy-dom
import { act } from "react";
import { beforeEach, expect, it, vi } from "vitest";
import { componentFixture, input, key, pending } from "../../../tests/component-fixture";
import { newSessionDraftKey } from "../../lib/new-session-draft";
import type { Note } from "../../lib/work";
import { useAppStore } from "../../store/app-store";
import { useUI } from "../../store/ui-store";
import { reloadWork } from "../../store/work";
import { draftKey, keepWorkDraft, workDraft } from "../../store/work-drafts";
import { NoteDetail } from "./NoteDetail";

const NOTE = draftKey("note", "n1");
const NEW = draftKey("note", "");
const note = (over: Partial<Note> = {}): Note => ({
  id: "n1", title: "규칙", body: "첫 글", author: "user", editor: "user", revision: 1, created: 1, updated: 1, links: [],
  history: [{ id: 1, at: 1, actor: "user", kind: "created" }], ...over,
});

/** What the Daemon has; `null` once it is deleted. */
let kept: Note | null;
let hold: Promise<void> | undefined;
let refused = "";

const { get, writes, render, click: press } = componentFixture(async ({ url, method, body }) => {
  if (url.startsWith("/api/work")) return { projects: [{ project: "p", tasks: [], notes: kept ? [kept] : [], closed: 0 }] };
  if (!url.includes("/notes")) return undefined;
  if (method === "POST") {
    if (refused) return new Response(refused, { status: 503 });
    await hold;
    kept = note({ id: "n2", title: String(body.title || "첫 줄"), body: String(body.body) });
    return kept;
  }
  if (!kept) return new Response("메모를 찾을 수 없습니다.", { status: 404 });
  if (method === "PATCH") {
    if (refused) return new Response(refused, { status: 400 });
    if (body.revision !== kept.revision) return Response.json({}, { status: 409, headers: { "Ez-Error": "task-changed" } });
    const { revision: _, ...change } = body;
    kept = { ...kept, ...change, revision: kept.revision + 1, updated: kept.updated + 1 };
  }
  return kept;
});

/** By its words: the title of 저장 is its key. */
const button = (text: string) => Array.from(document.querySelectorAll("button")).find((b) => (b.getAttribute("aria-label") ?? b.textContent) === text)!;
const click = (text: string) => press(button(text));
const field = (label: string) => get<HTMLTextAreaElement>(`textarea[aria-label="${label}"]`);
const show = (id: string) => {
  useUI.setState({ workItem: { kind: "note", project: "p", id } });
  return render(<Shown />);
};
/** As the screen shows it: the item that is open now. */
function Shown() {
  const item = useUI((s) => s.workItem);
  return (
    item && (
      <aside tabIndex={-1}>
        <NoteDetail project={item.project} id={item.id} onClose={() => useUI.getState().showWorkItem(null)} />
      </aside>
    )
  );
}
/** Another change, made without this page, that the page is told of. */
const elsewhere = (change: Partial<Note> | null) =>
  act(async () => {
    kept = change && { ...kept!, ...change, revision: kept!.revision + 1, updated: kept!.updated + 1 };
    reloadWork();
  });

beforeEach(async () => {
  kept = note();
  hold = undefined;
  refused = "";
  keepWorkDraft(NOTE, null);
  keepWorkDraft(NEW, null);
  keepWorkDraft(draftKey("note", "n2"), null);
  useAppStore.setState({ authState: "authenticated" });
  await act(async () => reloadWork());
});

it("keeps what is typed when it is closed, says so when it comes back, and gives back what was thrown away", async () => {
  await show("n1");
  await click("쓰기");
  await input(field("메모 내용"), "첫 글과 더");
  await act(async () => useUI.getState().showWorkItem(null));
  await show("n1");
  expect(field("메모 내용").value).toBe("첫 글과 더");
  expect(document.body.textContent).toContain("지난번에 저장하지 않은 글입니다");
  await click("버리기");
  expect(field("메모 내용").value).toBe("첫 글");
  await click("되돌리기");
  expect(field("메모 내용").value).toBe("첫 글과 더");
  await click("저장");
  expect(kept?.body).toBe("첫 글과 더");
  expect(workDraft(NOTE)).toBeUndefined();
});

it("shows both texts when the same one was changed elsewhere, and writes over none unseen", async () => {
  await show("n1");
  await click("쓰기");
  await input(field("메모 내용"), "내 글");
  await elsewhere({ body: "첫 글\n\n에이전트가 덧붙임" });
  expect(get('[aria-label="바뀐 글"]').textContent).toContain("에이전트가 덧붙임");
  expect(field("메모 내용").value).toBe("내 글");
  expect(button("저장").disabled).toBe(true);
  await key(field("메모 내용"), "s", { code: "KeyS", ctrlKey: true });
  expect(writes()).toHaveLength(0);

  await click("바뀐 글 쓰기");
  expect(field("메모 내용").value).toBe("첫 글\n\n에이전트가 덧붙임");
  await click("되돌리기");
  await click("내 글로 저장");
  expect(kept).toMatchObject({ body: "내 글", revision: 3 });
  expect(document.querySelector('[role="alert"]')).toBeNull();
});

it("finds the change also when it learns of it only from the refusal", async () => {
  await show("n1");
  await click("쓰기");
  await input(field("메모 내용"), "내 글");
  kept = { ...kept!, body: "남의 글", revision: 2, updated: 2 };
  await click("저장");
  expect(kept.body).toBe("남의 글");
  expect(get('[aria-label="바뀐 글"]').textContent).toContain("남의 글");
  await click("내 글로 저장");
  expect(kept.body).toBe("내 글");
});

it("saves on the new note when another part of it changed", async () => {
  await show("n1");
  await input(field("메모 제목"), "새 규칙");
  kept = { ...kept!, body: "남의 글", pinned: true, revision: 2, updated: 2 };
  await click("저장");
  expect(kept).toMatchObject({ title: "새 규칙", body: "남의 글", pinned: true, revision: 3 });
});

it("pins while the user writes and leaves the text alone", async () => {
  await show("n1");
  await click("쓰기");
  await input(field("메모 내용"), "내 글");
  await click("고정");
  expect(kept).toMatchObject({ pinned: true, body: "첫 글" });
  expect(document.querySelector('[role="alert"]')).toBeNull();
  await click("저장");
  expect(kept).toMatchObject({ pinned: true, body: "내 글" });
});

it("starts a session with what the note says on screen, or with its name alone when it goes along by itself", async () => {
  const text = async () => {
    await act(async () => useUI.getState().setDraft(newSessionDraftKey("p"), ""));
    await click("이 메모로 세션 시작");
    const { mainView, draftProjectId, drafts } = useUI.getState();
    expect([mainView, draftProjectId]).toEqual(["draft", "p"]);
    return drafts[newSessionDraftKey("p")];
  };
  await show("n1");
  expect(await text()).toBe("규칙\n\n첫 글");
  await elsewhere({ pinned: true });
  expect(await text()).toBe("고정 메모 ‘규칙’에 적은 일을 시작해 주세요.");
  // The Daemon sends along what is saved, and not what is typed here.
  await click("쓰기");
  await input(field("메모 내용"), "새 글");
  expect(await text()).toBe("규칙\n\n새 글");
  expect(writes()).toEqual([]);
  await show("");
  expect(button("이 메모로 세션 시작")).toBeUndefined();
});

it("goes on in the same field when a new note is saved, with what was typed meanwhile", async () => {
  await show("");
  expect(document.activeElement).toBe(field("메모 제목"));
  const text = field("메모 내용");
  await input(text, "# 첫 줄");
  const answer = pending<void>();
  hold = answer.promise;
  // The file that is open in the tools listens on the window.
  const file = vi.fn();
  window.addEventListener("keydown", file);
  const event = await key(text, "ㄴ", { code: "KeyS", ctrlKey: true });
  window.removeEventListener("keydown", file);
  expect(event.defaultPrevented).toBe(true);
  expect(file).not.toHaveBeenCalled();
  await input(text, "# 첫 줄\n더");
  await act(async () => answer.resolve());
  expect(useUI.getState().workItem?.id).toBe("n2");
  expect(field("메모 내용")).toBe(text);
  expect(text.value).toBe("# 첫 줄\n더");
  expect(workDraft(NEW)).toBeUndefined();
  hold = undefined;
  await click("저장");
  expect(writes().map((w) => w.method)).toEqual(["POST", "PATCH"]);
  expect(kept?.body).toBe("# 첫 줄\n더");
});

it("saves with the key also when no field has the focus", async () => {
  keepWorkDraft(NOTE, { base: 1, fields: { body: "내 글", bodyWas: "첫 글" } });
  await show("n1");
  await key(get("aside"), "s", { code: "KeyS", ctrlKey: true });
  expect(kept?.body).toBe("내 글");
});

it("does not open a new note again that was closed before it was saved", async () => {
  await show("");
  await input(field("메모 내용"), "글");
  const answer = pending<void>();
  hold = answer.promise;
  await click("저장");
  await act(async () => useUI.getState().showWorkItem(null));
  await act(async () => answer.resolve());
  expect(useUI.getState().workItem).toBeNull();
  expect(workDraft(NEW)).toBeUndefined();
});

it("offers to keep the text of a note that was deleted meanwhile", async () => {
  await show("n1");
  await click("쓰기");
  await input(field("메모 내용"), "내 글");
  await elsewhere(null);
  expect(field("메모 내용").value).toBe("내 글");
  await click("새 메모로 저장");
  expect(writes().at(-1)).toMatchObject({ method: "POST", body: { title: "규칙", body: "내 글" } });
  expect(useUI.getState().workItem?.id).toBe("n2");
  expect(workDraft(NOTE)).toBeUndefined();
});

it("stays with the note that was opened while the text of a deleted one was saved", async () => {
  await show("n1");
  await click("쓰기");
  await input(field("메모 내용"), "내 글");
  await elsewhere(null);
  const answer = pending<void>();
  hold = answer.promise;
  await click("새 메모로 저장");
  await act(async () => useUI.getState().showWorkItem({ kind: "note", project: "p", id: "n3" }));
  await act(async () => answer.resolve());
  expect(kept).toMatchObject({ id: "n2", body: "내 글" });
  expect(useUI.getState().workItem?.id).toBe("n3");
});

it("keeps the text and says why when the save is refused", async () => {
  await show("n1");
  await input(field("메모 제목"), "");
  refused = "제목을 적어야 합니다.";
  await click("저장");
  expect(get('[role="alert"]').textContent).toContain("제목을 적어야 합니다.");
  expect(workDraft(NOTE)?.fields.title).toBe("");
  expect(button("저장").disabled).toBe(false);
});

it("reuses the request when saving a new note whose first answer was lost", async () => {
  await show("");
  await input(field("메모 내용"), "남은 일");
  refused = "저장 결과를 확인할 수 없습니다.";
  await click("저장");
  const id = writes()[0].body.requestId;
  expect(id).toMatch(/^[a-f0-9]{32}$/);
  expect(workDraft(NEW)?.creation?.id).toBe(id);
  refused = "";
  await click("저장");
  expect(writes()[1].body.requestId).toBe(id);
  expect(workDraft(NEW)).toBeUndefined();
});
