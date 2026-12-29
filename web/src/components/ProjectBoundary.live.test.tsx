// @vitest-environment happy-dom
import { act } from "react";
import { beforeEach, expect, it, vi } from "vitest";
import { componentFixture, input, pending, project, provider, session, type Call } from "../../tests/component-fixture";
import { BOUNDARY_TERMS as text, grantsPath, PROJECT_GRANTS_FEATURE, projectGrantsPath, PROJECT_SCOPE_FEATURE, SAVED_GRANTS_PATH, transfersPath } from "../lib/project-boundary";
import { connectEventStream, disconnectEventStream, useAppStore } from "../store/app-store";
import { useUI } from "../store/ui-store";
import { AttentionModal } from "./modals/AttentionModal";
import { useToasts } from "../store/toast-store";
import { BoundaryGrantsChip, BoundaryTransfers, ProjectBoundarySection, ProjectScopeLine, ProviderPathChecks, ReferencePicker, SavedGrantRows } from "./ProjectBoundary";

const other = {
  ...project, id: "other", name: "수첩",
  workspaces: [{ id: "old", host: "h", directory: "/old" }, { id: "new", host: "h", directory: "/new" }],
};
const second = { ...session, title: "정리", key: "fixture~ses_2", native: "ses_2", project: other.id, workspace: "old" };
const request = {
  id: "ask", session: session.key, kind: "file", value: "readme.txt", sourceWorkspace: "old",
  targetName: other.name, target: other.id, status: "pending",
};
const grant = { id: "g1", session: session.key, origin: session.key, target: other.id, targetName: other.name, pattern: "docs/*", created: Date.now() };
let response: (r: Call) => unknown;
const { get, click, render, writes, calls } = componentFixture(req => response(req));

beforeEach(() => {
  useAppStore.setState({ projects: [project, other], features: [PROJECT_SCOPE_FEATURE], sessions: [session, second, { ...second, key: "review", readOnlyReview: true }] });
  response = () => ({});
});

it("lists only the selected project's saved access and revokes it without a provider restart", async () => {
  const path = projectGrantsPath(project.id);
  let revoked = false;
  response = ({ method, url }) => {
    if (method === "DELETE") revoked = true;
    return url === path && !revoked ? { grants: [{
      id: "approved", targetName: other.name, provider: provider.id, directory: "/library", files: true, shell: false, created: 1,
    }] } : { grants: [] };
  };
  await render(<ProjectBoundarySection project={project} />);
  expect(calls.some((c) => c.url === path)).toBe(false);
  await act(async () => { useAppStore.setState({ features: [PROJECT_SCOPE_FEATURE, PROJECT_GRANTS_FEATURE] }); });
  const panel = get('[data-boundary="project-grants"]');
  expect(panel.textContent).toContain(project.name + " → " + other.name);
  expect(panel.textContent).toContain(text.files);
  expect(panel.textContent).not.toContain(text.shell);
  await click(get('[data-boundary="project-revoke"]'));
  expect(writes()[0]).toMatchObject({ method: "DELETE", url: path + "/approved" });
  expect(panel.textContent).toContain("계속 허용한 경로가 없습니다.");
});

it("distinguishes a disabled hook from a fallback and a workspace awaiting its first turn", async () => {
  const external = { ...provider, id: "operator", name: "External", pluginPolicy: "disabled" };
  useAppStore.setState({
    features: [PROJECT_SCOPE_FEATURE, PROJECT_GRANTS_FEATURE],
    providers: [external, { ...provider, capabilities: { ...provider.capabilities, projectScope: "applied" } }],
  });
  response = ({ url }) => url === projectGrantsPath(project.id) ? { grants: [], checks: [
    { provider: provider.id, active: 1, basic: 0, pending: 1 },
    { provider: external.id, active: 0, basic: 2, pending: 0 },
    { provider: "removed", active: 4, basic: 0, pending: 0 },
  ] } : {};
  await render(<ProjectBoundarySection project={project} />);
  const panel = get('[data-boundary="project-grants"]');
  expect(panel.textContent).toContain("Local · 정밀 검사 1곳 · 첫 실행 때 확인 1곳");
  expect(panel.textContent).toContain("External · 기본 검사 2곳");
  expect(panel.textContent).not.toContain("4곳");
  expect(panel.textContent).toContain("프로젝트 경계 검사만 켜기");
  act(() => useAppStore.setState({ providers: [{ ...external, boundaryPlugin: true }, provider] }));
  expect(panel.textContent).toContain("정밀 검사를 확인하지 못한 작업 경로");
  expect(panel.textContent).not.toContain("프로젝트 경계 검사만 켜기");
});

it("retries a failed project read and keeps a shell-only grant visible when revocation fails", async () => {
  useAppStore.setState({ features: [PROJECT_SCOPE_FEATURE, PROJECT_GRANTS_FEATURE] });
  const path = projectGrantsPath(project.id);
  const deletion = pending<Response>();
  let reads = 0;
  response = ({ url, method }) => {
    if (method === "DELETE") return deletion.promise;
    if (url !== path) return {};
    if (++reads === 1) return new Response("조회 실패", { status: 503 });
    return { grants: [{
      id: "shell", targetName: other.name, provider: "offline", directory: "/library", files: false, shell: true, created: 1,
    }] };
  };
  await render(<ProjectBoundarySection project={project} />);
  const panel = get('[data-boundary="project-grants"]');
  expect(panel.querySelector('[role="alert"]')?.textContent).toContain("허용 목록을 불러오지 못했습니다.");
  expect(panel.textContent).not.toContain("경로가 없습니다.");
  await click("다시 시도");
  expect(panel.textContent).toContain("offline");
  expect(panel.textContent).toContain(text.shell);
  expect(panel.textContent).not.toContain(text.files);
  const revoke = get<HTMLButtonElement>('[data-boundary="project-revoke"]');
  await click(revoke);
  expect(revoke.disabled).toBe(true);
  await act(async () => { deletion.resolve(new Response("철회 실패", { status: 503 })); });
  expect(revoke.disabled).toBe(false);
  expect(useToasts.getState().items.at(-1)?.title).toBe("접근 권한을 철회하지 못했습니다.");
  expect(reads).toBe(3);
  expect(panel.textContent).toContain("/library");
});

it("never restores a previous session's transfer or grant when both reads finish late", async () => {
  const delayed = pending<unknown>();
  response = ({ url }) => url === grantsPath(session.key) || url === transfersPath(session.key)
    ? delayed.promise : { transfers: [], grants: [], session: second.key };
  const show = (key: string) => render(<>
    <BoundaryTransfers session={{ key }} tick={0} />
    <BoundaryGrantsChip session={{ key }} />
  </>);
  await show(session.key);
  await show(second.key);
  await act(async () => { delayed.resolve({ transfers: [request], grants: [grant], session: session.key }); });
  expect(document.querySelectorAll("[data-boundary]")).toHaveLength(0);
  expect(writes()).toEqual([]);
});

it("keeps the latest transfer after an older refresh and records only a confirmed answer", async () => {
  const delayed = pending<unknown>();
  let reads = 0;
  response = ({ method }) => {
    if (method === "POST") return { ...request, status: "approved" };
    if (++reads === 1) return delayed.promise;
    return { transfers: reads === 2 ? [request] : [] };
  };
  await render(<BoundaryTransfers session={session} tick={0} />);
  await render(<BoundaryTransfers session={session} tick={1} />);
  await act(async () => { delayed.resolve({ transfers: [] }); });
  expect(get('[data-boundary="transfer"]').textContent).toContain(request.value);
  await click(text.once);
  expect(writes()[0]).toMatchObject({ url: transfersPath(session.key, request.id), method: "POST", body: { action: "once" } });
  expect(document.querySelector('[data-boundary="transfer"]')).toBeNull();
});

it("keeps a refused answer readable and lets the user reject without sending the content", async () => {
  let attempts = 0;
  response = ({ method }) => {
    if (method === "POST") return ++attempts === 1 ? new Response("재시도", { status: 409 }) : {};
    return { transfers: attempts < 2 ? [{ ...request, kind: "session", sourceName: second.title }] : [] };
  };
  await render(<BoundaryTransfers session={session} tick={0} />);
  await click(text.once);
  expect(get('[data-boundary="transfer"]').textContent).toContain(second.title);
  expect(useToasts.getState().items.at(-1)?.title).toBe(text.transferFailed);
  await click(text.reject);
  expect(writes().map(c => c.body)).toEqual([{ action: "once" }, { action: "reject" }]);
});

it("counts only active grants, shows a child session and reloads the ledger after revocation", async () => {
  let revoked = false;
  response = ({ method }) => {
    if (method === "DELETE") revoked = true;
    return { session: session.key, grants: revoked ? [] : [grant, { ...grant, id: "g2", origin: "child", invalid: "gone" }] };
  };
  await render(<BoundaryGrantsChip session={session} />);
  const chip = get('[data-boundary="grants"]');
  expect(chip.textContent).toContain(text.chip + " 1");
  await click(chip);
  const list = get('[data-boundary="grant-list"]');
  expect(list.textContent).toContain(text.invalid);
  expect(list.textContent).toContain(text.subagent);
  await click(list.querySelector("button")!);
  expect(writes()[0]).toMatchObject({ url: grantsPath(session.key) + "/g1", method: "DELETE" });
  expect(document.querySelector('[data-boundary="grants"]')).toBeNull();
});

it("filters saved entries by both project and provider and leaves failed revocations visible", async () => {
  const saved = { id: "item", provider: provider.id, project: project.id, action: "read", resource: "notes", opens: [other.name], found: Date.now() };
  response = ({ method }) => method === "DELETE" ? new Response("다시", { status: 503 }) : {
    open: [saved, { ...saved, id: "wrong", provider: "missing" }, { ...saved, id: "other", project: "else" }],
    removed: [{ ...saved, id: "old", removed: Date.now() }],
  };
  await render(<SavedGrantRows project={project.id} provider={provider.id} />);
  expect(document.querySelectorAll('[data-boundary="saved-revoke"]')).toHaveLength(1);
  expect(document.body.textContent).toContain(text.savedRemovedTitle);
  await click(get('[data-boundary="saved-revoke"]'));
  expect(writes()[0]).toMatchObject({ method: "DELETE", url: SAVED_GRANTS_PATH + "/" + provider.id + "/item" });
  expect(useToasts.getState().items.at(-1)?.title).toBe(text.savedRevokeFailed);
  expect(document.body.textContent).toContain(other.name);
});

it("removes previous paths before the next workspace's file list has arrived", async () => {
  vi.useFakeTimers();
  const pick = vi.fn();
  const close = vi.fn();
  response = ({ url }) => url.includes("mode=name") ? { matches: [{ path: "new.ts" }] }
    : { entries: [{ kind: "file", path: "old.ts" }, { kind: "directory", path: "skip" }] };
  await render(<ReferencePicker session={session} open onOpenChange={close} onPick={pick} />);
  await act(async () => { await vi.advanceTimersByTimeAsync(1); });
  expect(document.body.textContent).toContain("old.ts");
  const select = get<HTMLSelectElement>("select");
  act(() => {
    select.value = "new";
    select.dispatchEvent(new Event("change", { bubbles: true }));
  });
  expect(document.body.textContent).not.toContain("old.ts");
  await input(get<HTMLInputElement>("input"), "new");
  await act(async () => { await vi.advanceTimersByTimeAsync(160); });
  await click("new.ts");
  expect(pick).not.toHaveBeenCalled();
  await click("선택한 1개 추가");
  expect(pick).toHaveBeenCalledWith(expect.objectContaining({ kind: "file", workspace: "new", value: "new.ts" }));
  expect(close).toHaveBeenCalledWith(false);
});

it("offers another session's result but omits this session and read-only reviews", async () => {
  const pick = vi.fn();
  await render(<ReferencePicker session={session} open onOpenChange={vi.fn()} onPick={pick} />);
  await click(text.pickerSessions);
  await input(get<HTMLInputElement>("input"), "없음");
  expect(document.body.textContent).toContain(text.pickerNoSessions);
  await input(get<HTMLInputElement>("input"), second.title);
  const results = Array.from(document.querySelectorAll("button")).filter(e => e.textContent?.includes(second.title));
  expect(results).toHaveLength(1);
  await click(results[0]);
  await click("선택한 1개 추가");
  expect(pick).toHaveBeenCalledWith(expect.objectContaining({ kind: "session", workspace: second.workspace, value: second.key }));
  expect(writes()).toEqual([]);
});

it("refreshes only affected ledgers on a session, root-session, project or provider event", async () => {
  let stream!: EventTarget;
  vi.stubGlobal("EventSource", class extends EventTarget {
    static OPEN = 1;
    readyState = 1;
    constructor() { super(); stream = this; }
    close() { this.readyState = 2; }
  });
  response = ({ url }) => url === grantsPath(session.key) ? { session: "parent", grants: [grant] } : {};
  useAppStore.setState({ features: [PROJECT_SCOPE_FEATURE, PROJECT_GRANTS_FEATURE] });
  connectEventStream([session.key]);
  try {
    await render(<>
      <BoundaryGrantsChip session={session} />
      <BoundaryTransfers session={session} tick={0} />
      <ProjectBoundarySection project={project} />
    </>);
    const publish = async (info: object) => {
      const before = calls.length;
      await act(async () => { stream.dispatchEvent(new MessageEvent("boundary", { data: JSON.stringify(info) })); });
      return calls.slice(before).map(c => c.url).sort();
    };
    expect(await publish({ session: second.key })).toEqual([]);
    expect(await publish({ session: "parent" })).toEqual([grantsPath(session.key)]);
    expect(await publish({ session: session.key })).toEqual([transfersPath(session.key), grantsPath(session.key)]);
    expect(await publish({ project: other.id })).toEqual([]);
    expect(await publish({ project: project.id })).toEqual([projectGrantsPath(project.id)]);
    expect(await publish({ provider: provider.id })).toEqual([SAVED_GRANTS_PATH]);
  } finally {
    disconnectEventStream();
  }
});

it("distinguishes a saved grant read error from an empty list", async () => {
  response = () => new Response("확인 실패", { status: 503 });
  await render(<SavedGrantRows project={project.id} />);
  expect(document.body.textContent).toContain(text.savedReadFailed);
  expect(writes()).toEqual([]);
});

it("keeps the newest non-review results first even without another eligible directory", async () => {
  const pick = vi.fn();
  useAppStore.setState({ projects: [project], sessions: [session, { ...session, key: "a", title: "이전", updated: 1 },
    { ...session, key: "b", title: "", updated: 2 }] });
  const picker = (open: boolean) => <ReferencePicker session={session} open={open} onOpenChange={vi.fn()} onPick={pick} />;
  await render(picker(false));
  expect(document.querySelector("select")).toBeNull();
  await render(picker(true));
  expect(document.body.textContent).toContain(text.pickerNoWorkspaces);
  await click(text.pickerSessions);
  const rows = Array.from(document.querySelectorAll("button")).filter(b => b.textContent?.includes(project.name));
  expect(rows.map(b => b.textContent)).toEqual(["제목 없는 세션" + project.name, "이전" + project.name]);
  await click(rows[0]);
  await click("선택한 1개 추가");
  expect(pick).toHaveBeenCalledWith(expect.objectContaining({ kind: "session", workspace: "w", value: "b" }));
});

it("counts the transfer separately from a Native permission and links only to the right session", async () => {
  useUI.setState({ attentionOpen: true });
  const transfers = [{ ...request, kind: "file" as const, created: "now", status: "pending" as const, preview: "작성 기기에서 전송" }];
  useAppStore.setState({ transfers, attention: [{
    kind: "permission", id: "native", version: "first", session: session.key, native: session.native,
    project: session.project, workspace: session.workspace, provider: session.provider, epoch: "ep",
    title: "명령 확인", status: "pending", since: 0, resources: ["git status"], saveResources: ["git *"],
    decisions: ["once", "always", "reject"], fields: [],
  }] });
  await render(<AttentionModal />);
  expect(document.body.textContent).toContain("응답 필요 (2)");
  const row = get('[data-transfer-request="ask"]');
  expect(row.textContent).toContain("작성 기기에서 전송");
  expect(row.querySelector("button")?.dataset.openSession).toBe(session.key);
  act(() => useAppStore.setState({ transfers: [] }));
  expect(document.body.textContent).toContain("응답 필요 (1)");
  expect(document.querySelector('[data-transfer-request="ask"]')).toBeNull();
  expect(writes()).toEqual([]);
});

it("looks up actual hook checks per workspace independently of automatic release verification", async () => {
  let failed = true;
  response = ({ url }) => {
    if (failed) return new Response("failed", { status: 503 });
    return { checks: [{ provider: provider.id, locations: url === projectGrantsPath(project.id) ?
      { w: "basic" } : { old: "active", new: "pending" } }] };
  };
  await render(<ProviderPathChecks provider={provider.id} />);
  expect(document.body.textContent).not.toContain("작업 경로별 경계 검사");
  act(() => useAppStore.setState({ features: [PROJECT_SCOPE_FEATURE, PROJECT_GRANTS_FEATURE] }));
  expect(calls).toHaveLength(0);
  await click("작업 경로별 경계 검사");
  expect(get('[role="alert"]').textContent).toContain("확인하지 못했습니다");
  failed = false;
  await click("다시 시도");
  expect(document.body.textContent).toContain("기본 검사");
  const select = get<HTMLSelectElement>('select[aria-label="검사할 프로젝트"]');
  await act(async () => {
    select.value = other.id;
    select.dispatchEvent(new Event("change", { bubbles: true }));
  });
  const rows = get('[data-boundary="path-checks"]').querySelectorAll("li");
  expect(Array.from(rows, (li) => li.textContent)).toEqual(["정밀 검사/old", "첫 실행 때 확인/new"]);
  expect(document.body.textContent).not.toContain("/fixture");
  await click("작업 경로별 경계 검사");
  expect(document.querySelector('[data-boundary="path-checks"]')).toBeNull();
  expect(writes()).toEqual([]);
});

it("separates an unpinned distribution from its active plugin and does not infer status for a new path", async () => {
  const external = { ...provider, version: "2.3.2", capabilities: { ...provider.capabilities,
    projectScope: "unverified" as const, reasons: { projectScope: "비고정 배포 파일입니다." } } };
  useAppStore.setState({ providers: [external], features: [PROJECT_SCOPE_FEATURE, PROJECT_GRANTS_FEATURE] });
  response = () => ({ grants: [], checks: [{ provider: provider.id, active: 1, locations: { w: "active" } }] });
  await render(<ProjectScopeLine provider={external} />);
  expect(document.body.textContent).toContain("배포 파일 자동 검증");
  expect(document.body.textContent).toContain("대상 외");
  await click("작업 경로별 경계 검사");
  expect(document.body.textContent).toContain("정밀 검사/fixture");
  await render(<ProjectBoundarySection project={project} />);
  expect(document.body.textContent).toContain("배포 파일 자동 검증 대상 외");
  expect(document.body.textContent).toContain("정밀 검사 1곳");
  await act(async () => useAppStore.setState({ projects: [{ ...project, workspaces: [...project.workspaces, ...other.workspaces] }] }));
  expect(document.body.textContent).toContain("상태 확인 필요/old");
  await render(<ProjectScopeLine provider={provider} />);
  expect(document.querySelector("[data-scope]")).toBeNull();
  expect(writes()).toEqual([]);
});

it("shows a single review of the selected batch and sends the displayed count with the decision", async () => {
  const items = [request, { ...request, value: "docs.md" }, { ...request, kind: "session", value: second.key, sourceName: second.title }];
  response = ({ method }) => method === "POST" ? {} : { transfers: [{ ...request, preview: "정리 요청", items }] };
  await render(<BoundaryTransfers session={session} />);
  expect(get('[data-boundary="transfer"]').textContent).toContain("세션 결과 · 정리");
  await click("3개 이번만 허용");
  expect(writes().map((r) => r.body)).toEqual([{ action: "once", count: 3 }]);
});

it("retains a multi-selection across search tabs and allows individual removals", async () => {
  vi.useFakeTimers();
  const pick = vi.fn();
  response = () => ({ entries: [{ kind: "file", path: "one.ts" }, { kind: "file", path: "two.ts" }] });
  await render(<ReferencePicker session={session} open onOpenChange={vi.fn()} onPick={pick} />);
  await act(async () => { await vi.advanceTimersByTimeAsync(1); });
  await click("one.ts");
  await click("two.ts");
  await click("two.ts");
  await click(text.pickerSessions);
  await click(Array.from(document.querySelectorAll("button")).find((e) => e.textContent?.includes(second.title))!);
  expect(document.body.textContent).toContain("선택한 2개 추가");
  await click(Array.from(document.querySelectorAll("button")).find((e) => e.textContent?.endsWith("one.ts ×"))!);
  await click("선택한 1개 추가");
  expect(pick).toHaveBeenCalledTimes(1);
  expect(pick).toHaveBeenCalledWith(expect.objectContaining({ kind: "session", value: second.key }));
});

it("keeps the search and selection through a failed list and retry, including partial and oversized entries", async () => {
  vi.useFakeTimers();
  const pick = vi.fn();
  let retries = 0;
  response = ({ url }) => {
    if (!url.includes("mode=name")) return { entries: [{ kind: "file", path: "first.md", size: 37 }] };
    if (++retries === 1) return new Response("조회 중단", { status: 503 });
    return { matches: [{ path: "large.log", size: 262145 }, { path: "equal.log", size: 262144 }], truncated: true };
  };
  await render(<ReferencePicker session={session} open onOpenChange={vi.fn()} onPick={pick} />);
  await click("first.md");
  const search = get<HTMLInputElement>("input");
  await input(search, "log");
  expect(get('[role=status]').textContent).toContain("확인");
  expect(document.body.textContent).not.toContain(text.pickerNoFiles);
  await act(async () => { await vi.advanceTimersByTimeAsync(160); });
  expect(get('[role=alert]').textContent).toContain("조회 중단");
  expect(document.body.textContent).not.toContain(text.pickerNoFiles);
  await click("다시 시도");
  await act(async () => { await vi.advanceTimersByTimeAsync(160); });
  expect(search.value).toBe("log");
  expect(get<HTMLButtonElement>('[title="large.log"]').disabled).toBe(true);
  expect(get('[title="large.log"]').textContent).toContain("256 KiB 초과");
  expect(document.body.textContent).toContain("목록 일부");
  await click("equal.log");
  await click("선택한 2개 추가");
  expect(pick.mock.calls.map(([r]) => r.value)).toEqual(["first.md", "equal.log"]);
});

it("ignores a delayed failure after switching workspaces and distinguishes an empty list", async () => {
  const previous = pending<Response>();
  response = ({ url }) => url.includes("/old/") ? previous.promise : { entries: [] };
  await render(<ReferencePicker session={session} open onOpenChange={vi.fn()} onPick={vi.fn()} />);
  const select = get<HTMLSelectElement>("select");
  await act(async () => { select.value = "new"; select.dispatchEvent(new Event("change", { bubbles: true })); });
  await act(async () => previous.resolve(new Response("too late", { status: 503 })));
  expect(document.body.textContent).toContain(text.pickerNoFiles);
  expect(document.querySelector("[role=alert]")).toBeNull();
});

it("refuses a malformed list, and explains the exact source bytes in the card before consent", async () => {
  response = () => ({});
  await render(<ReferencePicker session={session} open onOpenChange={vi.fn()} onPick={vi.fn()} />);
  expect(get('[role=alert]').textContent).toContain("불러오지 못했습니다");
  const output = { ...request, kind: "session", value: second.key, sourceName: second.title, bytes: 262145, included: 262068, partial: true };
  response = () => ({ transfers: [{ ...request, items: [{ ...request, bytes: 45 }, output, { ...output, partial: false, bytes: 262144 }] }] });
  await render(<BoundaryTransfers session={session} />);
  const warning = get('[data-boundary="transfer"]').textContent;
  expect(warning).toContain("45바이트");
  expect(warning).toContain("앞 262,068바이트");
  expect(warning).toContain("마지막 답변 전체 · 262,144바이트");
  expect(warning).toContain("뒷부분을 생략");
  expect(writes()).toEqual([]);
});

it("counts a slash command with mixed files and sessions, releasing a slot immediately", async () => {
  const pick = vi.fn();
  response = () => ({ entries: [{ kind: "file", path: "one.ts" }] });
  const refs = Array.from({ length: 6 }, (_, i) => ({ kind: "file" as const, value: "a" + i }));
  await render(<ReferencePicker session={session} command existing={refs} open onOpenChange={vi.fn()} onPick={pick} />);
  await click("one.ts");
  expect(document.body.textContent).toContain("8/8개 (명령 포함) · 한도");
  await click(text.pickerSessions);
  const result = () => Array.from(document.querySelectorAll("button")).find((e) => e.textContent?.includes(second.title))!;
  expect(result().disabled).toBe(true);
  await click(Array.from(document.querySelectorAll("button")).find((e) => e.textContent?.endsWith("one.ts ×"))!);
  expect(result().disabled).toBe(false);
  await click(result());
  await click("선택한 1개 추가");
  expect(pick).toHaveBeenCalledWith(expect.objectContaining({ kind: "session", value: second.key }));
});
