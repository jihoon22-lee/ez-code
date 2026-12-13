import { shouldRetryAtRoot } from "./terminal-state";
import { describe, expect, it } from "vitest";
import {
  autoDismissTargets,
  closeNeedsConfirm,
  closeOthersDescription,
  closeTerminalDescription,
  canRunInTerminal,
  dismissFailureAction,
  exitedCleanly,
  initialStreamLink,
  isEnded,
  keepTabsOnListFailure,
  latestRequests,
  nextActiveId,
  removeTerminal,
  replaceTerminals,
  resurfaceFailed,
  STREAM_RETRY_LIMIT,
  STREAM_RETRY_MAX_MS,
  streamLost,
  streamOpened,
  streamReconnect,
  type StreamLink,
  terminalDotClass,
  terminalPhase,
  terminalStatusLabel,
  visibleTerminals,
  type TerminalRecord,
} from "./terminal-state";

const make = (id: string, status: string, exitCode?: number): TerminalRecord => ({ id, workspace: "w", status, exitCode });

describe("terminal state", () => {
  it("separates closing and failed from running", () => {
    expect(terminalPhase(make("a", "running"))).toBe("running");
    expect(terminalPhase(make("a", "closing"))).toBe("closing");
    expect(terminalPhase(make("a", "failed"))).toBe("failed");
    expect(terminalPhase(make("a", "exited", 0))).toBe("exited");
    expect(terminalDotClass(make("a", "closing"))).not.toBe(terminalDotClass(make("a", "running")));
    expect(terminalDotClass(make("a", "failed"))).toBe("bg-danger");
    expect(terminalStatusLabel(make("a", "closing"))).toBe("닫는 중");
  });

  it("closes automatically only after a clean exit", () => {
    expect(exitedCleanly(make("a", "exited", 0))).toBe(true);
    expect(exitedCleanly(make("a", "exited", 3))).toBe(false);
    expect(exitedCleanly(make("a", "exited"))).toBe(false);
    expect(exitedCleanly(make("a", "failed"))).toBe(false);
    expect(exitedCleanly(make("a", "running"))).toBe(false);
    expect(terminalStatusLabel(make("a", "exited", 3))).toBe("종료됨 (코드 3)");
    expect(isEnded(make("a", "failed"))).toBe(true);
    expect(isEnded(make("a", "closing"))).toBe(false);
  });

  it("hides dismissed terminals that an old Daemon still lists", () => {
    const list = [make("a", "exited", 0), make("b", "running")];
    expect(visibleTerminals(list, new Set(["a"])).map((t) => t.id)).toEqual(["b"]);
    expect(visibleTerminals(list, new Set()).map((t) => t.id)).toEqual(["a", "b"]);
  });

  it("selects a neighbouring tab when the active one closes", () => {
    const list = [make("a", "running"), make("b", "running"), make("c", "running")];
    expect(nextActiveId(list, "b", "b")).toBe("c");
    expect(nextActiveId(list, "c", "c")).toBe("b");
    expect(nextActiveId(list, "a", "c")).toBe("c");
    expect(nextActiveId([make("a", "running")], "a", "a")).toBe("");
  });

  it("keeps closed tabs gone when several dismissals are applied to the previous view", () => {
    const start = { terminals: [make("a", "exited", 0), make("b", "exited", 0), make("c", "running")], activeId: "a" };
    // React applies queued updaters one after another on the latest state.
    const end = ["a", "b"].map((id) => (view: typeof start) => removeTerminal(view, id)).reduce((view, update) => update(view), start);
    expect(end.terminals.map((t) => t.id)).toEqual(["c"]);
    expect(end.activeId).toBe("c");
    // Re-applying a removal to a list that already lacks the tab must not re-add it.
    expect(removeTerminal(end, "a").terminals.map((t) => t.id)).toEqual(["c"]);
  });

  it("keeps or repairs the active tab when the list is replaced", () => {
    const view = { terminals: [make("a", "running")], activeId: "a" };
    expect(replaceTerminals(view, [make("b", "running"), make("a", "running")]).activeId).toBe("a");
    expect(replaceTerminals(view, [make("b", "running")]).activeId).toBe("b");
    expect(replaceTerminals(view, []).activeId).toBe("");
  });

  it("attempts an automatic dismissal only once", () => {
    const list = [make("a", "exited", 0), make("b", "exited", 3), make("c", "running")];
    const dismissed = new Set<string>();
    expect(autoDismissTargets(list, dismissed)).toEqual(["a"]);
    dismissed.add("a"); // the panel records the attempt before sending DELETE
    expect(autoDismissTargets(list, dismissed)).toEqual([]);
    expect(dismissFailureAction("auto", 503)).toBe("keep");
    expect(dismissFailureAction("auto", 0)).toBe("keep");
    expect(dismissFailureAction("auto", 404)).toBe("refetch");
    expect(dismissFailureAction("auto", 409)).toBe("rollback");
    expect(dismissFailureAction("user", 503)).toBe("rollback");
    expect(dismissFailureAction("user", 404)).toBe("refetch");
  });

  it("shows a failed terminal again even if it was dismissed", () => {
    const dismissed = new Set(["a", "b"]);
    const list = [make("a", "failed"), make("b", "exited", 0), make("c", "running")];
    expect(resurfaceFailed(list, dismissed).map((t) => t.id)).toEqual(["a", "c"]);
    expect(dismissed.has("a")).toBe(false);
    expect(dismissed.has("b")).toBe(true);
  });

  it("does not treat an ended, closing or failed active tab as a usable run target", () => {
    const list = [make("run", "running"), make("end", "exited", 3), make("close", "closing"), make("fail", "failed")];
    expect(canRunInTerminal(list, "run")).toBe(true);
    for (const id of ["end", "close", "fail", "missing", ""]) expect(canRunInTerminal(list, id)).toBe(false);
  });
});

describe("shouldRetryAtRoot", () => {
  const gone = { status: 404, message: "터미널을 열 폴더를 찾을 수 없습니다." };
  it("retries only when the Daemon says the folder is gone", () => {
    expect(shouldRetryAtRoot("src/a", gone)).toBe(true);
  });
  it("retries when the Daemon no longer accepts the folder (400, e.g. it became a symlink)", () => {
    expect(shouldRetryAtRoot("src/a", { status: 400, message: "터미널을 열 폴더를 확인하세요." })).toBe(true);
  });
  it("never retries a bare 404 (unknown workspace or session) or other refusals", () => {
    expect(shouldRetryAtRoot("src/a", { status: 404, message: "404 page not found" })).toBe(false);
    expect(shouldRetryAtRoot("src/a", { status: 400, message: "요청 형식을 확인하세요." })).toBe(false);
    expect(shouldRetryAtRoot("src/a", { status: 409, message: "터미널을 열 폴더를 찾을 수 없습니다." })).toBe(false);
    expect(shouldRetryAtRoot("src/a", new Error("network"))).toBe(false);
    expect(shouldRetryAtRoot("src/a", undefined)).toBe(false);
  });
  it("has nothing to retry without a folder", () => {
    expect(shouldRetryAtRoot("", gone)).toBe(false);
  });
  it("goes by the Daemon's code when there is one, whatever the sentence says", () => {
    // The sentence may be reworded; the code is what names the refusal.
    expect(shouldRetryAtRoot("src/a", { status: 404, message: "그 폴더가 없습니다.", code: "terminal-directory-missing" })).toBe(true);
    expect(shouldRetryAtRoot("src/a", { status: 400, message: "그 폴더로는 열 수 없습니다.", code: "terminal-directory-invalid" })).toBe(true);
    // Another refusal that happens to hold the old sentence is not this one.
    expect(shouldRetryAtRoot("src/a", { status: 404, message: "터미널을 열 폴더를 찾을 수 없습니다.", code: "update-held" })).toBe(false);
    expect(shouldRetryAtRoot("", { status: 404, message: "", code: "terminal-directory-missing" })).toBe(false);
  });
});

describe("closeOthersDescription", () => {
  const t = (id: string, status: string): TerminalRecord => ({ id, workspace: "w", status });
  const all = [t("a", "running"), t("b", "running"), t("c", "exited"), t("d", "running")];
  it("names the running terminals and what ends", () => {
    expect(closeOthersDescription(all, [all[1], all[3]])).toBe("터미널 2, 4에서 실행 중인 작업(서버, 빌드 등)이 끝납니다.");
  });
  it("mentions ended terminals only when running ones are closed too", () => {
    expect(closeOthersDescription(all, [all[1], all[2]])).toMatch(/종료된 터미널 1개도 함께/);
    expect(closeOthersDescription(all, [all[2]])).toBe("종료된 터미널 1개를 닫습니다.");
  });
});

describe("latestRequests", () => {
  // Observed order: the panel is shown and reloads its list (answered before the
  // Daemon created the terminal), the creation reloads again and selects the new
  // terminal, then the first, older answer arrives.
  it("drops a list answer that arrives after a newer request was made", () => {
    const lists = latestRequests();
    const shown = lists.begin();
    const afterCreate = lists.begin();
    let view = { terminals: [make("old", "running")], activeId: "old" };
    expect(lists.isLatest(afterCreate)).toBe(true);
    view = { ...replaceTerminals(view, [make("new", "running"), make("old", "running")]), activeId: "new" };
    expect(lists.isLatest(shown)).toBe(false);
    if (lists.isLatest(shown)) view = replaceTerminals(view, [make("old", "running")]);
    expect(view.terminals.map((t) => t.id)).toEqual(["new", "old"]);
    expect(view.activeId).toBe("new");
  });

  it("keeps each answer when requests do not overlap, and counts per panel", () => {
    const a = latestRequests();
    const b = latestRequests();
    const one = a.begin();
    expect(a.isLatest(one)).toBe(true);
    const two = a.begin();
    expect(a.isLatest(two)).toBe(true);
    expect(b.isLatest(b.begin())).toBe(true);
    expect(a.isLatest(two)).toBe(true);
  });
});

describe("closing one terminal", () => {
  it("asks before a running shell is closed, and only then", () => {
    // A shell at its prompt is running too: closing it ends whatever it holds.
    expect(closeNeedsConfirm(make("a", "running"))).toBe(true);
    // An ended or failed tab has nothing left to lose and disappears at once.
    expect(closeNeedsConfirm(make("a", "exited", 3))).toBe(false);
    expect(closeNeedsConfirm(make("a", "exited", 0))).toBe(false);
    expect(closeNeedsConfirm(make("a", "failed"))).toBe(false);
    // Already being closed: the request is the same one again.
    expect(closeNeedsConfirm(make("a", "closing"))).toBe(false);
    expect(closeNeedsConfirm(undefined)).toBe(false);
  });

  it("names the terminal and its folder in the confirmation", () => {
    expect(closeTerminalDescription(2)).toBe("터미널 2에서 실행 중인 작업(서버, 빌드 등)이 끝납니다.");
    expect(closeTerminalDescription(1, "web/src")).toBe("터미널 1 (web/src)에서 실행 중인 작업(서버, 빌드 등)이 끝납니다.");
    expect(closeTerminalDescription(1, "")).toBe("터미널 1에서 실행 중인 작업(서버, 빌드 등)이 끝납니다.");
  });
});

describe("terminal output stream", () => {
  const live: StreamLink = streamOpened(initialStreamLink);

  it("starts on a WebSocket and remembers that one has opened", () => {
    expect(initialStreamLink).toEqual({ transport: "ws", failures: 0, wsWorked: false });
    expect(live).toEqual({ transport: "ws", failures: 0, wsWorked: true });
  });

  it("retries again when a retry fails without ever opening", () => {
    // The Gateway restarts and takes longer than the first retry: every attempt
    // fails before it opens. Each failure must schedule the next one.
    let link = live;
    const delays: number[] = [];
    for (let i = 0; i < STREAM_RETRY_LIMIT; i++) {
      const step = streamLost(link);
      expect(step.kind).toBe("retry");
      if (step.kind !== "retry") return;
      expect(step.link.transport).toBe("ws");
      delays.push(step.delayMs);
      link = step.link;
    }
    expect(delays.slice(0, 5)).toEqual([1000, 2000, 4000, 8000, STREAM_RETRY_MAX_MS]);
    expect(Math.max(...delays)).toBe(STREAM_RETRY_MAX_MS);
    // Long enough for a Gateway restart, and bounded.
    expect(delays.reduce((a, b) => a + b, 0)).toBeGreaterThan(60000);
    expect(streamLost(link).kind).toBe("give-up");
  });

  it("counts from zero again once the stream is back", () => {
    let link = live;
    for (let i = 0; i < 4; i++) {
      const step = streamLost(link);
      link = step.link;
    }
    expect(link.failures).toBe(4);
    link = streamOpened(link);
    expect(link.failures).toBe(0);
    const next = streamLost(link);
    expect(next).toMatchObject({ kind: "retry", delayMs: 1000 });
  });

  it("falls back to SSE at once when the first WebSocket never opens", () => {
    const step = streamLost(initialStreamLink);
    expect(step).toEqual({ kind: "retry", delayMs: 0, link: { transport: "sse", failures: 1, wsWorked: false } });
  });

  it("alternates the two transports with a growing delay while neither opens", () => {
    let link = initialStreamLink;
    const seen: [string, number][] = [];
    for (let i = 0; i < 5; i++) {
      const step = streamLost(link);
      if (step.kind !== "retry") break;
      seen.push([step.link.transport, step.delayMs]);
      link = step.link;
    }
    expect(seen).toEqual([["sse", 0], ["ws", 2000], ["sse", 4000], ["ws", 8000], ["sse", STREAM_RETRY_MAX_MS]]);
  });

  it("stays on SSE retries until a WebSocket opens, then keeps to WebSockets", () => {
    // Behind a proxy without WebSockets: SSE is what works.
    let link = streamOpened(streamLost(initialStreamLink).link);
    expect(link).toEqual({ transport: "sse", failures: 0, wsWorked: false });
    const back = streamLost(link);
    expect(back).toMatchObject({ kind: "retry", delayMs: 1000, link: { transport: "ws" } });
    link = streamOpened(back.link);
    expect(link.wsWorked).toBe(true);
    expect(streamLost(link).link.transport).toBe("ws");
  });

  it("starts over when the user reconnects by hand", () => {
    let link = live;
    for (let i = 0; i <= STREAM_RETRY_LIMIT; i++) link = streamLost(link).link;
    expect(streamLost(link).kind).toBe("give-up");
    link = streamReconnect(link);
    expect(link).toEqual({ transport: "ws", failures: 0, wsWorked: true });
    expect(streamLost(link).kind).toBe("retry");
  });

  it("keeps the tabs when the terminal list cannot be reached", () => {
    // Gateway or Daemon unreachable: the shells are most likely still there.
    expect(keepTabsOnListFailure(0)).toBe(true);
    expect(keepTabsOnListFailure(502)).toBe(true);
    expect(keepTabsOnListFailure(503)).toBe(true);
    // The Daemon answered: the workspace (or the session) is gone.
    expect(keepTabsOnListFailure(404)).toBe(false);
    expect(keepTabsOnListFailure(401)).toBe(false);
  });
});
