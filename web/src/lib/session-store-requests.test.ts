import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { selectSessionStores } from "../store/session-storage";
import { readMemory, writeMemory } from "../store/composer-memory";
import { heldRequestText, retainInactiveFirstPrompt } from "../store/held-requests";
import { discardPending, restoreFailed } from "../store/pending-prompts";
import { useToasts } from "../store/toast-store";
import { api } from "./api";
import { loadCheckpoints, restoreToastKey, useRestoreFailures } from "./checkpoints";
import {
  conversationBusy,
  conversationExportActions,
  copyConversation,
  exportConversation,
  LARGE_COPY_BYTES,
  useCopyDialogs,
} from "./conversation-actions";

const key = "history~same";
const store = "a".repeat(64);
const select = (storageScope: string) => selectSessionStores([{ id: "history", storageScope }]);

beforeEach(() => {
  vi.useFakeTimers();
  select("");
});

afterEach(() => {
  select("");
  vi.useRealTimers();
  vi.unstubAllGlobals();
  useCopyDialogs.setState({ large: null, fallback: null });
  useToasts.setState({ items: [] });
  useRestoreFailures.setState({ bySession: {} });
});

it("sends the active store with reads and writes, including the original store", async () => {
  const seen: (string | null)[] = [];
  vi.stubGlobal("fetch", async (_url: string, init: RequestInit) => {
    seen.push(new Headers(init.headers).get("X-Ez-Session-Store"));
    return new Response(null, { status: 204 });
  });
  await api("/api/sessions/history~same/checkpoints");
  select(store);
  await api("/api/sessions/history%7Esame?full=1");
  await api("/api/sessions/history~same/native-choices");
  await api("/api/sessions/history~same/plan", { method: "PUT", sessionStore: "", body: {} });
  await api("/api/sessions");
  await api("/api/state");
  expect(seen).toEqual(["v1:", "v1:" + store, "v1:" + store, "v1:", null, null]);
});

it("discards the result of a session read after a store switch", async () => {
  vi.stubGlobal("fetch", async () => {
    select(store);
    return Response.json({ title: "previous" });
  });
  await expect(api("/api/sessions/history~same/tree")).rejects.toMatchObject({ status: 409, code: "session-store-changed" });
});

it("binds whole-session exports and copies to the store, even when a menu stays open", async () => {
  const calls: (string | null)[] = [];
  vi.stubGlobal("fetch", async (_url: string, init: RequestInit) => {
    calls.push(new Headers(init.headers).get("X-Ez-Session-Store"));
    return new Response("저장소 변경", { status: 409 });
  });
  const menu = conversationExportActions(key);
  await exportConversation(key);
  select(store);
  menu.saveJson();
  menu.copy();
  await copyConversation(key);
  expect(calls).toEqual(["v1:", "v1:" + store]);
});

it("cancels a pending copy on a switch without blocking the new store or writing the clipboard", async () => {
  let answer!: (res: Response) => void;
  const writeText = vi.fn();
  vi.stubGlobal("navigator", { clipboard: { writeText } });
  vi.stubGlobal("ClipboardItem", undefined);
  vi.stubGlobal("fetch", () => new Promise<Response>((resolve) => { answer = resolve; }));
  const done = copyConversation(key);
  expect(conversationBusy(key)).toBe(true);
  select(store);
  const busy = conversationBusy(key);
  answer(new Response("different conversation"));
  expect(await done).toBe(false);
  expect(busy).toBe(false);
  expect(writeText).not.toHaveBeenCalled();
  expect(useCopyDialogs.getState().fallback).toBeNull();
  select("");
  expect(conversationBusy(key)).toBe(false);
});

it("closes a large-copy confirmation only for its own provider", async () => {
  vi.stubGlobal("fetch", async () => new Response("x".repeat(LARGE_COPY_BYTES + 1)));
  await copyConversation(key);
  expect(useCopyDialogs.getState().large?.sessionKey).toBe(key);
  selectSessionStores([{ id: "different", storageScope: store }]);
  expect(useCopyDialogs.getState().large?.sessionKey).toBe(key);
  select(store);
  expect(useCopyDialogs.getState().large).toBeNull();
});

it("keeps restore failures with the original store and drops stale checkpoint responses", async () => {
  const first = restoreToastKey(key);
  const mixed = { undo: "undo-first", message: "first" };
  await loadCheckpoints(key, async () => ({ checkpoints: [], restoreFailure: mixed }));
  const result = await loadCheckpoints(key, async () => {
    select(store);
    return { checkpoints: [{ id: "stale" }] };
  });
  expect(result).toBeNull();
  expect(restoreToastKey(key)).not.toBe(first);
  expect(useRestoreFailures.getState().bySession[restoreToastKey(key)]).toBeUndefined();
  select("");
  expect(useRestoreFailures.getState().bySession[first]).toMatchObject(mixed);
});

it("retains a late failure and its receipt beside the original store's first draft", () => {
  const values = new Map<string, string>();
  vi.stubGlobal("window", { localStorage: {
    getItem: (name: string) => values.get(name) ?? null,
    setItem: (name: string, value: string) => values.set(name, value),
  } });
  const pending = restoreFailed(key, "first-request", "first draft");
  select(store);
  retainInactiveFirstPrompt(key, "", pending, "first draft");
  expect(readMemory(key).restored).toBeNull();
  expect(heldRequestText(key)).toBeNull();
  select("");
  expect(readMemory(key).restored).toMatchObject({ key: pending, draft: "first draft" });
  expect(heldRequestText(key)).toBe("first draft");
  writeMemory(key, { restored: null });
  discardPending(key, pending);
});
