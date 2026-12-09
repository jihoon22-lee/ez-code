import { describe, expect, it } from "vitest";
import {
  exitedCleanly,
  isEnded,
  nextActiveId,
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

  it("keeps the selection valid when several terminals are dismissed in one pass", () => {
    let list = [make("a", "exited", 0), make("b", "exited", 0), make("c", "running")];
    let active = "a";
    for (const id of ["a", "b"]) {
      active = nextActiveId(list, id, active);
      list = list.filter((t) => t.id !== id);
    }
    expect(list.map((t) => t.id)).toEqual(["c"]);
    expect(active).toBe("c");
  });
});
