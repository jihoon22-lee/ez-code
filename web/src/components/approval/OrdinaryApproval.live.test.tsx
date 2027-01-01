// @vitest-environment happy-dom
import { act } from "react";
import { beforeEach, expect, it, vi } from "vitest";
import { componentFixture, key, project, provider, session, type Call } from "../../../tests/component-fixture";
import { ALWAYS_CONFIRM_DELAY_MS } from "../../lib/permission-hotkeys";
import type { AttentionItem, Provider } from "../../lib/types";
import { useAppStore } from "../../store/app-store";
import { useToasts } from "../../store/toast-store";
import { useUI } from "../../store/ui-store";
import { AttentionCard } from "../AttentionCard";
import { AttentionModal } from "../modals/AttentionModal";

const run: AttentionItem = {
  kind: "permission", id: "per_1", version: "one", session: session.key, native: session.native,
  project: session.project, workspace: session.workspace, provider: session.provider, epoch: "ep",
  title: "shell", status: "pending", since: 0, resources: ["go test ./internal/payment/..."], saveResources: ["go test *"],
  decisions: ["once", "always", "reject"], fields: [],
};
const edit: AttentionItem = { ...run, title: "edit", resources: ["src/a.ts"], saveResources: ["*"] };
// The basic check goes by the text of a command: nobody knows whether it uses the project it names.
const overlap: AttentionItem = {
  ...run, resources: ["cat /work/api/a"], saveResources: undefined, boundary: "project", decisions: ["once", "session", "reject"],
  boundaryReason: "명령에 ‘작업 전체’ 프로젝트의 폴더 이름이 들어 있어 확인합니다.",
};

let answer: (r: Call) => unknown;
const { get, button, click, writes, render } = componentFixture((r) => answer(r));
beforeEach(() => {
  answer = () => ({});
  useAppStore.setState({ refreshAttention: async () => {} });
  vi.useFakeTimers();
});
const of = (patch: Partial<Provider>) => useAppStore.setState({ providers: [{ ...provider, ...patch }] });
const show = (item: AttentionItem, hotkeyEnabled = false) => render(<AttentionCard item={item} hotkeyEnabled={hotkeyEnabled} />);
const settle = () => act(async () => { vi.advanceTimersByTime(ALWAYS_CONFIRM_DELAY_MS + 10); });
const card = () => get("[data-approval-card]");
const labels = () => Array.from(card().querySelectorAll("button:not([data-open-session])"), (b) => b.firstChild instanceof Text ? b.firstChild.textContent : b.getAttribute("aria-label"));
const confirmation = () => document.querySelector<HTMLElement>("[data-approval-card] [role=group]");
const answers = () => writes().map((r) => r.body);
const said = () => useToasts.getState().items.at(-1)?.title;
async function menu() {
  await act(async () => { button("다른 선택", card()).dispatchEvent(new PointerEvent("pointerdown", { bubbles: true, button: 0 })); });
  return Array.from(document.querySelectorAll<HTMLElement>("[role=menuitem]"));
}

it.each([
  ["v2", run, "이 명령을 실행할까요?", ["이번만 허용", "go test 계속 허용", "거절", "다른 선택"]],
  ["v2", { ...run, saveResources: ["npm test *", "go test *"] }, "이 명령을 실행할까요?", ["이번만 허용", "npm test, go test 계속 허용", "거절", "다른 선택"]],
  // What a button cannot say is read before it is allowed.
  ["v2", { ...run, saveResources: ["docker compose exec payment-api *"] }, "이 명령을 실행할까요?", ["이번만 허용", "계속 허용…", "거절", "다른 선택"]],
  ["v2", { ...run, saveResources: ["bash *"] }, "이 명령을 실행할까요?", ["이번만 허용", "계속 허용…", "거절", "다른 선택"]],
  ["v2", edit, "파일을 바꿀까요?", ["이번만 허용", "계속 허용…", "거절", "다른 선택"]],
  ["v2", { ...edit, title: "external_directory", resources: ["/tmp/x/*"], saveResources: ["/tmp/x/*"] }, "이 폴더를 쓸까요?", ["이번만 허용", "계속 허용…", "거절", "다른 선택"]],
  ["v2", { ...edit, title: "webfetch", resources: ["https://go.dev/"] }, "웹에 접속할까요?", ["이번만 허용", "계속 허용…", "거절", "다른 선택"]],
  ["v2", { ...edit, title: "jira_create", decisions: ["once", "reject"] }, "이 요청을 허용할까요?", ["이번만 허용", "거절", "다른 선택"]],
  // The others remember for the session, or as they see fit.
  ["codex-app-server", { ...run, title: "명령 실행", saveResources: ["이 세션에서 위와 같은 명령을 같은 폴더에서 실행"] }, "이 명령을 실행할까요?", ["이번만 허용", "이 세션에서 허용…", "거절", "다른 선택"]],
  ["claude-code", { ...run, title: "파일 변경", saveScope: "session", saveResources: ["src/**"] }, "파일을 바꿀까요?", ["이번만 허용", "이 세션에서 허용…", "거절", "다른 선택"]],
  ["claude-code", { ...run, title: "네트워크 접근", onceScope: "turn", decisions: ["once", "reject"] }, "웹에 접속할까요?", ["이번 실행 동안 허용", "거절", "다른 선택"]],
  ["acp", { ...run, title: "Run shell", saveScope: "provider", saveResources: ["CLI의 ‘Always’"] }, "이 요청을 허용할까요?", ["이번만 허용", "CLI 규칙으로 허용…", "거절", "다른 선택"]],
  ["acp", { ...run, title: "Run shell", decisions: ["reject"] }, "이 요청을 허용할까요?", ["거절", "다른 선택"]],
] as [string, AttentionItem, string, string[]][])("asks on %s with the answers its CLI gives and how long they hold: %#", async (protocol, item, title, buttons) => {
  of({ protocol });
  await show(item);
  expect(get(`#${CSS.escape(card().getAttribute("aria-labelledby")!)}`).textContent).toBe(title);
  expect(labels()).toEqual(buttons);
  expect(card().textContent).toContain(item.resources![0]);
  expect(card().querySelectorAll(".bg-accent")).toHaveLength(item.decisions.includes("once") ? 1 : 0);
});

it("remembers with one press where the button says all of it", async () => {
  await show(run);
  const always = get("[data-approval-card] button[title]");
  expect(always.title).toBe("앞으로 묻지 않습니다: go test *");
  await click(always);
  expect(writes()).toEqual([]);
  await settle();
  await click(always);
  expect(answers()).toEqual([{ action: "always", epoch: "ep", version: "one" }]);
  expect(useToasts.getState().items.at(-1)).toMatchObject({ title: "앞으로 묻지 않습니다", detail: "go test *" });
});

it.each([
  ["v2", edit, "계속 허용", "이런 요청은 앞으로 묻지 않습니다.*", ""],
  ["v2", { ...run, saveResources: ["echo *"] }, "계속 허용", "이렇게 시작하는 명령은 앞으로 묻지 않습니다. 결과를 파일에 쓰는 것(>)도 들어갑니다.echo *", ""],
  ["v2", { ...edit, saveResources: undefined, resources: [] }, "계속 허용", "이 종류의 요청은 앞으로 모두 묻지 않습니다.", ""],
  ["claude-code", { ...edit, saveResources: ["src/**", "test/**"] }, "이 세션에서 허용", "이 세션에만 적용됩니다. 새 세션에서는 다시 묻습니다.src/**test/**", "이 세션에서 허용했습니다"],
  ["acp", { ...edit, saveResources: ["CLI의 ‘Always’"] }, "CLI 규칙으로 허용", "CLI가 정한 범위로 허용합니다. 언제까지 유지할지도 그 CLI가 정합니다.CLI의 ‘Always’", ""],
] as [string, AttentionItem, string, string, string][])("shows the whole range on %s before it remembers: %#", async (protocol, item, label, says, done) => {
  of({ protocol });
  await show(item);
  // The first press asks, at once and without an answer.
  await click(`${label}…`);
  const group = confirmation()!;
  expect(group.getAttribute("aria-label")).toBe(`${label} 확인`);
  const confirm = button(label, group);
  expect(document.activeElement).toBe(confirm);
  expect(get(`#${CSS.escape(confirm.getAttribute("aria-describedby")!)}`).textContent).toBe(says);
  // The rest of a double click or of a held key is no second decision.
  expect(confirm.getAttribute("aria-disabled")).toBe("true");
  await click(confirm);
  expect((await key(confirm, "Enter", { repeat: true })).defaultPrevented).toBe(true);
  expect(confirmation()).toBe(group);
  expect(writes()).toEqual([]);
  await settle();
  expect(confirm.hasAttribute("aria-disabled")).toBe(false);
  await click(confirm);
  expect(answers()).toEqual([{ action: "always", epoch: "ep", version: "one" }]);
  expect(said() ?? "").toBe(done);
});

it("goes back from the confirmation with Esc or its button, and takes no other key there", async () => {
  await show(edit, true);
  await key(document.body, "a", { repeat: true });
  expect(confirmation()).toBeNull();
  await key(document.body, "a");
  await settle();
  for (const other of ["a", "y", "n"]) await key(document.body, other);
  expect(writes()).toEqual([]);
  expect(labels()).toEqual(["계속 허용", "취소"]);
  expect((await key(button("계속 허용", confirmation()!), "Escape")).defaultPrevented).toBe(true);
  expect(confirmation()).toBeNull();
  expect(document.activeElement).toBe(get("[data-always-arm]"));
  await key(document.body, "a");
  await act(async () => { get<HTMLElement>("[data-approval-card] [role=group] button:last-of-type").click(); });
  expect(confirmation()).toBeNull();
  await settle();
  await key(document.body, "y");
  expect(answers().map((b) => b.action)).toEqual(["once"]);
});

it("asks again when the request changes under the confirmation", async () => {
  await show(edit, true);
  await key(document.body, "a");
  await settle();
  await show({ ...edit, version: "two", saveResources: ["**"] }, true);
  expect(confirmation()).toBeNull();
  await show({ ...edit, version: "three", decisions: ["reject"] }, true);
  await settle();
  await key(document.body, "a");
  await key(document.body, "y");
  expect(writes()).toEqual([]);
  await key(document.body, "n");
  expect(answers()).toEqual([{ action: "reject", epoch: "ep", version: "three" }]);
});

it("says why the basic check asks without claiming that another project is used, and leads to the precise one", async () => {
  of({ pluginPolicy: "disabled" });
  await show(overlap);
  expect(get('[data-boundary="project"]').textContent).toBe(overlap.boundaryReason);
  expect(card().textContent).not.toContain("프로젝트를 쓰려고 합니다");
  expect(labels()).toEqual(["이번만 허용", "이 세션에서 허용", "거절", "다른 선택"]);
  const [precise, ...rest] = await menu();
  expect(precise.textContent).toContain("정밀 검사 켜기");
  expect(rest.map((n) => n.textContent)).toEqual(["이 프로젝트에서 묻지 않고 진행…", "승인 설정"]);
  useUI.setState({ attentionOpen: true });
  await click(precise);
  expect(useUI.getState()).toMatchObject({ mainView: "providers", providerEdit: provider.id, attentionOpen: false });
  await settle();
  await click("이 세션에서 허용");
  expect(answers().map((b) => b.action)).toEqual(["session"]);
  expect(said()).toBe("이 세션에서 허용했습니다");
});

it.each([
  ["it is on", { pluginPolicy: "disabled", boundaryPlugin: true }],
  ["the user's plugins would run beside it", { pluginPolicy: "inherit" }],
  ["ez-code does not start the CLI", { pluginPolicy: "disabled", management: "external" }],
] as [string, Partial<Provider>][])("does not offer the precise check where %s", async (_, patch) => {
  of(patch);
  await show(overlap);
  expect((await menu()).map((n) => n.textContent)).toEqual(["이 프로젝트에서 묻지 않고 진행…", "승인 설정"]);
});

it("leads to the question that lets the project go on without asking", async () => {
  await show(run);
  await click((await menu())[0]);
  expect(useUI.getState().autoProjectId).toBe(session.project);
  expect(writes()).toEqual([]);
});

it.each([
  ["it does already", { projects: [{ ...project, auto: true }] }],
  ["the session only reads", { sessionsByKey: { [session.key]: { ...session, readOnlyReview: true } } }],
])("does not offer that where %s, and says why it asks nevertheless", async (_, state) => {
  useAppStore.setState(state);
  await show({ ...run, decisions: ["always", "reject"], boundaryHeld: "이 CLI는 ‘이번만 허용’을 제공하지 않습니다." });
  expect(card().textContent).toContain("이 CLI는 ‘이번만 허용’을 제공하지 않습니다.");
  expect((await menu()).map((n) => n.textContent)).toEqual(["승인 설정"]);
});

it("leads to what the project has allowed", async () => {
  await show(run);
  await click((await menu()).at(-1)!);
  expect(useUI.getState()).toMatchObject({ mainView: "project", projectShown: { id: session.project, part: "access" } });
});

it("says why the Daemon left a request that is only about allowed projects to the user", async () => {
  await show({ ...edit, boundaryHeld: "허락한 프로젝트만 쓰지만, 다른 플러그인이 물었을 수도 있어 대신 답하지 않았습니다." });
  expect(get('[data-boundary="project"]').textContent).toContain("대신 답하지 않았습니다");
  expect(labels()).toContain("계속 허용…");
});

it("says that an answer holds for the run", async () => {
  await show({ ...run, onceScope: "turn" });
  await click("이번 실행 동안 허용");
  expect(answers().map((b) => b.action)).toEqual(["once"]);
  expect(said()).toBe("이번 실행 동안 허용했습니다");
});

it("reads a question of an extension as a sentence and keeps what a CLI wrote", async () => {
  await show({ ...edit, title: "Deploy to staging?", prompt: "This replaces the current build.", resources: [], decisions: ["once", "reject"] });
  expect(card().textContent).toContain("Deploy to staging?");
  expect(card().querySelector(".font-mono")).toBeNull();
  await show({ ...edit, title: "Run shell", prompt: "command: ls\nCLI 규칙으로 허용 → CLI의 ‘always’", resources: [] });
  expect(card().querySelector(".font-mono")!.textContent).toContain("command: ls");
});

it("names the tool of another server, however much it sounds like a file being read", async () => {
  await show({ ...edit, title: "mcp__payments__read", resources: ["*"] });
  expect(card().textContent).toContain("이 요청을 허용할까요?");
  expect(card().textContent).toContain("mcp__payments__read");
  expect(card().textContent).not.toContain("파일을 읽을까요?");
});

it("explains the shortcuts of the first request in the list, which is the only one that takes them", async () => {
  useUI.setState({ attentionOpen: true });
  useAppStore.setState({ attention: [overlap, { ...run, session: "other" }] });
  await render(<AttentionModal />);
  expect(document.body.textContent).toContain("첫 권한 요청 단축키 · Y(이번만 허용) · S(이 세션에서 허용) · N(거절)");
  await settle();
  await key(document.body, "a");
  expect(writes()).toEqual([]);
  await key(document.body, "s");
  expect(writes()).toHaveLength(1);
  expect(writes()[0]).toMatchObject({ url: `/api/sessions/${session.key}/attention/permission/per_1`, body: { action: "session" } });
});
