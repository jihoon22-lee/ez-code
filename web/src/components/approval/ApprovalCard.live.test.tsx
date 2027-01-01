// @vitest-environment happy-dom
import { act } from "react";
import { beforeEach, expect, it, vi } from "vitest";
import { componentFixture, input, key, pending, project, session, type Call } from "../../../tests/component-fixture";
import { registerLocaleCatalog } from "../../lib/i18n";
import { enMessages } from "../../lib/i18n/en";
import { ALWAYS_CONFIRM_DELAY_MS } from "../../lib/permission-hotkeys";
import type { AttentionItem } from "../../lib/types";
import { useAppStore } from "../../store/app-store";
import { useToasts } from "../../store/toast-store";
import { useUI } from "../../store/ui-store";
import { Input } from "../../ui/primitives";
import { AttentionCard } from "../AttentionCard";

const docs = { id: "docs", name: "문서 포털" };
const library = { id: "lib", name: "공통 라이브러리" };
const uses: AttentionItem = {
  kind: "permission", id: "per/1", version: "one", session: session.key, native: session.native,
  project: session.project, workspace: session.workspace, provider: session.provider, epoch: "ep",
  title: "shell", status: "pending", since: 0, resources: ["cat /work/docs/api.md"], fields: [],
  boundary: "project", boundaryTargets: [docs], decisions: ["access", "once", "session", "project", "reject"],
};
const unknown: AttentionItem = {
  ...uses, id: "per/2", resources: ['rm -rf "$OUT"'], boundaryTargets: undefined, boundaryUnknown: true, boundaryExpression: "$OUT",
  boundaryReason: "이전 화면에 보이는 문장", decisions: ["unknown", "once", "reject"],
};

let answer: (r: Call) => unknown;
const reload = vi.fn(async () => {});
const { get, button, click, writes, render } = componentFixture((r) => answer(r));
beforeEach(() => {
  answer = () => ({});
  reload.mockClear();
  useAppStore.setState({ refreshAttention: reload });
  vi.useFakeTimers();
});
const show = (item: AttentionItem, hotkeyEnabled = false) => render(<AttentionCard item={item} hotkeyEnabled={hotkeyEnabled} />);
const settle = () => act(async () => { vi.advanceTimersByTime(ALWAYS_CONFIRM_DELAY_MS + 10); });
const card = () => get("[data-approval-card]");
const labels = () => Array.from(card().querySelectorAll("button:not([data-open-session])"), (b) => b.textContent);
/** With the shortcuts on, a button also shows its key. */
const answerButton = (label: string) =>
  Array.from(card().querySelectorAll("button")).find((b) => b.firstChild?.textContent === label)!;
const answers = () => writes().map((r) => r.body);

it("names every project that is not allowed yet and says what remembering them means", async () => {
  await show({ ...uses, boundaryTargets: [docs, library] });
  expect(card().getAttribute("aria-labelledby")).toBe(get("[data-approval-card] .font-semibold").id);
  expect(card().textContent).toContain("‘문서 포털’, ‘공통 라이브러리’ 프로젝트를 쓰려고 합니다");
  expect(card().textContent).toContain("cat /work/docs/api.md");
  expect(card().textContent).toContain(
    `기억하면 ${project.name}의 모든 세션이 문서 포털, 공통 라이브러리의 파일을 읽고 쓰고 그 안에서 명령을 실행할 수 있습니다.`);
  // The answers of an older page, for one session or one path, are not offered.
  expect(labels()).toEqual(["허용하고 기억", "이번만 허용", "거절"]);
});

it("says that a project which goes on without asking does so in the ones it may use too", async () => {
  useAppStore.setState({ projects: [{ ...project, auto: true }] });
  await show(uses);
  expect(card().textContent).toContain("명령을 실행할 수 있습니다. ‘묻지 않고 진행’을 켠 프로젝트라 ‘문서 포털’에서도 묻지 않습니다.");
  await show({ ...uses, decisions: ["once", "reject"] });
  expect(card().textContent).not.toContain("묻지 않고 진행");
  // Here more than the question about another project goes away.
  await show(unknown);
  expect(card().textContent).toContain(`앞으로 묻지 않으면 ${project.name}의 모든 세션이 이런 요청을 묻지 않고 실행합니다.`);
  expect(labels()).toEqual(["앞으로 묻지 않기", "이번만 허용", "거절"]);
  await show({ ...unknown, title: "mcp_tool", boundaryExpression: undefined });
  expect(card().textContent).toContain("이 요청이 어느 폴더를 쓰는지 미리 알 수 없습니다");
});

it("remembers with one press, says so and leads to where it is taken back", async () => {
  await show(uses);
  await settle();
  await click("허용하고 기억");
  expect(writes()[0]).toMatchObject({ url: `/api/sessions/${session.key}/attention/permission/per%2F1`, body: { action: "access", epoch: "ep", version: "one" } });
  expect(reload).toHaveBeenCalledOnce();
  const said = useToasts.getState().items.at(-1)!;
  expect(said).toMatchObject({ kind: "success", title: "‘문서 포털’ 프로젝트를 쓰도록 허용했습니다" });
  said.action!.run();
  expect(useUI.getState()).toMatchObject({ mainView: "project", projectShown: { id: project.id, part: "access" } });
});

it("asks about a command whose folder nobody can tell, in its own words", async () => {
  await show(unknown);
  expect(card().textContent).toContain("이 명령이 어느 폴더를 쓰는지 미리 알 수 없습니다");
  expect(card().textContent).toContain('rm -rf "$OUT"');
  expect(card().textContent).toContain("$OUT 때문에 다른 프로젝트일 수도 있습니다.");
  expect(card().textContent).not.toContain("이전 화면에 보이는 문장");
  expect(labels()).toEqual(["앞으로 묻지 않기", "이번만 허용", "거절"]);
  await settle();
  await click("앞으로 묻지 않기");
  expect(answers()).toEqual([{ action: "unknown", epoch: "ep", version: "one" }]);
  expect(useToasts.getState().items.at(-1)?.title).toBe("앞으로 이런 명령은 묻지 않습니다");
});

it("does not call a folder a command, and offers to remember only what the Daemon can keep", async () => {
  await show({ ...unknown, title: "external_directory", resources: ["*"], boundaryExpression: undefined, decisions: ["once", "reject"] });
  expect(card().textContent).toContain("이 요청이 어느 폴더를 쓰는지 미리 알 수 없습니다");
  expect(card().textContent).toContain("다른 프로젝트일 수도 있습니다.");
  expect(card().textContent).not.toContain("앞으로 묻지 않으면");
  expect(labels()).toEqual(["이번만 허용", "거절"]);
});

it.each([
  ["y", uses, "once"], ["A", uses, "access"], ["n", uses, "reject"],
  ["Y", unknown, "once"], ["a", unknown, "unknown"], ["N", unknown, "reject"],
] as const)("answers with %s once the card has stood for a moment", async (pressed, item, action) => {
  await show(item, true);
  expect((await key(document.body, pressed)).defaultPrevented).toBe(true);
  expect(writes()).toEqual([]);
  await settle();
  await key(document.body, pressed, { repeat: true });
  await key(document.body, "s");
  expect(writes()).toEqual([]);
  await key(document.body, pressed);
  expect(answers().map((b) => b.action)).toEqual([action]);
});

it("takes a click that would be remembered only when the card has stood for a moment", async () => {
  await show(uses);
  const remember = button("허용하고 기억");
  expect(remember.getAttribute("aria-disabled")).toBe("true");
  await click(remember);
  expect(writes()).toEqual([]);
  await settle();
  expect(remember.hasAttribute("aria-disabled")).toBe(false);
  // The same request now names another project: that is a new question.
  await show({ ...uses, version: "two", boundaryTargets: [library] });
  await click(remember);
  expect(writes()).toEqual([]);
  await click("이번만 허용");
  expect(answers()).toEqual([{ action: "once", epoch: "ep", version: "two" }]);
});

it("waits again when the shortcuts come to a card after the one above it was answered", async () => {
  await show(uses);
  await settle();
  await show(uses, true);
  await key(document.body, "a");
  expect(writes()).toEqual([]);
  await settle();
  await key(document.body, "a");
  expect(answers().map((b) => b.action)).toEqual(["access"]);
});

it("leaves keys alone that are typed, or pressed in a dialog or a menu over the card", async () => {
  await render(<>
    <AttentionCard item={uses} hotkeyEnabled />
    <Input />
    <div role="dialog"><button type="button">안쪽</button></div>
    <div role="menu"><div role="menuitem" tabIndex={0} /></div>
  </>);
  await settle();
  await input(get<HTMLInputElement>("input"), "a");
  for (const place of ["input", "[role=dialog] button", "[role=menuitem]"]) {
    expect((await key(get(place), "a")).defaultPrevented).toBe(false);
  }
  expect(writes()).toEqual([]);
  // The inbox is a dialog too, and the card stands in it.
  await render(<div role="dialog"><button type="button">안쪽</button><AttentionCard item={uses} hotkeyEnabled /></div>);
  await settle();
  await key(get("[role=dialog] button"), "a");
  expect(answers().map((b) => b.action)).toEqual(["access"]);
});

it("sends one answer at a time and none while another window answers", async () => {
  const reply = pending<unknown>();
  answer = () => reply.promise;
  await show(uses, true);
  await settle();
  await click(answerButton("이번만 허용"));
  await click(answerButton("거절"));
  await key(document.body, "n");
  expect(answers().map((b) => b.action)).toEqual(["once"]);
  await act(async () => { reply.resolve({}); });
  await show({ ...uses, status: "sending" }, true);
  await settle();
  expect(card().textContent).toContain("답을 보내는 중");
  expect(answerButton("이번만 허용").disabled).toBe(true);
  await key(document.body, "y");
  expect(answers()).toHaveLength(1);
});

it("tells a permission that was not kept from an answer that did not arrive", async () => {
  answer = () => new Response("이번 요청만 허용했습니다.", { status: 409, headers: { "Ez-Error": "access-unsaved" } });
  await show(uses);
  await settle();
  await click("허용하고 기억");
  expect(useToasts.getState().items.at(-1)).toMatchObject({ kind: "error", title: "허락을 기억하지 못했습니다", detail: "이번 요청만 허용했습니다." });
  answer = () => new Response("요청이 만료되었습니다.", { status: 409 });
  await click("허용하고 기억");
  expect(useToasts.getState().items.at(-1)).toMatchObject({ kind: "error", title: "응답 전송 실패", detail: "요청이 만료되었습니다." });
  expect(reload).toHaveBeenCalledTimes(2);
});

it("says why it cannot be remembered or allowed", async () => {
  await show({ ...uses, unsure: true, decisions: ["once", "reject"] });
  expect(card().textContent).toContain("다른 세션의 요청일 수 있습니다");
  expect(card().textContent).not.toContain("기억하면");
  expect(button("이번만 허용").className).toContain("bg-accent");
  useAppStore.setState({ sessionsByKey: { [session.key]: { ...session, readOnlyReview: true } } });
  await show({ ...uses, decisions: ["once", "reject"] });
  expect(card().textContent).toContain("읽기 전용 리뷰에서 한 허락은 기억하지 않습니다.");
  await show({ ...uses, decisions: ["reject"] });
  expect(card().textContent).toContain("거절만 할 수 있습니다");
  expect(labels()).toEqual(["거절"]);
  expect(button("거절").className).not.toContain("bg-accent");
});

it("names the projects in a folder that a request opens, whether it is known what it uses or not", async () => {
  const boundaryInside = [{ id: "store", name: "창고" }, library];
  await show({ ...uses, boundaryInside });
  expect(card().textContent).toContain("이 폴더 안에 ‘창고’, ‘공통 라이브러리’ 프로젝트도 있습니다.");
  await show({ ...unknown, boundaryInside, boundaryExpression: undefined });
  expect(card().textContent).toContain("다른 프로젝트까지 쓰는지 미리 알 수 없습니다");
  expect(card().textContent).toContain("이 폴더 안에 ‘창고’, ‘공통 라이브러리’ 프로젝트도 있습니다.");
  expect(card().textContent).not.toContain("다른 프로젝트일 수도 있습니다");
});

it.each([
  // Its own words: a command, a file, a folder of nobody knows what, a tool without a name here.
  [{ title: "shell", resources: ["cat a.md"] }, "명령 실행", ["cat a.md"]],
  [{ title: "edit", resources: ["../docs/a.md"] }, "파일 수정", ["../docs/a.md"]],
  [{ title: "external_directory", resources: ["/work/docs/*"] }, "다른 폴더 사용", ["/work/docs/*"]],
  [{ title: "deploy", resources: ["/work/docs"] }, "deploy", ["/work/docs"]],
  // What it is about to do is more exact than the folder and the parts of a command.
  [{ title: "external_directory", resources: ["/work/docs/*"], called: { tool: "read", input: "/work/docs/a.md" } }, "파일 읽기", ["/work/docs/a.md"]],
  [{ title: "external_directory", resources: ["/work/docs/*"], called: { tool: "write", input: "link/a.md" } }, "파일 수정", ["link/a.md", "/work/docs/*"]],
  [{ title: "external_directory", resources: ["/work/*"], called: { tool: "grep", input: "/work" } }, "파일 읽기", ["/work"]],
  [{ title: "external_directory", resources: ["/work/docs/*"], called: { tool: "shell", input: "make", dir: "/work/docs" } }, "명령 실행", ["make", "시작하는 폴더: /work/docs"]],
  // A command can mention what it is asked about without a word of what that is.
  [{ title: "external_directory", resources: ["/work/docs/*"], called: { tool: "shell", input: "echo /work/docs/*" } }, "명령 실행", ["echo /work/docs/*", "/work/docs/*"]],
  [{ title: "파일 읽기", prompt: "이유: /etc/passwd 는 읽지 않습니다\n경로: /work/docs/a.md", resources: ["/etc/passwd", "/work/docs/a.md"] }, "파일 읽기", ["이유: /etc/passwd 는 읽지 않습니다\n경로: /work/docs/a.md", "/etc/passwd"]],
  [{ title: "shell", resources: ["cat a.md", "rm b.md"], called: { tool: "shell", input: "cd /work/docs && cat a.md" } }, "명령 실행", ["cd /work/docs && cat a.md", "rm b.md"]],
] as const)("says what is about to happen: %j", async (request, action, lines) => {
  await show({ ...uses, ...request, resources: [...request.resources] });
  expect(card().querySelector(".tabular-nums")!.textContent).toContain(action);
  expect(Array.from(card().querySelectorAll(".font-mono > div"), (line) => line.textContent)).toEqual(lines);
});

it("tells of a part that nobody can place next to the project that is certain", async () => {
  await show({ ...uses, boundaryUnknown: true, boundaryExpression: "$OUT" });
  expect(card().textContent).toContain("‘문서 포털’ 프로젝트를 쓰려고 합니다");
  expect(card().textContent).toContain("어느 폴더인지 미리 알 수 없는 부분도 있습니다: $OUT");
  expect(labels()).toEqual(["허용하고 기억", "이번만 허용", "거절"]);
});

it("shows what the CLI wrote once, with the paths it leaves out, and the lifetime it gives", async () => {
  await show({ ...uses, prompt: "명령: cat /work/docs/api.md\n이유: 형식 확인", resources: ["cat /work/docs/api.md", "/work/docs/b.md"], onceScope: "turn" });
  const text = card().textContent!;
  expect(text.split("cat /work/docs/api.md")).toHaveLength(2);
  expect(text).toContain("/work/docs/b.md");
  expect(labels()[1]).toBe("이번 실행 동안 허용");
});

it("still confirms what a CLI remembers by itself when it offers nothing else", async () => {
  await show({ ...uses, decisions: ["always", "reject"], saveScope: "provider", saveResources: ["CLI의 ‘Always’"] });
  expect(card().textContent).toContain("‘문서 포털’ 프로젝트를 쓰려고 합니다");
  await click("CLI 규칙으로 허용…");
  expect(card().textContent).toContain("CLI의 ‘Always’");
  await settle();
  await click("CLI 규칙으로 허용");
  expect(answers().map((b) => b.action)).toEqual(["always"]);
});

it("names the project and the session outside of the conversation, and opens it", async () => {
  const open = vi.fn();
  await render(<AttentionCard item={uses} onOpenSession={open} />);
  expect(card().textContent).toContain(`${project.name} · ${session.title}`);
  await click(get("[data-open-session]"));
  expect(open).toHaveBeenCalledOnce();
  await render(<AttentionCard item={uses} inline onOpenSession={open} />);
  expect(card().textContent).not.toContain(session.title);
  expect(document.querySelector("[data-open-session]")).toBeNull();
});

it("reads in English too", async () => {
  registerLocaleCatalog("en", enMessages);
  useUI.setState({ locale: "en" });
  await show(uses);
  expect(card().textContent).toContain("This needs the project “문서 포털”");
  expect(labels()).toEqual(["Allow and remember", "Allow once", "Deny"]);
  await show(unknown);
  expect(card().textContent).toContain("Because of $OUT it may be another project.");
  expect(labels()).toEqual(["Don’t ask again", "Allow once", "Deny"]);
});
