import { describe, expect, it } from "vitest";
import { ALWAYS_CONFIRM_DELAY_MS, alwaysGrantAllowed, alwaysScope, permissionHotkey } from "./permission-hotkeys";

const all = ["once", "always", "reject"];

describe("permission hotkeys", () => {
  it("maps Y and N to replies and A only to arming the confirmation", () => {
    expect(permissionHotkey({ key: "y" }, all, false)).toEqual({ kind: "reply", decision: "once" });
    expect(permissionHotkey({ key: "N" }, all, false)).toEqual({ kind: "reply", decision: "reject" });
    expect(permissionHotkey({ key: "a" }, all, false)).toEqual({ kind: "arm-always" });
  });

  it("ignores held keys", () => {
    for (const key of ["y", "a", "n"]) expect(permissionHotkey({ key, repeat: true }, all, false)).toBeNull();
  });

  it("never grants always from a second A, only Escape cancels while armed", () => {
    expect(permissionHotkey({ key: "a" }, all, true)).toBeNull();
    expect(permissionHotkey({ key: "y" }, all, true)).toBeNull();
    expect(permissionHotkey({ key: "Enter" }, all, true)).toBeNull();
    expect(permissionHotkey({ key: "Escape" }, all, true)).toEqual({ kind: "cancel-always" });
  });

  it("respects offered decisions and modifiers", () => {
    expect(permissionHotkey({ key: "a" }, ["once", "reject"], false)).toBeNull();
    expect(permissionHotkey({ key: "y", ctrlKey: true }, all, false)).toBeNull();
    expect(permissionHotkey({ key: "y", isComposing: true }, all, false)).toBeNull();
  });

  it("maps S to this session only on a request that offers it", () => {
    const boundary = ["once", "session", "reject"];
    expect(permissionHotkey({ key: "s" }, boundary, false)).toEqual({ kind: "reply", decision: "session" });
    expect(permissionHotkey({ key: "S" }, boundary, false)).toEqual({ kind: "reply", decision: "session" });
    expect(permissionHotkey({ key: "s" }, all, false)).toBeNull();
    expect(permissionHotkey({ key: "s", repeat: true }, boundary, false)).toBeNull();
    // A boundary request never offers "always": A does nothing there.
    expect(permissionHotkey({ key: "a" }, boundary, false)).toBeNull();
  });

  it("answers with A where the card itself says what is remembered", () => {
    expect(permissionHotkey({ key: "a" }, ["access", "once", "reject"], false)).toEqual({ kind: "reply", decision: "access" });
    expect(permissionHotkey({ key: "A" }, ["unknown", "once", "reject"], false)).toEqual({ kind: "reply", decision: "unknown" });
    expect(permissionHotkey({ key: "a", repeat: true }, ["access"], false)).toBeNull();
  });

  it("names the saved scope, falling back to the request's resources", () => {
    expect(alwaysScope({ saveResources: ["git *"], resources: ["git status"] })).toEqual(["git *"]);
    expect(alwaysScope({ saveResources: [], resources: ["git status"] })).toEqual(["git status"]);
  });

  it("grants only on a fresh, separate activation after arming", () => {
    expect(alwaysGrantAllowed(0)).toBe(false);
    expect(alwaysGrantAllowed(ALWAYS_CONFIRM_DELAY_MS - 1)).toBe(false);
    expect(alwaysGrantAllowed(ALWAYS_CONFIRM_DELAY_MS)).toBe(true);
    expect(alwaysGrantAllowed(5000, true)).toBe(false);
  });
});
