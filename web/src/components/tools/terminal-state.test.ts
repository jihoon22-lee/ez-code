import { shouldRetryAtRoot } from "./terminal-state";
import { describe, expect, it } from "vitest";
import {
  autoDismissTargets,
  closeOthersDescription,
  canRunInTerminal,
  dismissFailureAction,
  exitedCleanly,
  isEnded,
  nextActiveId,
  removeTerminal,
  replaceTerminals,
  resurfaceFailed,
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
