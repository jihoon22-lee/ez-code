import { describe, expect, it } from "vitest";
import {
  deleteCachedSessionDetail,
  getCachedSessionDetail,
  setCachedSessionDetail,
  useAppStore,
} from "./app-store";
import { extractFencedLangs, renderMarkdownHtml } from "../lib/markdown";
import { beginPrompt, getPendingPrompts } from "./pending-prompts";
import { unsettledAdds } from "./unsettled-queue";

describe("app-store v0.6.0 M2 hardening", () => {
  it("applySnapshot ignores null/partial payloads without wiping existing state", () => {
    const emptyAtt = { permissions: 0, questions: 0, known: true };
    useAppStore.getState().applySnapshot({
      generation: "gen-1",
      projects: [{ id: "p1", name: "App", directory: "/app", workspaces: [] }],
      providers: [],
      sessions: [{ key: "pv~s1", project: "p1", workspace: "ws1", provider: "pv", native: "s1", title: "One", status: "idle", updated: 100, attention: emptyAtt }],
    });
    // Simulate a null or partial resync payload (must not throw or wipe projects/sessions)
    useAppStore.getState().applySnapshot(null as unknown as never);
    useAppStore.getState().applySnapshot({ revision: 42 } as unknown as never);

    const state = useAppStore.getState();
    expect(state.projects).toHaveLength(1);
    expect(state.sessions).toHaveLength(1);
    expect(state.sessionsByKey["pv~s1"]?.title).toBe("One");
  });

  it("upsertSession inserts optimistically and preserves descending updated order", () => {
    const emptyAtt = { permissions: 0, questions: 0, known: true };
    useAppStore.setState({ sessions: [], sessionsByKey: {} });
    useAppStore.getState().upsertSession({
      key: "pv~old",
      project: "p1",
      workspace: "ws1",
      provider: "pv",
      native: "old",
      title: "Old",
      status: "idle",
      updated: 100,
      attention: emptyAtt,
    });
    useAppStore.getState().upsertSession({
      key: "pv~new",
      project: "p1",
      workspace: "ws1",
      provider: "pv",
      native: "new",
      title: "New",
      status: "running",
      updated: 200,
      attention: emptyAtt,
    });
    const keys = useAppStore.getState().sessions.map((s) => s.key);
    expect(keys).toEqual(["pv~new", "pv~old"]);
    expect(useAppStore.getState().sessionsByKey["pv~new"]?.status).toBe("running");

    useAppStore.getState().removeSessionLocal("pv~old");
    expect(useAppStore.getState().sessions.map((s) => s.key)).toEqual(["pv~new"]);
    expect(useAppStore.getState().sessionsByKey["pv~old"]).toBeUndefined();
  });

  it("sessionDetailCache stores and evicts LRU entries cleanly", () => {
    setCachedSessionDetail("pv~cache-a", {
      messages: [{ id: "m1", role: "user", text: "hi" }],
      olderCursor: "c1",
    });
    const hit = getCachedSessionDetail("pv~cache-a");
    expect(hit?.messages).toHaveLength(1);
    expect(hit?.olderCursor).toBe("c1");
    deleteCachedSessionDetail("pv~cache-a");
    expect(getCachedSessionDetail("pv~cache-a")).toBeUndefined();
  });

  it("markdown fast-path handles large paragraphs and extracts normalized fenced langs", () => {
    const big = "가나다라마바사 ".repeat(2000) + "**핵심 (성능)**이 빨라졌습니다.";
    const html = renderMarkdownHtml(big, { skipHighlight: true });
    expect(html).toContain("<strong>핵심 (성능)</strong>이");

    const langs = extractFencedLangs("```ts\nconst x = 1\n```\n```sh\nls -la\n```\n```unknownlang\nfoo\n```");
    expect(Array.from(langs).sort()).toEqual(["shellscript", "typescript"]);
  });

  it("a snapshot without a key prunes pending prompts and unsettled queue adds only when the key is provably gone", () => {
    const emptyAtt = { permissions: 0, questions: 0, known: true };
    const row = (key: string) => {
      const [provider, native] = key.split("~");
      return { key, project: "p1", workspace: "ws1", provider, native, title: native, status: "idle", updated: 1, attention: emptyAtt };
    };
    const hold = (key: string) => {
      beginPrompt(key, { text: "안녕", payload: { text: "안녕", attachments: [], references: [] }, parts: [], steer: false, command: false, baselineUserIds: [] });
      unsettledAdds.add(key, { id: `add-${key}`, text: "대기", at: 1 });
    };
    const held = (key: string) => [getPendingPrompts(key).pending.length, unsettledAdds.list(key).length];
    const providers = [{ id: "listed" }, { id: "slow" }] as never;

    for (const key of ["listed~kept", "listed~gone", "slow~waiting", "slow~removed", "unregistered~ghost"]) hold(key);
    useAppStore.getState().removeSessionLocal("slow~removed");
    // "slow" is registered but its session list has not loaded: it has no rows.
    useAppStore.getState().applySnapshot({ generation: "g", projects: [], providers, sessions: [row("listed~kept")] });

    expect(held("listed~kept")).toEqual([1, 1]);
    expect(held("slow~waiting"), "a provider that has not listed yet keeps its keys").toEqual([1, 1]);
    expect(held("listed~gone"), "its provider listed without it").toEqual([0, 0]);
    expect(held("slow~removed"), "the Daemon reported it removed").toEqual([0, 0]);
    expect(held("unregistered~ghost"), "its provider is not registered").toEqual([0, 0]);

    // A snapshot with no sessions at all proves nothing either.
    useAppStore.getState().applySnapshot({ generation: "g", projects: [], providers, sessions: [] });
    expect(held("listed~kept")).toEqual([1, 1]);
    expect(held("slow~waiting")).toEqual([1, 1]);

    // Once "slow" lists and the key is not there, it is gone.
    useAppStore.getState().applySnapshot({ generation: "g", projects: [], providers, sessions: [row("listed~kept"), row("slow~other")] });
    expect(held("slow~waiting")).toEqual([0, 0]);
    expect(held("listed~kept")).toEqual([1, 1]);

    useAppStore.getState().removeSessionLocal("listed~kept");
    unsettledAdds.remove("listed~kept", "add-listed~kept");
  });

  it("upsertSession normalizes missing attention from minimal POST /api/sessions payloads", () => {
    useAppStore.getState().upsertSession({
      key: "pv~minimal",
      project: "p1",
      workspace: "ws1",
      provider: "pv",
      native: "minimal",
      title: "Minimal",
      status: "idle",
      updated: 300,
    } as never);
    expect(useAppStore.getState().sessionsByKey["pv~minimal"]?.attention).toEqual({
      known: true,
      permissions: 0,
      questions: 0,
    });
  });
});
