import { describe, expect, it } from "vitest";
import { selectSessionStores } from "./session-storage";
import { forgetRemovedSessions, noteSessionRemoved, providerOfSessionKey, sessionSurvival } from "./removed-sessions";

describe("sessionSurvival", () => {
  it("reads the provider from a session key", () => {
    expect(providerOfSessionKey("pv~ses_1")).toBe("pv");
    expect(providerOfSessionKey("pv~a~b")).toBe("pv");
    expect(providerOfSessionKey("no-provider")).toBe("");
  });

  it("keeps deletion evidence scoped when another store reports or restores the same key", () => {
    const key = "provider~reused";
    const first = [{ id: "provider" }];
    const second = [{ id: "provider", storageScope: "a".repeat(64) }];
    const stillLoading = () => sessionSurvival([], ["provider"])(key);
    try {
      selectSessionStores(second);
      noteSessionRemoved(key);
      expect(stillLoading()).toBe(false);
      selectSessionStores(first);
      expect(stillLoading()).toBe(true);
      forgetRemovedSessions([key]);
      selectSessionStores(second);
      expect(stillLoading()).toBe(false);
    } finally {
      selectSessionStores(second);
      forgetRemovedSessions([key]);
      selectSessionStores(first);
    }
  });

  it("keeps a key in the snapshot", () => {
    expect(sessionSurvival(["a~1"], [])("a~1")).toBe(true);
  });

  it("keeps a missing key while its registered provider has listed nothing", () => {
    const survives = sessionSurvival(["a~1"], ["a", "b"]);
    expect(survives("b~1")).toBe(true);
    expect(sessionSurvival([], ["a", "b"])("a~9")).toBe(true);
  });

  it("drops a missing key whose provider listed other sessions, or is not registered", () => {
    const survives = sessionSurvival(["a~1"], ["a", "b"]);
    expect(survives("a~2")).toBe(false);
    expect(survives("c~1")).toBe(false);
    expect(survives("no-provider")).toBe(false);
  });

  it("drops a key the Daemon reported removed even when its provider has no rows, until it is seen again", () => {
    noteSessionRemoved("b~gone");
    expect(sessionSurvival(["a~1"], ["a", "b"])("b~gone")).toBe(false);
    expect(sessionSurvival(["a~1", "b~gone"], ["a", "b"])("b~gone")).toBe(true);
    forgetRemovedSessions(["b~gone"]);
    expect(sessionSurvival(["a~1"], ["a", "b"])("b~gone")).toBe(true);
  });
});
