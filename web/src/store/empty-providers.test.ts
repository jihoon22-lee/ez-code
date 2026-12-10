import { describe, expect, it } from "vitest";
import type { Provider } from "../lib/types";
import { createEmptyProviderWatch, EMPTY_PROVIDER_GRACE_MS } from "./empty-providers";

const up = (id: string, epoch = "e1") => ({ id, epoch, lifecycle: "running", health: { api: true } }) as Provider;
const none = new Set<string>();
const GRACE = EMPTY_PROVIDER_GRACE_MS;

describe("createEmptyProviderWatch", () => {
  it("settles a provider that is up and has listed nothing for the whole grace period", () => {
    const watch = createEmptyProviderWatch();
    expect(watch.observe([up("a"), up("b")], new Set(["a"]), 1000)).toEqual(new Set());
    expect(watch.observe([up("a"), up("b")], new Set(["a"]), 1000 + GRACE - 1)).toEqual(new Set());
    expect(watch.observe([up("a"), up("b")], new Set(["a"]), 1000 + GRACE)).toEqual(new Set(["b"]));
  });

  it("never settles a provider that is not up or whose API does not answer", () => {
    const watch = createEmptyProviderWatch();
    const providers = [
      { ...up("a"), lifecycle: "starting" },
      { ...up("b"), health: { api: false } },
      { ...up("c"), lifecycle: "failed" },
      { id: "d" },
    ] as Provider[];
    watch.observe(providers, none, 0);
    expect(watch.observe(providers, none, GRACE * 10)).toEqual(new Set());
  });

  it("starts the wait again when the provider lists a session, goes down or restarts", () => {
    const watch = createEmptyProviderWatch();
    watch.observe([up("a")], none, 0);
    // It listed a session in between.
    watch.observe([up("a")], new Set(["a"]), GRACE - 10);
    expect(watch.observe([up("a")], none, GRACE)).toEqual(new Set());
    expect(watch.observe([up("a")], none, GRACE * 2)).toEqual(new Set(["a"]));
    // It went down in between.
    watch.observe([{ ...up("a"), lifecycle: "restarting" } as Provider], none, GRACE * 2 + 1);
    expect(watch.observe([up("a")], none, GRACE * 2 + 2)).toEqual(new Set());
    // A restart between two looks shows as a new epoch.
    watch.observe([up("a", "e1")], none, GRACE * 4);
    expect(watch.observe([up("a", "e2")], none, GRACE * 5 + 5)).toEqual(new Set());
    expect(watch.observe([up("a", "e2")], none, GRACE * 6 + 5)).toEqual(new Set(["a"]));
  });

  it("forgets a provider that is no longer registered", () => {
    const watch = createEmptyProviderWatch();
    watch.observe([up("a")], none, 0);
    watch.observe([], none, 10);
    expect(watch.observe([up("a")], none, GRACE)).toEqual(new Set());
  });
});
