// @vitest-environment happy-dom
import { beforeEach, expect, it, vi } from "vitest";
import { componentFixture, pending, project, provider, session } from "../../tests/component-fixture";
import type { StateSnapshot } from "../lib/types";
import { useAppStore } from "./app-store";
import { startInitialView } from "./initial-view";
import { parseRoute } from "./route";
import { statusSurface } from "./scoped-surfaces";
import { useUI } from "./ui-store";

// The history itself has its own tests (navigation.test.ts). Here: when it starts, and on which screen.
const startedOn = vi.hoisted(() => [] as string[]);
vi.mock("./navigation", async (original) => ({
  ...(await original<typeof import("./navigation")>()),
  startNavigation: () => startedOn.push(useUI.getState().mainView),
}));

const child = { ...session, native: "child", key: "fixture~child", parentNative: session.native };
const snapshot: StateSnapshot = {
  generation: "g", providers: [provider], projects: [project], sessions: [session, child],
  features: ["scoped-surfaces-v1"],
};
let read: () => unknown;
const { calls } = componentFixture(({ url }) => {
  if (url === "/api/state") return read();
  if (url === "/api/attention") return { items: [] };
  if (url === "/api/surfaces/status") return { fixture: "ready" };
});
const statusReads = () => calls.filter((req) => req.url === "/api/surfaces/status");
const load = vi.fn(async () => ({}));
beforeEach(() => {
  useAppStore.setState({ authState: "checking", sessions: [], sessionsByKey: {}, projects: [] });
  useUI.setState({ mainView: "overview" });
  load.mockClear();
  startedOn.length = 0;
  read = () => snapshot;
});
const asked = (query: string) => parseRoute("http://localhost/" + query);

it("warms only local workspace code until authentication and resolves a link once in its parent's tab", async () => {
  read = () => new Response(null, { status: 401 });
  await startInitialView(load, asked("?session=" + child.key));
  expect(load).toHaveBeenCalledOnce();
  expect(useAppStore.getState().authState).toBe("unauthenticated");
  expect(calls.map((r) => r.url)).toEqual(["/api/state"]);
  expect(useUI.getState().mainView).toBe("overview");
  expect(startedOn).toEqual([]);
  read = () => snapshot;
  await useAppStore.getState().bootstrap();
  const { layout, mainView } = useUI.getState();
  expect(mainView).toBe("session");
  expect(layout.left.active).toBe(session.key);
  expect(layout.views[session.key]).toBe(child.key);
  expect(statusReads()).toHaveLength(0);
  useUI.getState().openOverview();
  await useAppStore.getState().bootstrap();
  expect(useUI.getState().mainView).toBe("overview");
  expect(startedOn).toEqual(["session"]);
});

it("opens the screen of the address instead of the stored session, and only that", async () => {
  useUI.getState().openSession(session.key);
  await startInitialView(load, asked("?view=work&tab=calendar"));
  expect(useUI.getState()).toMatchObject({ mainView: "work", workTab: "calendar" });
  expect(load).not.toHaveBeenCalled();
  expect(startedOn).toEqual(["work"]);
});

it("keeps the stored screen for an address that names none", async () => {
  useUI.getState().openSession(session.key);
  await startInitialView(load, asked("?view=later&x=1"));
  expect(useUI.getState().mainView).toBe("session");
  expect(startedOn).toEqual(["session"]);
});

it("shares the first overview request with the status card and never reads a disabled feature", async () => {
  const state = pending<StateSnapshot>();
  read = () => state.promise;
  const ready = startInitialView(load);
  expect(statusReads()).toHaveLength(0);
  state.resolve(snapshot);
  await ready;
  expect(load).not.toHaveBeenCalled();
  expect(statusReads()).toHaveLength(1);
  const stop = statusSurface.subscribe("status", () => {});
  expect(statusReads()).toHaveLength(1);
  stop();
  useAppStore.setState({ authState: "checking" });
  read = () => ({ ...snapshot, features: [] });
  await startInitialView(load);
  expect(statusReads()).toHaveLength(1);
});

it("recovers a saved session after a transient failure without losing the restore target", async () => {
  useUI.getState().openSession(session.key);
  read = () => new Response(null, { status: 503 });
  await startInitialView(load);
  expect(useAppStore.getState().bootstrapError).toBeTruthy();
  expect(load).toHaveBeenCalledOnce();
  read = () => snapshot;
  await useAppStore.getState().bootstrap();
  expect(useUI.getState().layout.left.active).toBe(session.key);
  expect(statusReads()).toHaveLength(0);
});

it("drops only the missing draft project before selecting the overview", async () => {
  useUI.setState({ mainView: "draft", draftProjectId: "gone", draftWorkspaceId: "removed" });
  await startInitialView(load);
  expect(useUI.getState()).toMatchObject({ mainView: "overview", draftProjectId: "", draftWorkspaceId: "" });
  expect(statusReads()).toHaveLength(1);
});

it("reuses identical lists across REST and stream and reads changed values with equal IDs and timestamps", () => {
  const { applySnapshot } = useAppStore.getState();
  applySnapshot(snapshot);
  const original = useAppStore.getState();
  applySnapshot(structuredClone(snapshot));
  for (const field of ["sessions", "sessionsByKey", "features", "projects", "providers"] as const) {
    expect(useAppStore.getState()[field]).toBe(original[field]);
  }
  const another = structuredClone(snapshot);
  another.sessions[0].attention.permissions++;
  another.projects[0].workspaces[0].branch = "other";
  another.providers[0].models[0] = "different";
  applySnapshot(another);
  const current = useAppStore.getState();
  expect(current.sessionsByKey[session.key].attention.permissions).toBe(1);
  expect(current.projects[0].workspaces[0].branch).toBe("other");
  expect(current.providers[0].models[0]).toBe("different");
  expect(current.features).toBe(original.features);
});
