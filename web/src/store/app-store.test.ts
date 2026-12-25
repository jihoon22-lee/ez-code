import { afterEach, describe, expect, it, vi } from "vitest";
import { api } from "../lib/api";
import {
  deleteCachedSessionDetail,
  getCachedSessionDetail,
  setCachedSessionDetail,
  useAppStore,
} from "./app-store";
import { extractFencedLangs, renderMarkdownHtml } from "../lib/markdown";
import { beginPrompt, getPendingPrompts } from "./pending-prompts";
import { readAttentionDraft, writeAttentionDraft } from "./attention-drafts";
import { unsettledAdds } from "./unsettled-queue";

describe("app-store v0.6.0 M2 hardening", () => {
  it("applySnapshot ignores null/partial payloads without wiping existing state", () => {
    const emptyAtt = { permissions: 0, questions: 0, known: true };
    useAppStore.getState().applySnapshot({
      generation: "gen-1",
      projects: [{ id: "p1", name: "App", directory: "/app", workspaces: [], order: 0, favorite: false }],
      providers: [],
      sessions: [{ key: "pv~s1", project: "p1", workspace: "ws1", provider: "pv", native: "s1", title: "One", agent: "", status: "idle", updated: 100, attention: emptyAtt }],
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
      agent: "",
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
      agent: "",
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
      return { key, project: "p1", workspace: "ws1", provider, native, title: native, agent: "", status: "idle", updated: 1, attention: emptyAtt };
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

  describe("a REST 401 while the page believes it is signed in", () => {
    const text = (status: number, body: string) => new Response(body, { status });
    const settle = async () => { for (let i = 0; i < 6; i++) await Promise.resolve(); };

    afterEach(() => {
      vi.unstubAllGlobals();
    });

    it("signs out once the state read confirms the browser session ended", async () => {
      useAppStore.setState({ authState: "authenticated" });
      const fetch = vi.fn(async (_url: string) => text(401, "로그인이 필요합니다."));
      vi.stubGlobal("fetch", fetch);
      // Two panes fail at once: one check.
      await Promise.all([
        api("/api/sessions/pv~s1/messages").catch(() => undefined),
        api("/api/sessions/pv~s1/surfaces").catch(() => undefined),
      ]);
      await settle();
      expect(useAppStore.getState().authState).toBe("unauthenticated");
      expect(fetch.mock.calls.map((c) => c[0]).filter((url) => url === "/api/state")).toHaveLength(1);
    });

    it("stays signed in when the 401 was a Provider's: the state read still answers", async () => {
      useAppStore.setState({ authState: "authenticated" });
      const fetch = vi.fn(async (url: string) =>
        url === "/api/state"
          ? new Response(JSON.stringify({ generation: "g2" }), { status: 200, headers: { "content-type": "application/json" } })
          : text(401, "Provider 오류: invalid api key"),
      );
      vi.stubGlobal("fetch", fetch);
      await expect(api("/api/sessions/pv~s1/prompt", { body: {} })).rejects.toMatchObject({ status: 401 });
      await settle();
      expect(useAppStore.getState().authState).toBe("authenticated");
      // The answer is trusted for a moment: a second Provider 401 does not read the state again.
      await expect(api("/api/sessions/pv~s1/prompt", { body: {} })).rejects.toMatchObject({ status: 401 });
      await settle();
      expect(fetch.mock.calls.map((c) => c[0]).filter((url) => url === "/api/state")).toHaveLength(1);
    });

    it("does nothing before sign-in", async () => {
      useAppStore.setState({ authState: "unauthenticated" });
      const fetch = vi.fn(async (_url: string) => text(401, "로그인이 필요합니다."));
      vi.stubGlobal("fetch", fetch);
      await api("/api/attention").catch(() => undefined);
      await settle();
      expect(fetch).toHaveBeenCalledTimes(1);
    });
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
describe("stale state in the session rows and the attention list", () => {
  const base = { project: "p1", workspace: "ws1", provider: "pv", title: "T", agent: "", status: "idle", updated: 1, attention: { known: true, permissions: 0, questions: 0 } };

  it("skips identical session replays but keeps requests at the same timestamp", () => {
    const row = { ...base, key: "pv~repeat", native: "repeat" };
    useAppStore.getState().upsertSession(row);
    const before = useAppStore.getState();
    for (let i = 0; i < 25; i++) before.upsertSession(structuredClone(row));
    expect(useAppStore.getState()).toBe(before);
    before.upsertSession({ ...row, attention: { ...row.attention, questions: 1 } });
    expect(useAppStore.getState().sessionsByKey[row.key].attention.questions).toBe(1);
    expect(useAppStore.getState().listed).toBe(before.listed);
  });

  it("a row without the fields the Daemon omits clears them from the previous row", () => {
    // Go sends archived, readOnlyReview, variant and parentNative with
    // omitempty, retry and compaction with omitzero.
    useAppStore.setState({ sessions: [], sessionsByKey: {} });
    useAppStore.getState().upsertSession({
      ...base,
      key: "pv~a",
      native: "a",
      archived: true,
      readOnlyReview: true,
      variant: "high",
      parentNative: "root",
      retry: { attempt: 2, at: 5, status: 429 },
      compaction: { state: "ended", reason: "manual" },
    });
    expect(useAppStore.getState().sessionsByKey["pv~a"]).toMatchObject({
      archived: true,
      readOnlyReview: true,
      variant: "high",
      parentNative: "root",
      retry: { attempt: 2, at: 5, status: 429 },
      compaction: { state: "ended", reason: "manual" },
    });
    useAppStore.getState().upsertSession({ ...base, key: "pv~a", native: "a", updated: 2 });
    const row = useAppStore.getState().sessionsByKey["pv~a"];
    expect(row.archived).toBeUndefined();
    expect(row.readOnlyReview).toBeUndefined();
    expect(row.variant).toBeUndefined();
    expect(row.parentNative).toBeUndefined();
    expect(row.retry).toBeUndefined();
    expect(row.compaction).toBeUndefined();
    expect(useAppStore.getState().sessions[0]).toBe(row);
  });

  it("a row that no longer says its run was cut clears it: a later stop by the user is not shown as a restart", () => {
    // Go sends cut with omitempty, only while the newest run ended with its
    // Provider process and the row reads interrupted.
    useAppStore.setState({ sessions: [], sessionsByKey: {} });
    useAppStore.getState().upsertSession({ ...base, key: "pv~cut", native: "cut", status: "interrupted", cut: true });
    expect(useAppStore.getState().sessionsByKey["pv~cut"].cut).toBe(true);
    useAppStore.getState().upsertSession({ ...base, key: "pv~cut", native: "cut", status: "running", updated: 2 });
    useAppStore.getState().upsertSession({ ...base, key: "pv~cut", native: "cut", status: "interrupted", updated: 3 });
    const row = useAppStore.getState().sessionsByKey["pv~cut"];
    expect(row.status).toBe("interrupted");
    expect(row.cut).toBeUndefined();
  });

  it("still keeps what only the client knows when a row has no attention counts", () => {
    useAppStore.setState({ sessions: [], sessionsByKey: {} });
    useAppStore.getState().upsertSession({ ...base, key: "pv~b", native: "b", attention: { known: true, permissions: 2, questions: 0 } });
    useAppStore.getState().upsertSession({ ...base, key: "pv~b", native: "b", updated: 2, attention: undefined as never });
    expect(useAppStore.getState().sessionsByKey["pv~b"].attention.permissions).toBe(2);
  });

  describe("refreshAttention", () => {
    afterEach(() => vi.unstubAllGlobals());

    it("lets a slow earlier answer land after a newer one without overwriting it", async () => {
      useAppStore.setState({ attention: [] });
      const answers: ((v: Response) => void)[] = [];
      vi.stubGlobal("fetch", vi.fn(() => new Promise<Response>((resolve) => answers.push(resolve))));
      const json = (items: unknown[]) => new Response(JSON.stringify({ items }), { status: 200, headers: { "content-type": "application/json" } });
      const older = useAppStore.getState().refreshAttention();
      const newer = useAppStore.getState().refreshAttention();
      // The newer read (after the reply) saw the request answered; the older one still lists it.
      answers[1](json([]));
      await newer;
      answers[0](json([{ id: "q1" }]));
      await older;
      expect(useAppStore.getState().attention).toEqual([]);
    });

    const json = (items: unknown[]) => new Response(JSON.stringify({ items }), { status: 200, headers: { "content-type": "application/json" } });
    const draft = { values: { note: "쓰던 답" }, custom: {} };

    it("keeps the answer draft of a request the list does not hold right now", async () => {
      // After a Daemon restart the list is empty until the Providers report.
      writeAttentionDraft("pv~s1|question|typing", draft);
      vi.stubGlobal("fetch", vi.fn(async () => json([])));
      await useAppStore.getState().refreshAttention();
      expect(useAppStore.getState().attention).toEqual([]);
      expect(readAttentionDraft("pv~s1|question|typing")).toEqual(draft);
    });

    it("shows an older answer when the newer read fails, instead of keeping the list stale", async () => {
      useAppStore.setState({ attention: [] });
      const answers: { resolve: (v: Response) => void; reject: (e: unknown) => void }[] = [];
      vi.stubGlobal("fetch", vi.fn(() => new Promise<Response>((resolve, reject) => answers.push({ resolve, reject }))));
      const older = useAppStore.getState().refreshAttention();
      const newer = useAppStore.getState().refreshAttention();
      answers[1].reject(new TypeError("Failed to fetch"));
      await newer;
      answers[0].resolve(json([{ id: "q-new", session: "pv~s1", kind: "question" }]));
      await older;
      expect(useAppStore.getState().attention).toEqual([{ id: "q-new", session: "pv~s1", kind: "question" }]);
    });
  });
});
});
