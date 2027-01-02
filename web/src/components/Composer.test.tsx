// @vitest-environment happy-dom
import { act } from "react";
import { beforeEach, expect, it, vi } from "vitest";
import { choose, closeMenu, componentFixture, input, key, openMenu, pending, provider, session, type Call } from "../../tests/component-fixture";
import { flowOf, forgetFlows, runOf } from "../../tests/flow-fixture";
import { streamBus, useAppStore } from "../store/app-store";
import { adoptDraftParts } from "../store/draft-references";
import { readMemory, readingAttachments, writeMemory } from "../store/composer-memory";
import { projectCommands } from "../store/flow";
import { getPendingPrompts, hasUnsentTransfers } from "../store/pending-prompts";
import { progressArrived } from "../store/progress";
import { selectSessionStores } from "../store/session-storage";
import { unsettledAdds } from "../store/unsettled-queue";
import { deleteSession } from "../store/session-actions";
import { useToasts } from "../store/toast-store";
import { useUI } from "../store/ui-store";
import { Composer } from "./Composer";

const accepted = { status: "accepted", messageID: "msg_saved" };
const queueItem = {
  id: "first", text: "첫 요청", state: "waiting", revision: 4, generation: "gen", epoch: "ep",
  session: session.key, project: session.project, workspace: session.workspace,
};
let queue: (typeof queueItem & { reason?: string })[] = [];
let respond: (req: Call) => unknown;
const { get, writes, calls, render, click, button } = componentFixture((req) => {
  const override = respond(req);
  if (override !== undefined) return override;
  if (req.url.endsWith("/native-choices")) return {
    command: [{ id: "lint", name: "검사" }], skill: [{ id: "format", name: "포맷" }],
    agent: [{ id: "plan", name: "계획" }],
  };
  if (req.url.endsWith("/queue")) {
    if (req.body.action === "remove") queue = queue.filter((q) => q.id !== req.body.id);
    if (req.body.action === "resume") queue[0].epoch = "ep";
    if (req.body.action === "up" || req.body.action === "down") queue.reverse();
    return { items: queue };
  }
  if (req.url.includes("/prompt-receipts/")) return { status: "abandoned" };
  if (req.url.endsWith("/prompt")) return accepted;
  if (req.method !== "GET") return new Response(null, { status: 204 });
});
const field = () => get<HTMLTextAreaElement>("textarea");
const type = (text: string) => input(field(), text);
const press = (name: string, init?: KeyboardEventInit) => key(field(), name, init);
const notices = () => useToasts.getState().items.map((t) => t.title).join(" ");
/** The button says how the message reaches an agent that works. */
const sends = () => get<HTMLButtonElement>('button[aria-label^="메시지 보내기"]');
const send = () => click(sends());
const way = () => get('button[aria-label^="보내는 방식"]');
const add = () => button("메시지에 추가");
const show = (status = "idle") => render(<Composer session={{ ...session, status }} provider={provider} />);
async function attach(...files: File[]) {
  const picker = get<HTMLInputElement>("input[type=file]");
  Object.defineProperty(picker, "files", { value: files, configurable: true });
  await act(async () => {
    picker.dispatchEvent(new Event("change", { bubbles: true }));
    // The last accepted file may finish reading after the first preview.
    await vi.waitFor(() => expect(readMemory(session.key).attachments.at(-1)?.name).toBe(files.at(-1)?.name));
  });
}
beforeEach(() => {
  queue = [];
  respond = () => undefined;
  useUI.setState({ runningSendMode: "queue" });
});

it("keeps the cursor, quotes and composition safe and submits a confirmed command with its indentation", async () => {
  const sending = vi.fn();
  const sent = vi.fn();
  await render(<Composer session={session} provider={provider} onSending={sending} onSent={sent} transcriptUserIds={() => ["msg_prior"]} />);
  expect(sends().disabled).toBe(true);
  await type("메모");
  await act(async () => useUI.getState().insertQuote(session.key, "@src/main.ts"));
  expect(field().value).toBe("메모\n@src/main.ts");
  await press("Enter", { isComposing: true });
  await press("Enter", { shiftKey: true });
  expect(writes()).toHaveLength(0);
  await type("/");
  await press("ArrowDown");
  expect(get('[aria-selected="true"]').textContent).toContain("format");
  await press("ArrowUp");
  await press("Tab");
  expect(field().value).toBe("/lint ");
  await type("/lint check\n  nested");
  await press("Enter");
  expect(sending).toHaveBeenCalledOnce();
  expect(sent).toHaveBeenCalledOnce();
  expect(writes()).toMatchObject([{ body: {
    text: "check\n  nested", project: "p", workspace: "w", epoch: "ep", generation: "gen",
    native: { references: [{ kind: "command", value: "lint", workspace: "w" }], typed: true },
  } }]);
  expect(getPendingPrompts(session.key).pending).toMatchObject([{
    baselineUserIds: ["msg_prior"], command: true, state: "accepted",
  }]);
  expect(field().value).toBe("");
});

it("says which command the user wrote, and not so of one that an agent's card brings", async () => {
  const references = [{ kind: "command", value: "lint", workspace: "w" }];
  const last = () => writes().at(-1)!.body;
  const card = (mode: "send" | "prefill", text: string) => act(async () => useUI.getState().triggerInlineAction(session.key, mode, text));
  await show();
  // Written and refused: it comes back into the input, where another argument is written.
  respond = ({ url }) => url.endsWith("/prompt") ? new Response("다시 시도하세요.", { status: 400 }) : undefined;
  await type("/lint src");
  await send();
  expect(last()).toMatchObject({ text: "src", native: { references, typed: true } });
  expect(field().value).toBe("/lint src");
  respond = () => undefined;
  await type("/lint tests");
  await send();
  expect(last()).toMatchObject({ text: "tests", native: { references, typed: true } });

  // A card's button sends by itself, whatever the user wrote before.
  await card("send", "/lint once");
  expect(last().text).toBe("once");
  expect(last().native).toEqual({ references });
  // Another one fills the input, and the user presses send.
  await card("prefill", "/lint all");
  expect(field().value).toBe("/lint all");
  await type("/lint all of it");
  await send();
  expect(last().text).toBe("all of it");
  expect(last().native).toEqual({ references });
  // One that is added to what the user wrote does not change whose the command is.
  await type("/lint");
  await card("prefill", "/lint more");
  await send();
  expect(last()).toMatchObject({ text: "/lint more", native: { references, typed: true } });

  // Picked from the list, or brought by a text the user keeps.
  await type("/");
  await press("Enter");
  await send();
  expect(last()).toMatchObject({ text: "/lint", native: { references, typed: true } });
  respond = ({ url }) => url === "/api/snippets" ? [{ id: "s", shortcut: "전체", title: "모두 검사", body: "/lint everything", revision: 1, updated: 1 }] : undefined;
  await type("/전");
  await press("Enter");
  expect(field().value).toBe("/lint everything");
  await send();
  expect(last()).toMatchObject({ text: "everything", native: { references, typed: true } });
  // No command of this folder: a text like any other.
  const files = [{ kind: "file" as const, value: "src/main.ts" }];
  await act(async () => writeMemory(session.key, { references: files }));
  await type("/other thing");
  await send();
  expect(last().native).toEqual({ references: [{ ...files[0], workspace: "w" }] });
  // Without an agent to take it, the card's message waits in the input.
  await render(<Composer session={session} provider={{ ...provider, lifecycle: "stopped" }} />);
  await type("/lint mine");
  await card("send", "/lint theirs");
  expect(field().value).toBe("/lint theirs");
  await show();
  await send();
  expect(last().text).toBe("theirs");
  expect(last().native).toEqual({ references });
  expect(writes().filter((call) => call.url.endsWith("/prompt"))).toHaveLength(9);
});

it("uses extension fallback and the workspace result, deduplicates references and discards old file suggestions", async () => {
  respond = ({ url }) => {
    if (url.endsWith("/native-choices")) return new Response(null, { status: 404 });
    if (url.endsWith("/extensions")) return { commands: [{ name: "check" }], skills: [{ name: "tidy" }], agents: [{ name: "help" }] };
    if (url.includes("/files?")) return { entries: [{ path: "src", kind: "directory" }, { path: "README.md", kind: "file" }] };
    if (url.includes("q=read")) return { matches: [{ path: "readme.md" }] };
    if (url.includes("q=new")) return { matches: [] };
  };
  vi.useFakeTimers();
  await show();
  await type("/tid");
  await press("Enter");
  expect(field().value).toBe("@tidy ");
  await type("@tidy @h");
  await press("Enter");
  await type("@tidy @help @h");
  await press("Tab");
  expect(readMemory(session.key).references.map((r) => r.value)).toEqual(["tidy", "help"]);
  await click("참조 빼기");
  await type("@");
  await act(async () => { await vi.advanceTimersByTimeAsync(1); });
  expect(get("[role=listbox]").textContent).toContain("README.md");
  expect(get("[role=listbox]").textContent).not.toContain("@src");
  await type("@new");
  expect(document.querySelector("[role=listbox]")).toBeNull();
  await act(async () => { await vi.advanceTimersByTimeAsync(140); });
  await type("확인 @read");
  await act(async () => { await vi.advanceTimersByTimeAsync(140); });
  expect(calls.some((r) => r.url === "/api/workspaces/w/search?mode=name&q=read&limit=12")).toBe(true);
  await press("Enter");
  expect(field().value).toBe("확인 @readme.md ");
  await send();
  expect(writes()[0].body.native).toEqual({ references: [
    { kind: "file", value: "readme.md", workspace: "w" },
  ] });
});

it("retains attachments through refusal, prevents sending to an incompatible model and retries once", async () => {
  useAppStore.setState({ features: ["agent-dispatch-v1"] });
  const pi = { ...provider, protocol: "pi-rpc", agentFiles: { "mock/one": { image: true, audio: false } } };
  await render(<Composer session={session} provider={pi} />);
  await type("문서 확인");
  await attach(new File(["123"], "skip.pdf"), new File(["abc"], "notes.md"), new File(["def"], "plot.png", { type: "image/png" }));
  expect(notices()).toContain("첨부할 수 없는");
  expect(get("img").getAttribute("alt")).toBe("plot.png");
  await render(<Composer session={{ ...session, model: "mock/two" }} provider={pi} />);
  await send();
  expect(notices()).toContain("첨부 형식");
  expect(writes()).toHaveLength(0);
  await render(<Composer session={session} provider={pi} />);
  respond = ({ url }) => url.endsWith("/prompt") ? new Response("거절", { status: 409 }) : undefined;
  await send();
  expect(field().value).toBe("문서 확인");
  expect(readMemory(session.key).restored?.draft).toBe("문서 확인");
  respond = () => undefined;
  await send();
  const posts = writes().filter((r) => r.url.endsWith("/prompt"));
  expect(posts).toHaveLength(2);
  expect(posts[1].body.attachments).toEqual([
    { name: "notes.md", data: "YWJj", mime: "text/markdown" },
    { name: "plot.png", data: "ZGVm", mime: "image/png" },
  ]);
  expect(field().value).toBe("");
  expect(readMemory(session.key).attachments).toEqual([]);
  expect(getPendingPrompts(session.key).pending).toHaveLength(1);
});

it("protects a new draft when the previous POST fails later", async () => {
  const rejected = pending<Response>();
  respond = ({ url }) => url.endsWith("/prompt") ? rejected.promise : undefined;
  await show();
  await type("first");
  await send();
  await type("second");
  await act(async () => rejected.resolve(new Response(null, { status: 400 })));
  expect(field().value).toBe("second");
  expect(getPendingPrompts(session.key).pending[0].text).toBe("first");
  expect(notices()).toContain("전송 실패");
});

it("sends what was entered while the message before was on its way, once that one is through", async () => {
  const first = pending<object>();
  respond = ({ url }) => url.endsWith("/prompt") ? first.promise : undefined;
  await show();
  await type("first");
  await press("Enter");
  // The run shows before the POST is answered.
  await show("running");
  await type("second");
  await press("Enter");
  expect(writes()).toHaveLength(1);
  expect(field().value).toBe("second");
  await act(async () => first.resolve(accepted));
  expect(writes()).toHaveLength(2);
  expect(writes()[1]).toMatchObject({ url: "/api/sessions/fixture~ses_1/queue", body: { action: "add", text: "second" } });
  expect(field().value).toBe("");
});

it("keeps what was entered meanwhile when the message before fails, or when it was changed since", async () => {
  for (const outcome of ["refused", "changed"]) {
    const first = pending<object>();
    respond = ({ url }) => url.endsWith("/prompt") ? first.promise : undefined;
    await show();
    await type("first " + outcome);
    await press("Enter");
    const sent = writes().length;
    await type("second");
    await press("Enter");
    if (outcome === "changed") await type("second, and");
    await act(async () => first.resolve(outcome === "refused" ? new Response(null, { status: 400 }) : accepted));
    expect(writes()).toHaveLength(sent);
    expect(field().value).toBe(outcome === "changed" ? "second, and" : "second");
  }
});

it("never writes a late failed prompt or its references into the next store sharing its key", async () => {
  const rejected = pending<Response>();
  respond = ({ url }) => url.endsWith("/prompt") ? rejected.promise : undefined;
  writeMemory(session.key, { references: [{ kind: "file", value: "first.md" }] });
  await show();
  await type("첫 저장소 초안");
  await send();
  await render(null);
  selectSessionStores([{ ...provider, storageScope: "b".repeat(64) }]);
  await act(async () => rejected.resolve(new Response(null, { status: 409 })));
  expect(useUI.getState().drafts[session.key]).toBeUndefined();
  expect(readMemory(session.key).references).toEqual([]);
  expect(readMemory(session.key).restored).toBeNull();
  selectSessionStores([provider]);
  expect(useUI.getState().drafts[session.key]).toBe("첫 저장소 초안");
  expect(readMemory(session.key).references[0].value).toBe("first.md");
});

it("checks an unanswered POST against its original receipt after a round trip to a different store", async () => {
  const lost = pending<Response>();
  respond = ({ url }) => url.endsWith("/prompt") ? lost.promise : undefined;
  await show();
  await type("결과를 모르는 요청");
  await send();
  const first = writes()[0].body.requestId;
  await render(null);
  selectSessionStores([{ ...provider, storageScope: "d".repeat(64) }]);
  respond = () => new Response(null, { status: 409 });
  await act(async () => lost.resolve(new Response(null, { status: 503 })));
  const receipt = calls.find((c) => c.url.includes("/prompt-receipts/"))!;
  expect(receipt.url).toContain(first);
  expect(receipt.headers.get("X-Ez-Session-Store")).toBe("v1:");
  expect(getPendingPrompts(session.key).pending).toHaveLength(0);
  expect(useUI.getState().drafts[session.key]).toBeUndefined();

  selectSessionStores([provider]);
  expect(getPendingPrompts(session.key).pending).toMatchObject([{ requestId: first, state: "failed" }]);
  respond = ({ url }) => url.endsWith("/abandon") ? accepted : undefined;
  await show();
  expect(field().value).toBe("결과를 모르는 요청");
  await send();
  expect(writes().filter((c) => c.url.endsWith("/prompt"))).toHaveLength(1);
  expect(writes().at(-1)?.url).toContain(`/prompt-receipts/${first}/abandon`);
  expect(getPendingPrompts(session.key).pending).toMatchObject([{ requestId: first, state: "accepted" }]);
});

it("isolates a file, quote, open editor and delete confirmation even if the title also matches", async () => {
  await show();
  await attach(new File(["first"], "a.txt"));
  await render(null);
  useUI.getState().startRename(session.key);
  useUI.getState().insertQuote(session.key, "@a.txt");
  useUI.getState().setCollaborateSessionKey(session.key);
  const other = { ...provider, storageScope: "a".repeat(64) };
  selectSessionStores([other]);
  expect(useUI.getState().renamingKey).toBeFalsy();
  expect(useUI.getState().pendingQuote).toBeNull();
  expect(useUI.getState().collaborateSessionKey).toBeNull();
  expect(await deleteSession(session)).toBe(false);
  await render(<Composer session={{ ...session, storageScope: other.storageScope }} provider={other} />);
  expect(readMemory(session.key).attachments).toEqual([]);
  expect(field().value).toBe("");
  await attach(new File(["second"], "b.txt"));
  await render(null);
  selectSessionStores([provider]);
  await show();
  expect(readMemory(session.key).attachments.map((a) => a.name)).toEqual(["a.txt"]);
  await click("a.txt 첨부 삭제");
  expect(readMemory(session.key).attachments).toEqual([]);
  expect(writes()).toHaveLength(0);
});

it.each(["add", "remove", "lost"])("routes a late queue %s only to its original store", async (op) => {
  const done = pending<Response>();
  if (op === "remove") queue = [{ ...queueItem }];
  respond = ({ url, method }) => url.endsWith("/queue") && method === "POST" ? done.promise : undefined;
  await show("running");
  await type("기존 기록");
  if (op === "remove") await click("대기열 항목 편집");
  else await send();
  const post = writes()[0];
  expect(post.headers.get("X-Ez-Session-Store")).toBe("v1:");
  await render(null);
  selectSessionStores([{ ...provider, storageScope: "c".repeat(64) }]);
  useUI.getState().setDraft(session.key, "다른 저장소");
  respond = () => new Response(null, { status: 503 });
  await act(async () => done.resolve(new Response(null, { status: op === "remove" ? 204 : op === "add" ? 409 : 503 })));
  expect(useUI.getState().drafts[session.key]).toBe("다른 저장소");
  expect(unsettledAdds.list(session.key)).toEqual([]);
  selectSessionStores([provider]);
  if (op === "lost") {
    expect(useUI.getState().drafts[session.key]).toBeUndefined();
    expect(unsettledAdds.list(session.key)).toMatchObject([{ text: "기존 기록", id: post.body.id }]);
  } else {
    expect(useUI.getState().drafts[session.key]).toBe(op === "remove" ? "기존 기록\n첫 요청" : "기존 기록");
  }
});

it("requires manual resume after restart, sends the right revision and takes an edited item only after removal", async () => {
  queue = [{ ...queueItem, epoch: "old" }, { ...queueItem, id: "second", text: "둘째 요청" }];
  await show("running");
  expect(get("[data-queue-held]").textContent).toContain("둘째 요청");
  expect(writes()).toHaveLength(0);
  await click("다시 보내기");
  await click("대기열 아래로 이동");
  await click("대기열 위로 이동");
  await type("기존 초안");
  await click("대기열 항목 편집");
  expect(field().value).toContain("기존 초안");
  expect(field().value).toContain("첫 요청");
  await click("대기열 항목 삭제");
  expect(document.querySelector("[data-queue-phase]")).toBeNull();
  expect(writes().map(({ body }) => [body.id, body.action, body.revision, body.epoch])).toEqual([
    ["first", "resume", 4, "ep"], ["first", "down", 4, "ep"], ["first", "up", 4, "ep"],
    ["first", "remove", 4, "ep"], ["second", "remove", 4, "ep"],
  ]);
});

it("queues plain text, blocks unsupported queue data and sends steer only on a deliberate choice", async () => {
  await show("running");
  expect(sends().textContent).toBe("대기");
  expect(field().placeholder).toBe("이어서 지시하세요. 지금 하는 일이 끝나면 전달합니다.");
  await type("후속 요청");
  await send();
  expect(writes()[0].body).toMatchObject({ action: "add", text: "후속 요청" });
  await type("지금 확인");
  await act(async () => writeMemory(session.key, { references: [{ kind: "session", value: "other" }] }));
  await send();
  expect(writes()).toHaveLength(1);
  await click("참조 빼기");
  await attach(new File(["hello"], "summary.txt"));
  await send();
  expect(notices()).toContain("텍스트만 지원");
  expect(writes()).toHaveLength(1);
  await choose(way(), "지금 전달");
  expect(sends().textContent).toBe("지금 전달");
  expect(field().placeholder).toBe("지금 하는 일에 바로 전달합니다.");
  await send();
  expect(writes()[1].body).toMatchObject({ text: "지금 확인", native: { delivery: "steer" } });
  await click("중단");
  expect(writes()[2]).toMatchObject({ url: "/api/sessions/fixture~ses_1/interrupt", body: { epoch: "ep", generation: "gen" } });
});

it("offers what a / offers from the menu as well, and takes that / out again on Escape", async () => {
  const offer = () => choose(add(), "스니펫과 명령");
  const typed = () => useUI.getState().drafts[session.key] ?? "";
  await show();
  await offer();
  expect(typed()).toBe("/");
  expect(get("[role=listbox]").textContent).toContain("/lint");
  expect(document.activeElement).toBe(field());
  await press("Escape");
  expect(typed()).toBe("");
  expect(document.querySelector("[role=listbox]")).toBeNull();

  // Behind a word it needs a space to be one, which goes with it.
  await type("메모");
  await offer();
  expect(typed()).toBe("메모 /");
  await press("Escape");
  expect(typed()).toBe("메모");
  await offer();
  await press("Enter");
  expect(typed()).toBe("메모 /lint ");

  // What the user went on with is theirs.
  await type("다시");
  await offer();
  await type("다시 /f");
  await press("Escape");
  expect(typed()).toBe("다시 /f");
  await type("/");
  await press("Escape");
  expect(typed()).toBe("/");
});

it("opens the file picker and the references from the menu", async () => {
  useAppStore.setState({ features: ["project-scope-v1"] });
  await render(<Composer session={session} provider={{ ...provider, capabilities: { ...provider.capabilities, manageSessions: true } }} />);
  const opened = vi.spyOn(get<HTMLInputElement>("input[type=file]"), "click").mockImplementation(() => {});
  await choose(add(), "파일 첨부");
  expect(opened).toHaveBeenCalledOnce();
  await choose(add(), "다른 작업 경로");
  expect(get("[role=dialog]").textContent).toContain("작업 경로");
});

it("says what a message waits for while the Worktree is prepared", async () => {
  respond = ({ url }) => {
    if (url.endsWith("/projects/p/commands")) return { version: "1", commands: [{ id: "c", kind: "prepare", name: "준비", script: "make deps", minutes: 5 }] };
    if (url.endsWith("/workspaces/w/flow")) return flowOf({ worktree: { id: "w", source: "app", status: "ready" }, prepare: runOf("running", { kind: "prepare", name: "준비" }) });
  };
  forgetFlows();
  useUI.setState({ runningSendMode: "steer" });
  await show("running");
  await act(async () => { await projectCommands.reload("p"); });
  await act(async () => { await vi.waitFor(() => expect(sends().textContent).toBe("대기")); });
  const [, steer] = await openMenu(way());
  expect(steer.textContent).toBe("지금 전달Worktree를 준비하는 동안에는 대기열에 넣습니다.");
  expect(steer.hasAttribute("data-disabled")).toBe(true);
  // What was read stays with the page: the next test has no such command.
  await render(null);
  respond = () => ({ version: "", commands: [] });
  await projectCommands.reload("p");
});

it("sends nothing while the trust question of the repository is open", async () => {
  const project = { ...useAppStore.getState().projects[0], configTrusted: false };
  useAppStore.setState({ projects: [project], features: ["project-trust-v1"] });
  await show();
  await type("시작");
  expect(get('[data-project-trust="notice"]').textContent).toContain("신뢰");
  expect(sends().disabled).toBe(true);
  await press("Enter");
  expect(writes()).toEqual([]);
});

it("does not offer non-review commands or attachment input while reviewing or offline", async () => {
  const entries = async () => {
    const found = (await openMenu(add())).map((el) => [el.textContent, el.hasAttribute("data-disabled")]);
    await closeMenu();
    return found;
  };
  await render(<Composer session={session} />);
  expect(field().disabled).toBe(true);
  expect(await entries()).toEqual([["파일 첨부Provider가 오프라인입니다.", true], ["스니펫과 명령Provider가 오프라인입니다./", true]]);
  await render(<Composer session={{ ...session, readOnlyReview: true }} provider={provider} />);
  expect(await entries()).toEqual([["파일 첨부읽기 전용 리뷰에서는 파일을 첨부할 수 없습니다.", true]]);
  expect(button("모드: build").disabled).toBe(true);
  await type("/lint review");
  await send();
  expect(writes()[0].body).toMatchObject({ text: "/lint review" });
  expect(writes()[0].body.native).toBeUndefined();
  expect(calls.some(({ url }) => url.endsWith("/native-choices"))).toBe(false);
});

it("reads the queue when it opens and when the Daemon says that it changed, and otherwise never", async () => {
  vi.useFakeTimers();
  let queueChanged = (_session: string) => {};
  vi.spyOn(streamBus, "onQueue").mockImplementation((fn) => {
    queueChanged = fn;
    return () => {};
  });
  await show("running");
  const reads = () => calls.filter((c) => c.method === "GET" && c.url.endsWith("/queue")).length;
  expect(reads()).toBe(1);
  await act(async () => { await vi.advanceTimersByTimeAsync(60_000); });
  expect(reads()).toBe(1);
  queue = [queueItem];
  await act(async () => { queueChanged("fixture~ses_2"); queueChanged(session.key); });
  expect(reads()).toBe(2);
  expect(document.body.textContent).toContain("대기 중인 후속 요청 (1)");
});

it("queues a prompt that is refused until the Worktree is prepared, and says so, also where a run would be steered", async () => {
  useUI.setState({ runningSendMode: "steer" });
  respond = ({ url }) => url.endsWith("/prompt") ? new Response("준비 중", { status: 409, headers: { "Ez-Error": "workspace-preparing" } }) : undefined;
  await show();
  await type("로그인 고치기");
  await send();
  expect(writes().map(({ url }) => url.split("/").at(-1))).toEqual(["prompt", "queue"]);
  expect(writes().at(-1)!.body).toMatchObject({ action: "add", text: "로그인 고치기" });
  expect(field().value).toBe("");
  expect(getPendingPrompts(session.key).pending).toHaveLength(0);
  expect(useToasts.getState().items).toMatchObject([{ kind: "info", detail: "Worktree 준비가 끝난 뒤에 보냅니다." }]);

  // A queue holds text only: what is attached stays with the user.
  await type("이 화면처럼");
  await attach(new File(["hello"], "summary.txt"));
  await send();
  expect(notices()).toContain("첨부 파일은 준비가 끝난 뒤 보내세요");
  expect(field().value).toBe("이 화면처럼");
  expect(readMemory(session.key).attachments).toHaveLength(1);
});

it("reads why the prompts wait again when the preparation of the Worktree goes on", async () => {
  const heard: Parameters<typeof streamBus.onCommandRun>[0][] = [];
  vi.spyOn(streamBus, "onCommandRun").mockImplementation((fn) => (heard.push(fn), () => {}));
  queue = [{ ...queueItem, reason: "prepare" }];
  await show();
  expect(get("[data-queue-phase]").textContent).toContain("준비 명령이 끝나면 보냅니다");
  queue = [{ ...queueItem, reason: "prepare-failed" }];
  const run = { id: "r", project: "p", workspace: "w", command: "c", kind: "prepare", name: "준비", state: "failed", created: 1 } as const;
  await act(async () => { for (const fn of heard) fn(run); });
  expect(get("[data-queue-phase]").textContent).toContain("건너뛰면 보냅니다");
});

it("queues behind the agents of a run that is over, and can stop them", async () => {
  const agents = { state: "working", started: 10, signal: 10, phase: "agents", agents: { working: 1, done: 0, failed: 0 } } as const;
  await show("completed");
  expect(sends().textContent).toBe("보내기");
  await act(async () => progressArrived(session.key, agents));
  expect(sends().textContent).toBe("대기");
  await type("다 되면 요약해 줘");
  await send();
  expect(writes()[0]).toMatchObject({ url: "/api/sessions/fixture~ses_1/queue", body: { action: "add", text: "다 되면 요약해 줘" } });
  // There is no run to steer, so this starts one.
  await choose(way(), "지금 전달");
  await type("지금 요약해 줘");
  await send();
  expect(writes()[1]).toMatchObject({ url: "/api/sessions/fixture~ses_1/prompt", body: { text: "지금 요약해 줘" } });
  expect(JSON.stringify(writes()[1].body)).not.toContain("steer");
  await click("중단");
  expect(writes()[2].url).toBe("/api/sessions/fixture~ses_1/interrupt");
  await act(async () => progressArrived(session.key, { state: "idle", ended: 20 }));
  expect(field().placeholder).toContain("메시지 입력");
  expect(Array.from(document.querySelectorAll("button"), (b) => b.textContent)).not.toContain("중단");
});

it("only queues for a CLI that takes nothing during a run, and hides the choices it does not offer", async () => {
  useUI.setState({ runningSendMode: "steer" });
  const steering = "이 CLI는 실행 중에 지시를 더 받지 않습니다. 대기열에 추가하세요.";
  const cli = { ...provider, capabilities: { ...provider.capabilities, steering: false, modelSelection: false, modeSelection: false, reasons: { steering } } };
  const running = { ...session, status: "running" as const, model: "gemini/default" };
  await render(<Composer session={running} provider={cli} />);
  expect(sends().textContent).toBe("대기");
  expect((await openMenu(way())).map((el) => [el.textContent, el.hasAttribute("data-disabled")])).toEqual([
    ["대기지금 하는 일이 끝나면 전달합니다.", false], [`지금 전달${steering}`, true],
  ]);
  await closeMenu();
  expect(get("[data-model]").textContent).toBe("Local");
  expect(document.body.textContent).not.toContain("gemini");
  await type("다음에 할 일");
  await send();
  expect(writes()[0].body).toMatchObject({ action: "add", text: "다음에 할 일" });
});

it("asks about another Project's file above the composer and sends that message alone with the answer", async () => {
  vi.useFakeTimers();
  useAppStore.setState({ features: ["project-scope-v1"] });
  const file = { kind: "file" as const, value: "first.md", workspace: "other" };
  writeMemory(session.key, { references: [file] });
  let answered = false;
  respond = ({ url, body }) => {
    if (url.endsWith("/prompt")) {
      answered = Boolean((body.native as { consent?: string }).consent);
      return answered ? accepted : new Response("확인", { status: 409, headers: { "Ez-Error": "project-boundary", "Ez-Approval": "bt_first" } });
    }
    const asked = { ...file, id: "bt_first", status: "pending", target: "docs", targetName: "자료실", session: session.key };
    if (url.endsWith("/boundary")) return { transfers: answered ? [] : [asked], settled: {} };
    if (url.endsWith("/boundary/bt_first")) return asked;
  };
  await show();
  await type("검토할 내용");
  await send();
  expect(getPendingPrompts(session.key)).toMatchObject({ pending: [], waiting: [{ id: "bt_first" }] });
  expect(hasUnsentTransfers()).toBe(true);
  expect(notices()).toBe("");
  expect(get("[data-transfer-prompt]").textContent).toContain("검토할 내용");
  expect(document.querySelectorAll('[data-transfer-prompt],[data-boundary="transfer"]')).toHaveLength(1);
  const posts = () => writes().filter((r) => r.url.endsWith("/prompt"));
  // What is written meanwhile is another message.
  await type("두 번째 초안");
  await act(async () => { await vi.advanceTimersByTimeAsync(400); });
  await click("허용하고 보내기");
  expect(posts()).toHaveLength(2);
  expect(posts()[1].body).toMatchObject({ requestId: posts()[0].body.requestId, text: "검토할 내용",
    native: { references: [file], grants: ["bt_first"], consent: "remember" } });
  expect(posts()[1].body.clearDraft).toBeUndefined();
  expect(field().value).toBe("두 번째 초안");
  expect(getPendingPrompts(session.key)).toMatchObject({ pending: [{ state: "accepted" }], waiting: [] });
  expect(document.querySelector("[data-transfer-prompt]")).toBeNull();
  expect(hasUnsentTransfers()).toBe(false);
});

it("puts a message back with all it takes along, next to what was written since", async () => {
  useAppStore.setState({ features: ["project-scope-v1"] });
  const refs = ["a", "b", "c"].map((value) => ({ kind: "file" as const, value, workspace: "other" }));
  await show();
  await act(async () => writeMemory(session.key, { references: refs }));
  await attach(new File(["hello"], "summary.txt"));
  respond = ({ url, method }) => {
    if (url.endsWith("/prompt")) return new Response("확인", { status: 409, headers: { "Ez-Error": "project-boundary", "Ez-Approval": "bt_set" } });
    if (url.endsWith("/boundary/bt_set")) return method === "POST" ? { status: "rejected" }
      : { id: "bt_set", status: "pending", items: refs.map((ref) => ({ ...ref, target: "docs", targetName: "자료실" })), session: session.key };
  };
  await type("세 파일");
  await send();
  expect(readMemory(session.key)).toMatchObject({ references: [], attachments: [] });
  expect(get("[data-transfer-prompt]").querySelectorAll("li")).toHaveLength(3);
  // One of them is attached to the next message already.
  await type("그사이 쓴 글");
  await act(async () => writeMemory(session.key, { references: [refs[1], { ...refs[0], value: "d" }] }));
  await click("취소");
  expect(writes().at(-1)).toMatchObject({ url: expect.stringContaining("/boundary/bt_set"), body: { action: "reject" } });
  expect(field().value).toBe("그사이 쓴 글\n세 파일");
  const memory = readMemory(session.key);
  expect(memory.references.map((ref) => ref.value)).toEqual(["b", "d", "a", "c"]);
  expect(memory.attachments).toMatchObject([{ name: "summary.txt", mime: "text/plain" }]);
  expect(getPendingPrompts(session.key).waiting ?? []).toEqual([]);
  // The next message asks for itself.
  respond = () => undefined;
  await send();
  expect(writes().at(-1)!.body).toMatchObject({ text: "그사이 쓴 글\n세 파일" });
  expect(writes().at(-1)!.body.native).toEqual({ references: memory.references });
});

it("queues an inline file only once and drops its reference when the token is deleted", async () => {
  vi.useFakeTimers();
  respond = ({ url }) => url.includes("q=read") ? { matches: [{ path: "readme.md" }] } : undefined;
  await show("running");
  const select = async () => {
    await type("확인 @read");
    await act(async () => { await vi.advanceTimersByTimeAsync(150); });
    await press("Enter");
    expect(readMemory(session.key).references).toEqual([{ kind: "file", value: "readme.md", inline: true }]);
  };
  await select();
  await send();
  expect(writes()[0].body).toMatchObject({ action: "add", text: "확인 @readme.md" });
  await select();
  await type("전체 교체");
  expect(readMemory(session.key).references).toEqual([]);
  await act(async () => writeMemory(session.key, { references: [{ kind: "file", value: "readme.md" }] }));
  await type("다른 내용");
  await send();
  expect(writes()[1].body.text).toBe("@readme.md 다른 내용");
});

it.each([false, true])("blocks a recovered draft until explicit exclusion or reselection (reselect %s)", async (reselect) => {
  useUI.getState().setDraft(session.key, "문서를 비교해 주세요.");
  adoptDraftParts(session.key, true);
  await show();
  expect(sends().disabled).toBe(true);
  await press("Enter");
  expect(writes()).toHaveLength(0);
  expect(field().value).toBe("문서를 비교해 주세요.");
  if (reselect) {
    await attach(new File(["hello"], "summary.txt"));
    expect(sends().disabled).toBe(true);
    await click("지금 선택한 항목으로 계속");
  } else {
    await click("누락된 항목 제외");
  }
  expect(sends().disabled).toBe(false);
  await send();
  expect(writes()).toHaveLength(1);
  expect(JSON.stringify(writes()[0].body).includes("summary.txt")).toBe(reselect);
});

it.each(["unavailable", "allowed", "preparing"])("only offers steering for references when available (%s)", async (mode) => {
  const selected = { ...provider, capabilities: { ...provider.capabilities, steering: mode !== "unavailable" } };
  if (mode === "preparing") queue = [{ ...queueItem, reason: "prepare" }];
  await render(<Composer session={{ ...session, status: "running" }} provider={selected} />);
  await type("설명");
  await act(async () => writeMemory(session.key, { references: [{ kind: "session", value: "elsewhere" }] }));
  await send();
  expect(notices().includes("지금 전달")).toBe(mode === "allowed");
  if (mode === "preparing") expect(notices()).toContain("Worktree 준비");
  expect(field().value).toBe("설명");
  expect(readMemory(session.key).references).toHaveLength(1);
  expect(writes()).toHaveLength(0);
});

const limits = () => get("[data-composer-limits]").textContent;
const mixed = "한A🚀".repeat(32768);

it("counts the UTF-8 wire body after a resolved slash command and never clips the draft", async () => {
  await show();
  await type("/lint " + mixed + "!");
  expect(limits()).toContain("262,145 / 262,144바이트 · 1바이트 초과");
  expect(sends().disabled).toBe(true);
  await press("Enter");
  expect(field().value).toBe("/lint " + mixed + "!");
  expect(writes()).toHaveLength(0);
  await type("/lint " + mixed);
  expect(sends().disabled).toBe(false);
  await send();
  expect(writes()[0].body.text).toBe(mixed);
  expect(writes()[0].body.native).toMatchObject({ references: [{ kind: "command" }] });
});

it("uses the queue's byte limit including any local reference prefix", async () => {
  writeMemory(session.key, { references: [{ kind: "file", value: "a" }] });
  await show("running");
  await type("x".repeat(47998));
  expect(limits()).toContain("대기열 UTF-8 48,001 / 48,000");
  await press("Enter");
  expect(writes()).toHaveLength(0);
  await type("x".repeat(47997));
  expect(limits()).toContain("0바이트 남음");
  await send();
  expect(writes()[0].body.text).toBe("@a " + "x".repeat(47997));
});

it("reserves a command slot, prevents the ninth autocomplete and explains references without text", async () => {
  const refs = Array.from({ length: 8 }, (_, i) => ({ kind: i % 2 ? "file" as const : "session" as const, value: "f" + i, workspace: "other" }));
  writeMemory(session.key, { references: refs });
  await show();
  expect(limits()).toContain("참조만 보낼 수 없습니다");
  expect(sends().disabled).toBe(true);
  await type("검토 @pla");
  await press("Enter");
  expect(notices()).toContain("최대 8개");
  expect(readMemory(session.key).references).toEqual(refs);
  await type("검토");
  expect(limits()).not.toContain("참조만");
  expect(sends().disabled).toBe(false);
  await type("");
  expect(limits()).toContain("참조만");
  await type("/lint 검토");
  expect(limits()).toContain("9/8개 (명령 포함) · 1개 초과");
  await press("Enter");
  expect(writes()).toHaveLength(0);
  await click("참조 빼기");
  expect(limits()).toContain("8/8개 (명령 포함)");
  await send();
  expect(writes()[0].body.native).toMatchObject({ references: [...refs.slice(1), { kind: "command", value: "lint" }] });
});

async function addVia(method: "select" | "paste" | "drop", ...files: File[]) {
  const event = new Event(method === "select" ? "change" : method, { bubbles: true, cancelable: true });
  const target = method === "select" ? get("input[type=file]") : field();
  if (method === "select") Object.defineProperty(target, "files", { value: files, configurable: true });
  else if (method === "drop") Object.defineProperty(event, "dataTransfer", { value: { files } });
  else Object.defineProperty(event, "clipboardData", {
    value: { getData: () => "", items: files.map((f) => ({ kind: "file", getAsFile: () => f })) },
  });
  await act(async () => {
    target.dispatchEvent(event);
    await vi.waitFor(() => expect(readingAttachments(session.key, "")).toBe(false));
  });
}

it.each(["select", "paste", "drop"] as const)("checks decoded totals for %s and only skips rejected or identical files", async (method) => {
  const data = "eHh4".repeat(3495252) + "eHg="; // 10 MiB minus two bytes
  writeMemory(session.key, { attachments: [{ id: "file", name: "large.txt", data, mime: "text/plain" }] });
  await show();
  const file = (name: string, value = "x") => new File([value], name + ".txt", { type: "text/plain" });
  await addVia(method, file("a"));
  expect(limits()).toContain("1바이트 남음");
  await addVia(method, file("a"), file("b"));
  expect(notices()).toContain("이미 첨부");
  expect(limits()).toContain("10,485,760바이트 / 10 MiB · 0바이트 남음");
  expect(sends().disabled).toBe(false);
  await addVia(method, file("c"));
  expect(useToasts.getState().items.at(-1)).toMatchObject({ title: "c.txt", detail: expect.stringContaining("1바이트 초과") });
  expect(readMemory(session.key).attachments).toHaveLength(3);
  await click("a.txt 첨부 삭제");
  await addVia(method, file("c"));
  expect(readMemory(session.key).attachments.map((a) => a.name)).toEqual(["large.txt", "b.txt", "c.txt"]);
  expect(limits()).toContain("0바이트 남음");
});

it("tells a screen reader which offered row is chosen, and keeps that row in sight", async () => {
  const many = Array.from({ length: 12 }, (_, i) => ({ id: `run-${i}`, name: `명령 ${i}` }));
  respond = ({ url }) => url.endsWith("/native-choices") ? { command: many, skill: [], agent: [] } : undefined;
  const list = () => document.querySelector<HTMLElement>("[role=listbox]");
  const chosen = () => document.getElementById(field().getAttribute("aria-activedescendant") ?? "");
  await show();
  expect(field().getAttribute("aria-autocomplete")).toBe("list");
  expect(field().hasAttribute("aria-controls")).toBe(false);
  expect(chosen()).toBeNull();
  await type("/");
  expect(field().getAttribute("aria-controls")).toBe(list()!.id);
  expect(list()!.getAttribute("aria-label")).toBe("스니펫과 명령");
  // Rows and nothing else, none of them a stop of the Tab key: the field keeps the focus.
  expect([...list()!.children].map((row) => row.getAttribute("role"))).toEqual(many.map(() => "option"));
  expect(list()!.querySelector("button, [tabindex]")).toBeNull();
  expect(chosen()!.textContent).toContain("/run-0");
  expect(chosen()!.getAttribute("aria-selected")).toBe("true");

  // Rows of 30 in a list that shows 100.
  Object.defineProperty(list()!, "clientHeight", { value: 100 });
  for (const [i, row] of [...list()!.children].entries()) Object.defineProperties(row, { offsetTop: { value: i * 30 }, offsetHeight: { value: 30 } });
  for (let i = 0; i < 4; i++) await press("ArrowDown");
  expect(chosen()!.textContent).toContain("/run-4");
  expect(list()!.scrollTop).toBe(50);
  await press("ArrowUp");
  expect(list()!.scrollTop).toBe(50);
  for (let i = 0; i < 3; i++) await press("ArrowUp");
  expect(list()!.scrollTop).toBe(0);
  await press("ArrowUp");
  expect(chosen()!.textContent).toContain("/run-11");
  expect(list()!.scrollTop).toBe(260);

  // Nor does a press of the mouse take the focus out of the field.
  const pressed = new MouseEvent("mousedown", { bubbles: true, cancelable: true });
  act(() => void list()!.children[2].dispatchEvent(pressed));
  expect(pressed.defaultPrevented).toBe(true);
  // A press by a screen reader is a click without a mouse.
  await click(list()!.children[2] as HTMLElement);
  expect(field().value).toBe("/run-2 ");
  expect(list()).toBeNull();
  expect(field().hasAttribute("aria-activedescendant")).toBe(false);
});

it("chooses the last row that is left when a snippet is deleted on another device meanwhile", async () => {
  let snippets = ["하나", "둘", "셋"].map((shortcut) => ({ id: shortcut, shortcut, title: shortcut, body: `${shortcut}을 봐 줘`, revision: 1, updated: 1 }));
  respond = ({ url }) => url === "/api/snippets" ? snippets : url.endsWith("/native-choices") ? { command: [], skill: [], agent: [] } : undefined;
  const changed = vi.spyOn(streamBus, "onSnippets");
  await show();
  await type("/");
  await press("ArrowUp");
  const chosen = () => document.getElementById(field().getAttribute("aria-activedescendant") ?? "")?.textContent;
  expect(chosen()).toContain("/셋");
  snippets = snippets.slice(0, 2);
  await act(async () => changed.mock.lastCall![0]());
  expect(chosen()).toContain("/둘");
  await press("Enter");
  expect(field().value).toBe("둘을 봐 줘");
});

it("lets Shift+Tab go back to the snippets, and puts the list away when the focus leaves it", async () => {
  const list = () => document.querySelector("[role=listbox]");
  const manage = () => [...document.querySelectorAll("button")].find((b) => b.textContent!.startsWith("프롬프트 스니펫 관리"));
  const focus = (el: HTMLElement) => act(async () => el.focus());
  useUI.setState({ snippetsOpen: false });
  await show();
  await focus(field());
  await type("/");
  expect((await press("Tab", { shiftKey: true })).defaultPrevented).toBe(false);
  expect(field().value).toBe("/");
  await focus(manage()!);
  expect(list()).not.toBeNull();
  await key(manage()!, "Escape");
  expect(list()).toBeNull();
  expect(manage()).toBeUndefined();
  expect(document.activeElement).toBe(field());

  await type("/l");
  await focus(add());
  expect(list()).toBeNull();
  await focus(field());
  await type("/li");
  await focus(manage()!);
  await focus(add());
  expect(list()).toBeNull();

  // Without a row that fits, the button is still there, and the dialog finds the field to go back to.
  await focus(field());
  await type("/없는명령");
  expect(list()).toBeNull();
  expect(field().hasAttribute("aria-controls")).toBe(false);
  await focus(manage()!);
  await click(manage()!);
  expect(useUI.getState().snippetsOpen).toBe(true);
  expect(document.activeElement).toBe(field());
  expect(manage()).toBeUndefined();
  useUI.setState({ snippetsOpen: false });
});
