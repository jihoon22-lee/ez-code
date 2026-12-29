// @vitest-environment happy-dom
import { act } from "react";
import { beforeEach, expect, it, vi } from "vitest";
import { componentFixture, input, key, pending, provider, session, type Call } from "../../tests/component-fixture";
import { ALWAYS_CONFIRM_DELAY_MS } from "../lib/permission-hotkeys";
import { BOUNDARY_TERMS, PROJECT_GRANTS_FEATURE } from "../lib/project-boundary";
import type { AttentionItem } from "../lib/types";
import { useAppStore } from "../store/app-store";
import { attentionDraftKey, readAttentionDraft } from "../store/attention-drafts";
import { useToasts } from "../store/toast-store";
import { permissionHint } from "../lib/permission-labels";
import { useUI } from "../store/ui-store";
import { AttentionModal } from "./modals/AttentionModal";
import { AttentionCard } from "./AttentionCard";

const request: AttentionItem = {
  kind: "permission", id: "q/1", version: "one", session: session.key, native: session.native,
  project: session.project, workspace: session.workspace, provider: session.provider, epoch: "ep",
  title: "요청", status: "pending", since: 0, resources: ["notes.txt"], saveResources: ["notes/*"],
  decisions: ["once", "always", "reject"], fields: [],
};
const form: AttentionItem = { ...request, kind: "form", decisions: ["answer", "reject"], fields: [
  { key: "where", title: "지역", type: "multiselect", options: [{ label: "서울", value: "seoul" }, { label: "제주" }],
    minItems: 1, maxItems: 3, required: true, custom: true, placeholder: "다른 지역" },
  { key: "mode", title: "방법", type: "string", options: [{ label: "빠르게", value: "fast" }, { label: "꼼꼼히" }] },
  { key: "guide", title: "안내", type: "boolean", description: "필요할 때만" },
  { key: "memo", type: "string", title: "메모", placeholder: "메모 입력", when: [{ key: "where", op: "eq", value: "seoul" }] },
  { key: "delay", title: "지연", type: "number", placeholder: "지연", when: [{ key: "mode", op: "neq", value: "fast" }] },
  { key: "limit", title: "최대", type: "integer", placeholder: "제한", default: 10 },
  { key: "skip", type: "string", title: "제외", hidden: true, required: true },
] };
const text = () => document.body.textContent;
let answer: (r: Call) => unknown;
const reload = vi.fn(async () => {});
const { get, click, writes, render } = componentFixture((r) => answer(r));
beforeEach(() => {
  answer = () => ({});
  reload.mockClear();
  useAppStore.setState({ refreshAttention: reload });
});
const show = (item = request, hotkeyEnabled = false) => render(<AttentionCard item={item} hotkeyEnabled={hotkeyEnabled} />);
const field = (placeholder: string) => get<HTMLInputElement>('input[placeholder="' + placeholder + '"]');
const draft = () => readAttentionDraft(attentionDraftKey(form));

it("sends only visible answers, deduplicates custom choices and converts typed numbers", async () => {
  await show(form);
  expect(text()).not.toContain("제외");
  expect(text()).not.toContain("지연");
  await click("서울");
  await input(field("메모 입력"), "숨길 값");
  await click("제주");
  await click("서울");
  await input(field("다른 지역"), " 제주 ");
  await click("꼼꼼히");
  await input(field("지연"), "0.5");
  await input(field("제한"), "12");
  await click(get("input[type=checkbox]"));
  await click("답변 보내기");
  expect(writes()).toHaveLength(1);
  expect(writes()[0]).toMatchObject({ url: "/api/sessions/" + session.key + "/attention/form/q%2F1",
    body: { action: "answer", epoch: "ep", version: "one",
      answers: { where: ["제주"], mode: "꼼꼼히", guide: true, delay: 0.5, limit: 12 } } });
  expect(Object.keys(writes()[0].body.answers as object)).not.toContain("memo");
  expect(reload).toHaveBeenCalledOnce();
  expect(draft()).toBeNull();
});

it("offers a retry across remounts after rejection and reconciles choices with the new version", async () => {
  answer = () => new Response("not accepted", { status: 409 });
  await show(form);
  await click("서울");
  await input(field("다른 지역"), "인천");
  await input(field("메모 입력"), "글");
  await click("답변 보내기");
  expect(useToasts.getState().items.at(-1)).toMatchObject({ title: "응답 전송 실패", detail: "not accepted" });
  expect(reload).toHaveBeenCalledOnce();
  await render(null);
  await show(form);
  expect(field("메모 입력").value).toBe("글");
  await show({ ...form, version: "two", fields: [{ ...form.fields[0], options: [{ label: "경기" }] }] });
  expect(field("다른 지역").value).toBe("인천");
  answer = () => ({});
  await click("답변 보내기");
  expect(writes()[1].body).toEqual({ epoch: "ep", version: "two", action: "answer", answers: { where: ["인천"] } });
  expect(draft()).toBeNull();
});

it("keeps a newer draft when an old reply finishes after the same request was reissued", async () => {
  const result = pending<unknown>();
  answer = () => result.promise;
  await show(form);
  await input(field("다른 지역"), "이전");
  await click("답변 보내기");
  await render(null);
  await show({ ...form, version: "two" });
  await input(field("다른 지역"), "다음");
  await act(async () => { result.resolve({}); });
  expect(draft()?.custom.where).toBe("다음");
});

it("never tries an external action and can explicitly decline instead", async () => {
  await show({ ...form, fields: [{ key: "x", title: "확인", type: "external", description: "외부 작업" }] });
  expect(text()).toContain("Native 클라이언트");
  expect(text()).not.toContain("답변 보내기");
  await click("취소/거절");
  expect(writes()).toHaveLength(1);
  expect(writes()[0].body).toEqual({ epoch: "ep", version: "one", action: "reject" });
});

it("requires a second deliberate activation to save an always grant", async () => {
  vi.useFakeTimers();
  await show(request, true);
  await key(document.body, "a", { repeat: true });
  expect(document.querySelector("[role=group]")).toBeNull();
  await key(document.body, "a");
  expect(get("[role=group]").textContent).toContain("notes/*");
  const confirm = get<HTMLButtonElement>("[role=group] button");
  expect(confirm.getAttribute("aria-disabled")).toBe("true");
  await click(confirm);
  await key(document.body, "y");
  expect(writes()).toHaveLength(0);
  expect((await key(confirm, "Escape")).defaultPrevented).toBe(true);
  expect(document.activeElement).toBe(get("[data-always-arm]"));
  await click(get("[data-always-arm]"));
  await act(async () => { vi.advanceTimersByTime(ALWAYS_CONFIRM_DELAY_MS + 10); });
  expect((await key(get("[role=group] button"), "Enter", { repeat: true })).defaultPrevented).toBe(true);
  await click("항상 허용 저장");
  expect(writes()).toHaveLength(1);
  expect(writes()[0].body).toEqual({ epoch: "ep", version: "one", action: "always" });
});

it("disarms when permission details change and ignores shortcuts in another editor", async () => {
  await show(request, true);
  const area = document.createElement("textarea");
  document.body.appendChild(area);
  try {
    await key(area, "y");
    await key(area, "a");
    expect(document.querySelector("[role=group]")).toBeNull();
  } finally {
    area.remove();
  }
  await key(document.body, "a");
  await show({ ...request, version: "two", decisions: ["reject"] }, true);
  expect(document.querySelector("[role=group]")).toBeNull();
  await key(document.body, "y");
  await key(document.body, "n");
  expect(writes().map((r) => r.body)).toEqual([{ action: "reject", epoch: "ep", version: "two" }]);
});

it("identifies each session opener when two cards have the same title", async () => {
  const first = vi.fn();
  const second = vi.fn();
  const other = { ...request, id: "q/2", session: "fixture~ses_2", native: "ses_2" };
  await render(<>
    <AttentionCard item={request} onOpenSession={first} />
    <AttentionCard item={other} onOpenSession={second} />
  </>);
  await click(get(`button[data-open-session="${other.session}"]`));
  expect(second).toHaveBeenCalledOnce();
  expect(first).not.toHaveBeenCalled();
  expect(writes()).toHaveLength(0);
});

it("shows the intended project and submits only the offered session decision", async () => {
  const open = vi.fn();
  const scoped: AttentionItem = { ...request, boundary: "project", boundaryProject: "다른 폴더",
    prompt: " 변경\n +새 내용\n -이전 내용", resources: ["/test/notes"], decisions: ["once", "session", "reject"] };
  await render(<AttentionCard item={scoped} onOpenSession={open} />);
  expect(text()).toContain("다른 폴더");
  expect(document.querySelector("[data-always-arm]")).toBeNull();
  await click("세션 열기");
  expect(open).toHaveBeenCalledOnce();
  await click(BOUNDARY_TERMS.session);
  expect(writes()[0].body.action).toBe("session");
});

const projectCard: AttentionItem = {
  ...request, title: "shell", resources: ["cat /library/a"], boundary: "project", boundaryProject: "공통 라이브러리",
  decisions: ["once", "session", "project", "reject"],
  boundaryTarget: { project: "library", workspace: "b", directory: "/library", action: "shell" },
};

it("binds a permanent decision to the displayed target and explicitly selected actions", async () => {
  vi.useFakeTimers();
  useAppStore.setState({ features: [PROJECT_GRANTS_FEATURE] });
  await show(projectCard, true);
  expect(text()).not.toContain(BOUNDARY_TERMS.everywhere);
  await click(BOUNDARY_TERMS.project);
  const scope = get('[data-boundary="confirm-project"]');
  expect(scope.textContent).toContain("공통 라이브러리");
  expect(scope.textContent).toContain("/library");
  const [files, shell] = scope.querySelectorAll<HTMLInputElement>("input");
  expect(files!.checked).toBe(false);
  expect(shell!.checked && shell!.disabled).toBe(true);
  await click("허용하고 기억");
  await key(document.body, "y");
  expect(writes()).toHaveLength(0);
  await click(files!);
  await act(async () => { vi.advanceTimersByTime(ALWAYS_CONFIRM_DELAY_MS + 10); });
  await click("허용하고 기억");
  expect(writes().map((c) => c.body)).toEqual([
    { action: "project", epoch: "ep", version: "one", grantFiles: true, grantShell: true },
  ]);
});

it("never offers a permanent grant without v2 and disarms when an approval changes", async () => {
  await show(projectCard);
  expect(text()).not.toContain(BOUNDARY_TERMS.project);
  useAppStore.setState({ features: [PROJECT_GRANTS_FEATURE] });
  await show(projectCard);
  await click(BOUNDARY_TERMS.project);
  await show({ ...projectCard, version: "two", boundaryTarget: undefined, decisions: ["once", "reject"] });
  expect(text()).not.toContain("허용하고 기억");
  expect(text()).not.toContain(BOUNDARY_TERMS.project);
  expect(writes()).toHaveLength(0);
});

it("does not send twice while waiting for the reply", async () => {
  const reply = pending<unknown>();
  answer = () => reply.promise;
  await show();
  await click("이번만 허용");
  await click("거절");
  expect(writes()).toHaveLength(1);
  await act(async () => { reply.resolve({}); });
  expect(reload).toHaveBeenCalledOnce();
});

it("drops a former custom answer when the new version restricts the question to a fixed list", async () => {
  await show(form);
  await input(field("다른 지역"), "이전 선택");
  await show({ ...form, version: "two", fields: [{ ...form.fields[0], custom: false }] });
  await click("서울");
  expect(get("[aria-pressed=true]").textContent).toBe("서울");
  await click("답변 보내기");
  expect(writes()[0].body.answers).toEqual({ where: ["seoul"] });
});

it.each(["codex-app-server", "claude-code"])("names the actual lifetime on %s and still confirms the adapter action", async (protocol) => {
  vi.useFakeTimers();
  useAppStore.setState({ providers: [{ ...provider, protocol }] });
  await show(request);
  expect(text()).not.toContain("항상 허용");
  await click("이 세션에서 허용…");
  expect(get("[role=group]").textContent).toContain("새 세션에서는 다시 확인");
  expect(text()).not.toContain("앞으로 묻지 않고");
  await act(async () => { vi.advanceTimersByTime(ALWAYS_CONFIRM_DELAY_MS + 10); });
  await click("이 세션에서만 허용");
  expect(writes().map((r) => r.body.action)).toEqual(["always"]);
  expect(useToasts.getState().items.at(-1)?.title).toBe("이 세션에서만 허용했습니다.");
});

it("uses the request's own scope for temporary permissions and does not guess the duration of a CLI rule", async () => {
  await show({ ...request, onceScope: "turn", saveScope: "session" });
  expect(text()).toContain("이 세션에서 허용…");
  await click("이번 실행 동안 허용");
  expect(writes()[0]?.body.action).toBe("once");
  expect(useToasts.getState().items.at(-1)?.title).toContain("이번 실행 동안");
  await show({ ...request, version: "cli", saveScope: "provider" });
  await click("CLI 규칙으로 허용…");
  expect(text()).toContain("유지 기간은 해당 CLI가 정합니다.");
});

it("shows what a directory request still needs without extending the shell grant", async () => {
  useAppStore.setState({ features: [PROJECT_GRANTS_FEATURE] });
  await show({ ...projectCard, title: "external_directory", boundaryExisting: "shell",
    boundaryTarget: { ...projectCard.boundaryTarget!, action: "files" } });
  expect(text()).toContain("이미 허용한 작업 · 셸 명령");
  expect(text()).toContain("다른 작업 폴더로 이동");
  await click(BOUNDARY_TERMS.project);
  const toggles = Array.from(get('[data-boundary="confirm-project"]').querySelectorAll<HTMLInputElement>("input"));
  expect(toggles).toHaveLength(2);
  expect(toggles.every((el) => el.disabled && el.checked)).toBe(true);
  await click("취소");
  await click("거절");
  expect(writes().map((r) => r.body.action)).toEqual(["reject"]);
});

it("explains only live shortcuts and answers only the first request when IDs overlap", async () => {
  useUI.setState({ attentionOpen: true });
  useAppStore.setState({ attention: [projectCard, { ...request, session: "other" }] });
  await render(<AttentionModal />);
  expect(text()).toContain("S(이 세션에서 허용)");
  expect(text()).not.toContain("A(");
  await key(document.body, "a");
  expect(writes()).toHaveLength(0);
  expect(document.querySelector("[role=group]")).toBeNull();
  await key(document.body, "s");
  expect(writes().map((c) => c.body.action)).toEqual(["session"]);
  expect(permissionHint(request)).toContain("A(항상 허용 검토)");
  expect(permissionHint({ ...request, saveScope: "session" })).toContain("A(세션 허용 검토)");
  expect(permissionHint({ ...request, decisions: ["once", "reject"] })).toBe(" 첫 권한 요청 단축키 · Y(이번만 허용) · N(거절)");
  expect(permissionHint({ ...request, decisions: ["reject"] })).toBe(" 첫 권한 요청 단축키 · N(거절)");
  expect(permissionHint({ ...request, decisions: ["project"] })).toBe("");
  expect(permissionHint(form)).toBe("");
  expect(permissionHint(undefined)).toBe("");
});
