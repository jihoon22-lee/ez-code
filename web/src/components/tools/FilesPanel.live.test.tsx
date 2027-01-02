// @vitest-environment happy-dom
import { EditorView } from "@codemirror/view";
import { act } from "react";
import { beforeEach, expect, it, vi } from "vitest";
import { choose as chooseFrom, componentFixture, input, key, pending, session, type Call } from "../../../tests/component-fixture";
import { streamBus, type WorkspaceChangedEvent } from "../../store/app-store";
import { editorBuffers } from "../../store/editor-buffers";
import { useToasts } from "../../store/toast-store";
import { useUI } from "../../store/ui-store";
import { FilesPanel } from "./FilesPanel";

const doc = (path: string, content = "one\ntwo\n") => ({ path, content, size: content.length, etag: "v1" });
const row = (path: string, kind = "file") => ({ name: path.split("/").pop(), path, kind });
let respond: (r: Call) => unknown;
const { button, get, calls, render, click, writes } = componentFixture((r) => {
  const result = respond(r);
  if (result !== undefined) return result;
  const { pathname, searchParams } = new URL(r.url, "http://localhost");
  const path = searchParams.get("path") || "";
  if (r.method === "PUT") return { size: String(r.body.content).length, etag: "v2" };
  if (r.method !== "GET") return {};
  if (pathname.endsWith("/tree")) {
    if (path) return { entries: [row("dir/file.txt")] };
    if (searchParams.has("cursor")) return { entries: [row("end.txt")] };
    return { entries: [row(".git", "directory"), row("dir", "directory"), row("a.txt"), row("b.txt")], nextCursor: "more&" };
  }
  if (pathname.endsWith("/file")) return doc(path);
  return {};
});
let change: (ev: WorkspaceChangedEvent) => void;
beforeEach(() => {
  respond = () => undefined;
  editorBuffers.retain(["other"]);
  vi.spyOn(HTMLElement.prototype, "clientHeight", "get").mockReturnValue(400);
  vi.spyOn(HTMLElement.prototype, "clientWidth", "get").mockReturnValue(600);
  vi.spyOn(HTMLElement.prototype, "offsetHeight", "get").mockReturnValue(34);
  vi.spyOn(streamBus, "onWorkspaceChanged").mockImplementation((fn) => {
    change = fn;
    return () => {};
  });
});
const refresh = (paths?: string[]) => act(async () => change({ paths, workspace: "w", kinds: ["files"] }));
const show = (mobile = false, active = true) => render(<FilesPanel key="w" workspaceId="w" mobile={mobile}
  active={active} quoteSessionKey={session.key} />);
const kept = () => editorBuffers.get("w");
const edit = async (view: EditorView, text: string) => act(async () => {
  view.dispatch({ changes: { from: 0, to: view.state.doc.length, insert: text } });
});
const field = () => get<HTMLInputElement>("form input");
const tab = (path: string) => [...document.querySelectorAll<HTMLElement>('[role="tab"]')].find((el) => el.title.startsWith(`${path}\n`));
const didRead = (path: string) => calls.filter((r) => r.method === "GET" && r.url.endsWith("/file?view=edit&path=" + encodeURIComponent(path)));
async function editor() {
  await vi.waitFor(() => expect(document.querySelector(".cm-content")).toBeTruthy(), { timeout: 3000 });
  return EditorView.findFromDOM(get(".cm-content"))!;
}
async function open() {
  await show();
  await click("a.txt");
  return editor();
}

it("paginates the visible tree and creates nested paths without exposing Git metadata", async () => {
  await show();
  expect(document.querySelector('[data-tree-path=".git"]')).toBeNull();
  await click("더 보기…");
  expect(calls.at(-1)?.url).toContain("cursor=more%26");
  expect(button("end.txt")).toBeTruthy();
  await click("dir");
  expect(button("file.txt")).toBeTruthy();
  await click("dir");
  expect(document.querySelector('[data-tree-path="dir/file.txt"]')).toBeNull();
  await click("새 폴더");
  expect(button("생성").disabled).toBe(true);
  await input(field(), " /dir/sub ");
  await click("생성");
  expect(writes()[0].body).toEqual({ path: "dir/sub", kind: "directory", content: "" });
  expect(calls.slice(-2).map((x) => x.url)).toEqual(["/api/workspaces/w/tree?path=dir", "/api/workspaces/w/tree?path="]);
  await click("새 파일");
  await input(field(), "dir/new.txt");
  await click("생성");
  expect(kept()?.path).toBe("dir/new.txt");
  expect(didRead("dir/new.txt")).toHaveLength(1);
});

it("keeps the selected buffer if a file creation completes after typing began", async () => {
  const reply = pending<unknown>();
  respond = ({ method }) => method === "POST" ? reply.promise : undefined;
  const view = await open();
  await click("새 파일");
  await input(field(), "created.txt");
  await click("생성");
  await edit(view, "new text");
  await act(async () => { reply.resolve({}); });
  expect(kept()).toMatchObject({ path: "a.txt", buffer: "new text" });
  expect(didRead("created.txt")).toHaveLength(0);
});

it("does not replace a newer selection when a rename or a previous read completes", async () => {
  const reply = pending<unknown>();
  const read = pending<unknown>();
  respond = ({ url, method }) => method === "POST" ? reply.promise : url.endsWith("path=a.txt") ? read.promise : undefined;
  await show();
  await click("a.txt");
  await click("a.txt 이름 변경");
  await input(field(), "/dir/after.txt");
  await click("변경");
  await click("b.txt");
  await act(async () => { read.resolve(doc("a.txt")); reply.resolve({}); });
  expect(writes()[0].body).toEqual({ from: "a.txt", to: "dir/after.txt" });
  expect(kept()?.saved?.path).toBe("b.txt");
  expect(didRead("dir/after.txt")).toHaveLength(0);
});

it("keeps the new editor and its edits when the previous file's language loads late", async () => {
  const started = pending<void>();
  const ready = pending<void>();
  vi.doMock("@codemirror/lang-go", async () => {
    started.resolve();
    await ready.promise;
    return { go: () => [] };
  });
  try {
    await show();
    await act(async () => useUI.getState().jumpToFile("w", "main.go"));
    await started.promise;
    expect(document.querySelector(".cm-content")).toBeNull();
    await click("b.txt");
    const current = await editor();
    await edit(current, "keep this edit");
    ready.resolve();
    await vi.dynamicImportSettled();
    expect(document.querySelectorAll(".cm-content")).toHaveLength(1);
    expect(await editor()).toBe(current);
    expect(current.state.doc.toString()).toBe("keep this edit");
    expect(kept()).toMatchObject({ path: "b.txt", buffer: "keep this edit" });
  } finally {
    ready.resolve();
    vi.doUnmock("@codemirror/lang-go");
  }
});

it("preserves edits on failed save and advances the ETag without discarding later typing", async () => {
  const saving = pending<unknown>();
  let count = 0;
  respond = ({ method }) => {
    if (method !== "PUT") return;
    if (++count === 1) return new Response("outside edit", { status: 409 });
    if (count === 2) return saving.promise;
  };
  const view = await open();
  await edit(view, "first");
  await click("저장*");
  expect(useToasts.getState().items.at(-1)?.title).toBe("파일 저장 실패");
  expect(kept()?.buffer).toBe("first");
  expect((await key(window, "s", { ctrlKey: true })).defaultPrevented).toBe(true);
  await key(window, "s", { metaKey: true });
  expect(writes()).toHaveLength(2);
  await edit(view, "later");
  await act(async () => { saving.resolve({ etag: "next", size: 5 }); });
  expect(kept()).toMatchObject({ buffer: "later", saved: { content: "first", etag: "next" } });
  await click("저장*");
  expect(writes()[2].body).toEqual({ path: "a.txt", content: "later", etag: "next" });
  expect(kept()?.buffer).toBeNull();
  await edit(view, "discard this");
  await click("되돌리기");
  expect(view.state.doc.toString()).toBe("later");
  expect(kept()?.buffer).toBeNull();
  expect(document.body.textContent).not.toContain("저장 안 됨");
});

it("marks a manual undo clean and prevents a stale reload from overwriting an edit", async () => {
  const view = await open();
  const result = pending<unknown>();
  respond = ({ url }) => url.endsWith("path=a.txt") ? result.promise : undefined;
  await refresh(["elsewhere/file.txt"]);
  expect(didRead("a.txt")).toHaveLength(1);
  await refresh(["a.txt"]);
  await edit(view, "my version");
  await act(async () => { result.resolve(doc("a.txt", "outside")); });
  await refresh();
  expect(didRead("a.txt")).toHaveLength(2);
  expect(view.state.doc.toString()).toBe("my version");
  await edit(view, doc("a.txt").content);
  expect(kept()?.buffer).toBeNull();
  expect(document.body.textContent).not.toContain("저장 안 됨");
});

it("discards neither the open file nor the newest refresh on out-of-order changes", async () => {
  await open();
  const first = pending<unknown>();
  respond = ({ url }) => url.endsWith("path=a.txt") ? first.promise : undefined;
  await refresh(["."]);
  respond = ({ url }) => url.endsWith("path=a.txt") ? doc("a.txt", "second") : undefined;
  await refresh();
  await act(async () => { first.resolve(new Response("", { status: 404 })); });
  expect(kept()?.saved?.content).toBe("second");
  expect((await editor()).state.doc.toString()).toBe("second");
  respond = ({ url }) => url.endsWith("path=a.txt") ? new Response("", { status: 404 }) : undefined;
  await refresh(["a.txt"]);
  expect(kept()?.path).toBe("");
  expect(useToasts.getState().items.at(-1)?.title).toContain("삭제");
});

it("follows search lines and quotes selections without reloading the edited file or losing its theme", async () => {
  respond = ({ url }) => url.includes("/search?") ? { entries: [{ path: "a.txt", text: "two", line: 2 }] } : undefined;
  await show();
  await click("내용");
  const search = get<HTMLInputElement>("input[placeholder*=검색]");
  vi.useFakeTimers();
  await input(search, "two");
  await act(async () => { await vi.advanceTimersByTimeAsync(201); });
  vi.useRealTimers();
  await click(get("[data-index] button"));
  const view = await editor();
  expect(view.state.selection.main.from).toBe(4);
  const quote = get("button[title^='선택한 코드']");
  await click(quote);
  expect(useUI.getState().pendingQuote).toMatchObject({ sessionKey: session.key, text: "@a.txt:L2 " });
  await edit(view, "a\nb\nc");
  await act(async () => {
    useUI.setState({ theme: "light" });
    useUI.getState().jumpToFile("w", "a.txt", { line: 3 });
  });
  expect(view.state.selection.main.from).toBe(4);
  expect(await editor()).toBe(view);
  expect(didRead("a.txt")).toHaveLength(1);
  view.dispatch({ selection: { anchor: 0, head: 3 } });
  await click(quote);
  expect(useUI.getState().pendingQuote?.text).toBe("@a.txt:L1-L2 ");
  await input(search, "");
  await click("파일");
  await click("a.txt 이름 변경");
  await input(field(), "next.txt");
  await click("변경");
  expect(writes()).toHaveLength(1);
  expect(kept()?.path).toBe("next.txt");
  expect(kept()?.buffer).not.toBeNull();
  expect(kept()?.saved?.path).toBe("next.txt");
});

it("keeps dirty tabs intact when opening another file and asks before closing a dirty tab or leaving mobile", async () => {
  const view = await open();
  await edit(view, "do not lose");
  await click("b.txt");
  // Multi-tab preserves a.txt's unsaved edit while opening b.txt in a second tab!
  expect(editorBuffers.getTab("w", "a.txt")?.buffer).toBe("do not lose");
  expect(kept()?.saved?.path).toBe("b.txt");
  // Closing the dirty a.txt tab asks for explicit discard confirmation.
  await click("a.txt 탭 닫기");
  expect(get("[role=dialog]").textContent).toContain("a.txt");
  await click("취소");
  expect(editorBuffers.getTab("w", "a.txt")?.buffer).toBe("do not lose");
  // Switch back to a.txt tab and test mobile close confirmation.
  await click(tab("a.txt")!);
  expect((await editor()).state.doc.toString()).toBe("do not lose");
  await show(true, false);
  expect((await key(window, "s", { ctrlKey: true })).defaultPrevented).toBe(false);
  expect(writes()).toHaveLength(0);
  await click("목록");
  await click("저장 안 하고 닫기");
  expect(kept()?.path).toBe("");
  await click("b.txt");
  expect(kept()?.saved?.path).toBe("b.txt");
});

it("opens and closes files with the keys, and never loses the focus with a closed one", async () => {
  const frame = () => act(async () => { await new Promise((done) => requestAnimationFrame(done)); });
  await open();
  await click("b.txt");
  await click("dir");
  await click("file.txt");
  const names = () => [...get('[role="tablist"]').children].map((el) => el.textContent);
  expect(names()).toEqual(["a.txt", "b.txt", "file.txt"]);
  // One stop of the Tab key; the × of each file is beside the list, for a pointer and for a screen reader on a phone.
  const stops = () => [...document.querySelectorAll<HTMLElement>('[role="tab"][tabindex="0"]')].map((el) => el.textContent);
  expect(stops()).toEqual(["file.txt"]);
  expect(button("b.txt 탭 닫기").tabIndex).toBe(-1);
  expect(get('[role="tablist"]').querySelector('[aria-label$="탭 닫기"]')).toBeNull();

  // The arrows only walk: a file is read when it is chosen.
  await act(async () => tab("dir/file.txt")!.focus());
  await key(document.activeElement!, "ArrowRight");
  expect(document.activeElement).toBe(tab("a.txt"));
  expect(kept()?.path).toBe("dir/file.txt");
  // The one that is closed had the focus, and the open one takes it.
  await key(document.activeElement!, "Delete");
  await frame();
  expect(names()).toEqual(["b.txt", "file.txt"]);
  expect(document.activeElement).toBe(tab("dir/file.txt"));

  await key(document.activeElement!, "w", { altKey: true });
  await frame();
  expect(kept()?.path).toBe("b.txt");
  expect(document.activeElement).toBe(tab("b.txt"));
  await key(document.activeElement!, "Backspace");
  await frame();
  expect(document.querySelector('[role="tablist"]')).toBeNull();
  expect(document.activeElement).toBe(get('[data-tree-path="b.txt"] button'));

  // Who has gone elsewhere in the meantime stays there.
  await click("a.txt");
  const elsewhere = get<HTMLElement>('[data-tree-path="dir"] button');
  await act(async () => {
    tab("a.txt")!.dispatchEvent(new KeyboardEvent("keydown", { key: "Delete", bubbles: true, cancelable: true }));
    elsewhere.focus();
  });
  await frame();
  expect(tab("a.txt")).toBeFalsy();
  expect(document.activeElement).toBe(elsewhere);

  // What was typed into a file is asked about first, and the question keeps the focus.
  await edit(await open(), "kept");
  await act(async () => tab("a.txt")!.focus());
  await key(document.activeElement!, "Delete");
  await frame();
  expect(get("[role=dialog]").contains(document.activeElement)).toBe(true);
  await click("취소");
  expect(editorBuffers.getTab("w", "a.txt")?.buffer).toBe("kept");
});

it("can discard a dirty tab after explicit confirmation and distinguishes read-only previews", async () => {
  respond = ({ url }) => url.endsWith("path=b.txt") ? { ...doc("b.txt"), truncated: true } : undefined;
  const view = await open();
  await edit(view, "unsaved");
  expect(get(".cm-content").hasAttribute("tabindex")).toBe(false);
  await click("b.txt");
  expect(get("[role=note]").textContent).toContain("읽기 전용");
  // Nothing to type into, but the keys can scroll it.
  await vi.waitFor(() => expect(get(".cm-content").getAttribute("tabindex")).toBe("0"));
  expect((await editor()).state.readOnly).toBe(true);
  expect((await key(window, "s", { metaKey: true })).defaultPrevented).toBe(false);
  await click("a.txt 탭 닫기");
  await click("저장 안 하고 닫기");
  expect(editorBuffers.getTab("w", "a.txt")).toBeUndefined();
  respond = ({ url }) => url.endsWith("path=a.txt") ? { path: "a.txt", size: 10, binary: true } : undefined;
  await click("a.txt");
  expect(document.body.textContent).toContain("바이너리 파일");
  expect(document.querySelector(".cm-editor")).toBeNull();
  expect(writes()).toHaveLength(0);
});

it("propagates a delayed save across a remount without forgetting the next edit", async () => {
  const result = pending<unknown>();
  respond = ({ method }) => method === "PUT" ? result.promise : undefined;
  const view = await open();
  await edit(view, "in flight");
  await click("저장*");
  await render(null);
  await show();
  const next = await editor();
  expect(next.state.doc.toString()).toBe("in flight");
  // Revalidate once after the panel was closed, preserving the dirty text and ETag.
  expect(didRead("a.txt")).toHaveLength(2);
  expect(kept()?.buffer).toBe("in flight");
  await edit(next, "further edit");
  await act(async () => { result.resolve({ etag: "updated", size: 9 }); });
  expect(kept()).toMatchObject({ buffer: "further edit", saved: { content: "in flight", etag: "updated" } });
  await click("되돌리기");
  expect(next.state.doc.toString()).toBe("in flight");
  expect(kept()?.buffer).toBeNull();
});

it("requires confirmation to delete a modified file and closes only the affected selection", async () => {
  const view = await open();
  await edit(view, "unsaved");
  await click("a.txt 삭제");
  const dialog = get("[role=dialog]");
  expect(dialog.textContent).toContain("저장하지 않은 변경도");
  expect(writes()).toHaveLength(0);
  await click(button("삭제", dialog));
  expect(writes()[0]).toMatchObject({ url: "/api/workspaces/w/file?path=a.txt", method: "DELETE" });
  expect(kept()?.path).toBe("");
  expect(document.querySelector(".cm-editor")).toBeNull();
});

const choose = (name: string, action: string) => chooseFrom(button(name + " 메뉴"), action);

it("targets the right directory when invoking actions from the row menu", async () => {
  await show();
  await choose("dir", "여기에 새 파일");
  expect(field().value).toBe("dir/");
  // The path can be written right away: the closed menu has not taken the focus back.
  expect(document.activeElement).toBe(field());
  await click("취소");
  await choose("dir", "여기에 새 폴더");
  expect(field().value).toBe("dir/");
  expect(document.activeElement).toBe(field());
  await click("취소");
  await choose("dir", "이름 변경");
  expect(field().value).toBe("dir");
  expect(document.activeElement).toBe(field());
  await click("취소");
  await choose("dir", "폴더 펼치기");
  await choose("file.txt", "대화에 인용");
  expect(useUI.getState().pendingQuote).toMatchObject({ sessionKey: session.key, text: "@dir/file.txt " });
  await choose("file.txt", "열기");
  expect(kept()?.path).toBe("dir/file.txt");
  await choose("file.txt", "이 폴더에서 터미널 열기");
  expect(useUI.getState().pendingTerminalOpen).toMatchObject({ workspaceId: "w", cwd: "dir" });
  expect(writes()).toHaveLength(0);
});

it("shows a restored undo as unsaved when a previous save later advances the baseline", async () => {
  const result = pending<unknown>();
  respond = ({ method }) => method === "PUT" ? result.promise : undefined;
  const view = await open();
  await edit(view, "sending");
  await click("저장*");
  await render(null);
  await show();
  const next = await editor();
  await click("되돌리기");
  expect(kept()?.buffer).toBeNull();
  await act(async () => { result.resolve({ etag: "new", size: 7 }); });
  expect(next.state.doc.toString()).toBe(doc("a.txt").content);
  expect(button("저장*").disabled).toBe(false);
  expect(kept()).toMatchObject({ buffer: doc("a.txt").content, saved: { content: "sending", etag: "new" } });
});

it("lists every covered edit, keeps unrelated edits and moves a dirty subtree with its original ETags", async () => {
  respond = ({ url }) => url.endsWith("/tree?path=dir") ? { entries: [row("dir/one.txt"), row("dir/two.txt")] } : undefined;
  const outside = await open();
  await edit(outside, "outside");
  await click("dir");
  for (const name of ["one", "two"]) {
    await click(name + ".txt");
    await edit(await editor(), "edit " + name);
  }
  await click("b.txt");
  await click("dir 삭제");
  const warning = get('[role="dialog"]').textContent;
  expect(warning).toContain("dir/one.txt");
  expect(warning).toContain("dir/two.txt");
  expect(warning).not.toContain("a.txt");
  await click("취소");
  await click("dir 이름 변경");
  await input(field(), "docs");
  await click("변경");
  expect(kept()?.path).toBe("b.txt");
  expect(editorBuffers.getTab("w","dir/one.txt")).toBeUndefined();
  expect(editorBuffers.getTab("w","docs/two.txt")).toMatchObject({ saved: { path: "docs/two.txt", etag: "v1" }, buffer: "edit two" });
  await click(tab("docs/one.txt")!);
  expect((await editor()).state.doc.toString()).toBe("edit one");
  await click("저장*");
  expect(writes().at(-1)?.body).toMatchObject({ path: "docs/one.txt", etag: "v1", content: "edit one" });
  expect(editorBuffers.getTab("w","a.txt")?.buffer).toBe("outside");
});

it("invalidates inactive files, re-reads clean tabs and compares a dirty tab without discarding it", async () => {
  await open();
  await click("b.txt");
  respond = ({ url }) => url.endsWith("path=a.txt") ? { ...doc("a.txt","second"), etag: "v2" } : undefined;
  await refresh(["a.txt"]);
  expect(didRead("a.txt")).toHaveLength(1);
  await click(tab("a.txt")!);
  expect((await editor()).state.doc.toString()).toBe("second");
  await edit(await editor(), "my change");
  await click("b.txt");
  respond = ({ url }) => url.endsWith("path=a.txt") ? { ...doc("a.txt","third"), etag: "v3" } : undefined;
  await refresh();
  await click(tab("a.txt")!);
  expect((await editor()).state.doc.toString()).toBe("my change");
  await click("디스크 내용 비교");
  expect(get('[role="dialog"]').textContent).toContain("third");
  expect(get('[role="dialog"]').textContent).toContain("my change");
  expect(kept()).toMatchObject({ saved: { etag: "v2" }, buffer: "my change" });
  expect(writes()).toHaveLength(0);
});

it("distinguishes an empty tree from an unavailable one and retires old delete actions", async () => {
  let fail = true;
  respond = ({ url }) => url.includes("/tree?") && fail ? new Response("offline", { status: 503 }) : undefined;
  await show();
  expect(get('[role=alert]').textContent).toContain("파일 목록을 불러오지 못했습니다.");
  expect(document.body.textContent).not.toContain("표시할 파일이 없습니다.");
  fail = false;
  await click("다시 시도");
  expect(button("a.txt 삭제")).toBeTruthy();
  fail = true;
  await refresh();
  expect(get('[role=alert]').textContent).toContain("마지막 확인");
  expect(document.querySelector('[aria-label="a.txt 삭제"]')).toBeNull();
  respond = ({ url }) => url.includes("tree?") ? { entries: [] } : undefined;
  await click("다시 시도");
  expect(document.body.textContent).toContain("표시할 파일이 없습니다.");
  expect(document.querySelector('[role=alert]')).toBeNull();
});

it("keeps a dirty unrelated tab open when deleting the selected file", async () => {
  const view = await open();
  await edit(view, "keep this");
  await click("b.txt");
  await click("b.txt 삭제");
  expect(get("[role=dialog]").textContent).not.toContain("저장하지 않은 변경도");
  await click(button("삭제", get("[role=dialog]")));
  expect(kept()?.path).toBe("a.txt");
  expect((await editor()).state.doc.toString()).toBe("keep this");
});
