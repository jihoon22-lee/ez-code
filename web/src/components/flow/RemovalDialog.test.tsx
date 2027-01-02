// @vitest-environment happy-dom
import { act } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { componentFixture, pending, project, provider, session, type Call } from "../../../tests/component-fixture";
import type { ProjectWorktree } from "../../lib/flow";
import type { Project } from "../../lib/types";
import type { ProjectRemoval, RemovalBlock } from "../../lib/wire.gen";
import { connectEventStream, disconnectEventStream, useAppStore } from "../../store/app-store";
import { editorBuffers } from "../../store/editor-buffers";
import { useToasts } from "../../store/toast-store";
import { getFocusedSessionKey, useUI } from "../../store/ui-store";
import { FlowDialogs } from "./FlowDialogs";

const team: Project = { ...project, workspaces: [...project.workspaces, { id: "t", host: "h", directory: "/topic", branch: "feat" }] };
const block = (over: Partial<RemovalBlock> = {}): RemovalBlock => ({ kind: "session", title: session.title, session: session.key, reason: "실행 중", ...over });
const removal = (over: Partial<ProjectRemoval> = {}): ProjectRemoval => ({ blocks: [], clears: [], grants: 0, ...over });
const done = () => new Response(null, { status: 204 });
const changed = (now: ProjectRemoval) =>
  Response.json({ message: "그사이 달라진 것이 있어 등록을 해제하지 않았습니다. 다시 확인하세요.", removal: now }, { status: 409, headers: { "Ez-Error": "removal-changed" } });

/** What the Daemon finds, and what it answers when that is confirmed. */
let look: () => unknown;
let end: () => unknown;
let other: (call: Call) => unknown;
const { render, button, click, calls, writes } = componentFixture((call) => {
  if (!call.url.startsWith("/api/projects/p/removal")) return other(call);
  return call.method === "POST" ? end() : look();
});
const ui = () => useUI.getState();
const dialog = () => document.querySelector("[role=dialog]");
const text = () => dialog()?.textContent ?? "";
const looks = () => calls.filter(({ url, method }) => method === "GET" && url.startsWith("/api/projects/p/removal")).length;
const toasts = () => useToasts.getState().items.map(({ title }) => title);
const pass = (ms = 400) => act(async () => { await vi.advanceTimersByTimeAsync(ms); });
const list = (projects: Project[]) => act(async () => useAppStore.setState({ projects }));

beforeEach(() => {
  vi.useFakeTimers();
  useAppStore.setState({ projects: [team] });
  look = () => removal();
  end = done;
  other = () => undefined;
});
afterEach(() => editorBuffers.retain(["outside-fixture"]));

async function open(workspace?: string) {
  ui().setFlowDialog({ kind: "removal", project: "p", workspace });
  await render(<FlowDialogs />);
  await pass();
}

describe("what holds it back", () => {
  it("tells all of it at once and leads to the session", async () => {
    look = () =>
      removal({
        blocks: [
          block({ reason: "실행 중 · 승인 요청 1개" }),
          block({ title: "", session: "fixture~gone", reason: "질문 1개" }),
          ...["a", "b", "c", "d"].map((name) => block({ kind: "worktree", title: `task/${name}`, session: undefined, reason: "정리하지 않은 Worktree" })),
          block({ kind: "unread", title: "예약", session: undefined, reason: "읽지 못했습니다." }),
        ],
        clears: [{ id: "schedule:1", kind: "schedule", title: "매일 점검" }],
      });
    await open();
    expect(text()).toContain("실행 중 · 승인 요청 1개");
    expect(text()).toContain("제목 없는 세션");
    expect(text()).toContain("정리하지 않은 Worktree 4개task/atask/btask/c외 1개");
    expect(text()).toContain("예약읽지 못했습니다.");
    // What would go along is told all the same.
    expect(text()).toContain("예약 1개를 지웁니다매일 점검");
    expect(button("등록 해제").disabled).toBe(true);
    await click("제목 없는 세션 Provider 보기");
    expect(ui()).toMatchObject({ flowDialog: null, mainView: "providers", providerShown: { id: "fixture" } });
    await open();
    await click("일정 점검 열기");
    expect(ui().flowDialog).toBeNull();
    expect(getFocusedSessionKey(ui())).toBe(session.key);
    expect(writes()).toHaveLength(0);
  });

  // Every reason of the Daemon that is not about a session (project_removal_look.go, native_work.go).
  it.each([
    ["command", "명령 실행 중", "running", "Provider를 멈추면 함께 끝납니다."],
    ["command", "에이전트가 끝난 뒤에도 실행 중입니다 (PID 7).", "stopped", "터미널에서 이 프로세스를 끝내세요."],
    ["provider", "시작하거나 멈추는 중입니다.", "stopping", ""],
    ["provider", "실행 상태를 확인하지 못했습니다.", "running", "Provider를 멈추면 해제할 수 있습니다."],
    ["provider", "어느 세션의 것인지 알 수 없는 입력 요청이 남아 있습니다.", "running", "Provider를 멈추면 해제할 수 있습니다."],
    ["provider", "연결하지 않은 Native 세션이 실행 중입니다.", "running", "Provider를 멈추면 해제할 수 있습니다."],
    ["provider", "이전에 실행한 프로세스가 끝났는지 확인하지 못했습니다 (PID 7 8).", "failed", "남은 프로세스를 끝내거나 Provider를 시작한 뒤 다시 확인하세요."],
  ] as const)("says how it ends: %s, %s (%s)", async (kind, reason, lifecycle, way) => {
    useAppStore.setState({ providers: [{ ...provider, lifecycle }] });
    look = () => removal({ blocks: [{ kind, title: kind === "command" ? "sleep 60" : provider.name, reason, provider: provider.id }] });
    await open();
    expect(text()).toContain(reason + way);
    await click("Local Provider 보기");
    expect(ui()).toMatchObject({ mainView: "providers", providerShown: { id: "fixture" } });
  });

  it("asks once for the trust in a Project above, and looks again after it is given", async () => {
    const above: Project = { ...project, id: "up", name: "상위", directory: "/", configTrusted: false, workspaces: [{ id: "u", host: "h", directory: "/" }] };
    useAppStore.setState({ projects: [team, above], features: ["project-trust-v1", "registration-controls-v1"], providers: [provider, { ...provider, id: "pi", name: "Pi", protocol: "pi-rpc" }] });
    const reason = "상위 프로젝트 ‘상위’의 설정을 신뢰해야 합니다.";
    look = () => removal({ blocks: [block({ kind: "trust", title: "Local", session: undefined, provider: "fixture", workspace: "w", reason }), block({ kind: "trust", title: "Pi", session: undefined, provider: "pi", workspace: "w", reason })] });
    await open();
    expect(document.querySelectorAll("[data-project-trust=parent]")).toHaveLength(1);
    expect(text()).toContain("Local, Pi에서 상위 프로젝트 ‘상위’의 설정 신뢰가 필요합니다");
    expect(text()).toContain("신뢰하거나 Provider를 멈추면 해제할 수 있습니다.");
    look = () => removal();
    other = ({ url, method }) => (method === "PATCH" && url === "/api/projects/up" ? { ...above, configTrusted: true } : undefined);
    await click("저장소 설정 신뢰");
    await pass(600);
    expect(writes()[0]).toMatchObject({ body: { configTrusted: true } });
    expect(document.querySelector("[data-project-trust]")).toBeNull();
    expect(button("등록 해제").disabled).toBe(false);
  });

  it("frees itself when the run is over", async () => {
    look = () => removal({ blocks: [block()] });
    await open();
    expect(button("등록 해제").disabled).toBe(true);
    look = () => removal();
    await act(async () => useAppStore.getState().upsertSession({ ...session, status: "running" }));
    await pass(600);
    expect(text()).not.toContain("먼저 끝내야 하는 것");
    expect(button("등록 해제").disabled).toBe(false);
  });

  it("lets a slow look end though things go on meanwhile, and follows it with another one", async () => {
    const slow = pending<unknown>();
    look = () => slow.promise;
    await open();
    expect(text()).toContain("확인하는 중…");
    for (const status of ["running", "idle", "running"] as const) {
      await act(async () => useAppStore.getState().upsertSession({ ...session, status }));
      await pass(1000);
    }
    expect(looks()).toBe(1);
    expect(calls[0]!.signal?.aborted).toBe(false);
    look = () => removal();
    await act(async () => slow.resolve(removal({ blocks: [block()] })));
    expect(text()).toContain("일정 점검실행 중");
    await pass(600);
    expect(looks()).toBe(2);
    expect(button("등록 해제").disabled).toBe(false);
  });

  it("looks again for what it depends on, and for nothing else", async () => {
    let stream!: EventTarget;
    vi.stubGlobal("EventSource", class extends EventTarget {
      static OPEN = 1;
      readyState = 1;
      constructor() { super(); stream = this; }
      close() { this.readyState = 2; }
    });
    connectEventStream([session.key]);
    const tell = async (type: string, data: unknown) => {
      await act(async () => { stream.dispatchEvent(new MessageEvent(type, { data: JSON.stringify(data) })); });
      await pass(600);
    };
    try {
      await open();
      expect(looks()).toBe(1);
      await tell("session", { ...session, key: "fixture~ses_2", project: "q", status: "running" });
      expect(looks()).toBe(1);
      const news: [string, unknown][] = [["queue", { session: session.key }], ["surface-forms", null], ["boundary", { project: "p" }], ["resync", null]];
      for (const [i, [type, data]] of news.entries()) {
        await tell(type, data);
        expect(looks(), type).toBe(i + 2);
      }
    } finally {
      disconnectEventStream();
    }
  });

  it("begins with what was just found", async () => {
    ui().setFlowDialog({ kind: "removal", project: "p", workspace: "t", look: removal({ blocks: [block()] }) });
    await render(<FlowDialogs />);
    expect(text()).toContain("일정 점검실행 중");
    expect(looks()).toBe(0);
  });

  it("goes to the Worktrees and comes back with a new look, also by way of putting one away", async () => {
    const tree: ProjectWorktree = { id: "0a1b2c3d4e", source: "w", workspace: "t", directory: "/topic", status: "ready", branch: "feat" };
    other = ({ url, method }) => (url === "/api/projects/p/worktrees" ? [tree] : url.endsWith("/review") ? { revision: "a".repeat(64), patch: "", applicable: true } : method === "POST" ? { directory: "/kept" } : undefined);
    look = () => removal({ blocks: [block({ kind: "worktree", title: "feat", session: undefined, reason: "정리하지 않은 Worktree" })] });
    await open();
    await click("Worktree 목록");
    await click("닫기");
    expect(text()).toContain("정리하지 않은 Worktree 1개");
    await click("Worktree 목록");
    await click("feat 정리");
    await click("정리");
    look = () => removal();
    await click(Array.from(dialog()!.querySelectorAll("button")).find((el) => el.textContent === "닫기")!);
    await pass();
    expect(ui().flowDialog).toEqual({ kind: "removal", project: "p" });
    expect(text()).not.toContain("정리하지 않은 Worktree");
    expect(button("등록 해제").disabled).toBe(false);
  });

  it("says that it could not look, keeps what it knew, and looks again", async () => {
    look = () => new Response("서버 오류", { status: 500 });
    await open();
    expect(text()).toContain("지금 상태를 확인하지 못했습니다. 서버 오류");
    expect(button("등록 해제").disabled).toBe(true);
    look = () => removal({ blocks: [block()] });
    await click("다시 확인");
    expect(text()).not.toContain("서버 오류");
    look = () => new Response("서버 오류", { status: 500 });
    await click("다시 확인");
    expect(text()).toContain("서버 오류");
    expect(text()).toContain("일정 점검실행 중");
    expect(button("등록 해제").disabled).toBe(true);
    look = () => pending<unknown>().promise;
    await click("다시 확인");
    await click("확인하는 중…"); // It looks already.
    expect(looks()).toBe(4);
  });
});

describe("what goes along", () => {
  it("is named, and only what was shown goes", async () => {
    editorBuffers.select("t", "changed.ts");
    editorBuffers.loaded("t", { path: "changed.ts", content: "old", size: 3 });
    editorBuffers.edit("t", "changed.ts", "new");
    // Of another Project.
    editorBuffers.select("x", "other.ts");
    editorBuffers.loaded("x", { path: "other.ts", content: "old", size: 3 });
    editorBuffers.edit("x", "other.ts", "new");
    look = () =>
      removal({
        clears: [
          { id: "schedule:1", kind: "schedule", title: "매일 점검" },
          { id: "prompt:2", kind: "prompt", title: "이어서 해 줘" },
          { id: "terminal:3", kind: "terminal", title: "/fixture" },
          { id: "terminal:4", kind: "terminal", title: "/fixture" },
          { id: "run:5", kind: "run", title: "시험" },
        ],
        grants: 2,
      });
    ui().openProjectSettings("p", "remove");
    await open();
    expect(text()).toContain("예약 1개를 지웁니다매일 점검보내지 않은 메시지 1개를 지웁니다이어서 해 줘터미널 2개를 닫습니다/fixture실행 중인 명령 1개를 멈춥니다시험");
    expect(text()).toContain("저장하지 않은 수정 1개를 버립니다changed.ts (feat · topic)");
    expect(text()).toContain("다른 프로젝트를 쓰도록 한 허락 2건을 지웁니다");
    expect(text()).toContain("저장소 설정의 신뢰와 등록한 명령 등 이 프로젝트의 설정을 지웁니다");
    await click("등록 해제");
    expect(writes()).toHaveLength(1);
    expect(writes()[0]).toMatchObject({ url: "/api/projects/p/removal", method: "POST", body: { workspace: "", clear: ["schedule:1", "prompt:2", "terminal:3", "terminal:4", "run:5"] } });
    expect(ui()).toMatchObject({ flowDialog: null, mainView: "overview" });
    expect(toasts()).toEqual(['"팀 노트" 등록을 해제했습니다']);
  });

  it("is told anew when it changed meanwhile, and goes only after another press", async () => {
    await open();
    end = () => changed(removal({ clears: [{ id: "terminal:9", kind: "terminal", title: "/fixture" }] }));
    await click("등록 해제");
    expect(text()).toContain("그사이 달라진 것이 있어 등록을 해제하지 않았습니다.");
    expect(text()).toContain("터미널 1개를 닫습니다");
    end = done;
    // The second click of a double click is none to what it did not see.
    await click("등록 해제");
    expect(writes()).toHaveLength(1);
    await pass();
    await click("등록 해제");
    expect(writes().at(-1)).toMatchObject({ body: { clear: ["terminal:9"] } });
    expect(ui().flowDialog).toBeNull();
  });

  it("is nothing for a folder without any of it, and the settings it is in stay open", async () => {
    ui().openProjectSettings("p", "paths");
    await open("t");
    expect(looks()).toBe(1);
    expect(calls[0]!.url).toBe("/api/projects/p/removal?workspace=t");
    expect(text()).toContain("작업 경로 연결 해제팀 노트 · feat · topic");
    expect(text()).not.toContain("연결을 해제하면");
    await click("연결 해제");
    expect(writes()[0]).toMatchObject({ url: "/api/projects/p/removal", body: { workspace: "t", clear: [] } });
    expect(ui()).toMatchObject({ flowDialog: null, mainView: "project" });
    expect(toasts()).toEqual(["작업 경로의 연결을 해제했습니다"]);
  });
});

describe("the end of it", () => {
  it("leaves only the settings of what is gone", async () => {
    useAppStore.setState({ projects: [team, { ...project, id: "q", name: "다른 프로젝트", workspaces: [] }] });
    for (const show of [() => ui().openUsage(), () => ui().openProjectSettings("q")]) {
      show();
      const { mainView, projectShown } = ui();
      await open();
      await click("등록 해제");
      expect(ui()).toMatchObject({ flowDialog: null, mainView, projectShown });
    }
    expect(toasts()).toHaveLength(2);
  });

  it.each([
    ["is there", done],
    ["got lost", () => { throw new TypeError("network"); }],
  ])("is said once when the list loses the Project before the answer %s", async (_, then) => {
    const answer = pending<void>();
    end = () => answer.promise.then(then);
    await open();
    await click("등록 해제");
    await click("해제하는 중…"); // Once is enough.
    expect(writes()).toHaveLength(1);
    await click("닫기"); // It is on its way.
    expect(ui().flowDialog).not.toBeNull();
    await list([]);
    expect(ui().flowDialog).toBeNull();
    expect(toasts()).toEqual([]);
    await act(async () => answer.resolve());
    expect(toasts()).toEqual(['"팀 노트" 등록을 해제했습니다']);
  });

  it("is not known without an answer, until the list tells", async () => {
    end = () => Promise.reject(new TypeError("network"));
    await open();
    await click("등록 해제");
    expect(text()).toContain("응답을 받지 못했습니다. 등록이 해제되면 이 창이 닫힙니다.");
    expect(toasts()).toEqual([]);
    expect(looks()).toBe(2);
    await list([]);
    expect(ui().flowDialog).toBeNull();
    expect(toasts()).toEqual(['"팀 노트" 등록을 해제했습니다']);
  });

  it("is there already when another browser was first", async () => {
    await open();
    end = () => new Response("404 page not found", { status: 404 });
    await click("등록 해제");
    expect(ui().flowDialog).toBeNull();
    expect(toasts()).toHaveLength(1);
  });

  it("says why not, and looks again", async () => {
    await open();
    end = () => new Response("터미널을 닫지 못해 등록을 해제하지 않았습니다.", { status: 409 });
    await click("등록 해제");
    expect(text()).toContain("터미널을 닫지 못해 등록을 해제하지 않았습니다.");
    expect(looks()).toBe(2);
    expect(button("등록 해제").disabled).toBe(false);
  });

  it("closes without a word when somebody else takes the Project off", async () => {
    look = () => removal({ blocks: [block()] });
    await open();
    await list([]);
    expect(ui().flowDialog).toBeNull();
    expect(toasts()).toEqual([]);
  });
});
