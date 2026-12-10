import { afterEach, describe, expect, it, vi } from "vitest";
import { ApiError } from "./api";
import { postWithConfirmation, sendWithConfirmation } from "./extensions-api";

type Call = { url: string; method: string; body?: unknown };

function mockFetch(responses: Array<{ status: number; body?: unknown }>) {
  const calls: Call[] = [];
  vi.stubGlobal(
    "fetch",
    vi.fn(async (url: string, init: RequestInit) => {
      calls.push({ url, method: String(init.method), body: init.body ? JSON.parse(String(init.body)) : undefined });
      const next = responses.shift() ?? { status: 500 };
      return new Response(next.body === undefined ? null : JSON.stringify(next.body), {
        status: next.status,
        headers: { "content-type": "application/json" },
      });
    }),
  );
  return calls;
}

const conflict = { status: 409, body: { message: "확인하세요", confirmation: "tok-1", affected: [{ title: "세션", reason: "실행 중" }] } };

afterEach(() => vi.unstubAllGlobals());

describe("confirmation flow", () => {
  it("resends with the token only after the user agrees", async () => {
    const calls = mockFetch([conflict, { status: 200, body: { ok: true } }]);
    const ask = vi.fn(async () => true);
    expect(await postWithConfirmation("/x", { epoch: "e" }, ask)).toEqual({ ok: true });
    expect(ask).toHaveBeenCalledWith(conflict.body.affected);
    expect(calls.map((c) => (c.body as { confirmation: string }).confirmation)).toEqual(["", "tok-1"]);
  });

  it("returns null when declined and sends nothing more", async () => {
    const calls = mockFetch([conflict]);
    expect(await postWithConfirmation("/x", {}, async () => false)).toBeNull();
    expect(calls).toHaveLength(1);
  });

  it("throws a second conflict instead of looping", async () => {
    mockFetch([conflict, conflict]);
    await expect(postWithConfirmation("/x", {}, async () => true)).rejects.toBeInstanceOf(ApiError);
  });

  it("puts the token in the query for DELETE", async () => {
    const calls = mockFetch([conflict, { status: 200, body: {} }]);
    await sendWithConfirmation("DELETE", "/api/providers/p/mcp/a", undefined, async () => true);
    expect(calls[1]).toMatchObject({ method: "DELETE", url: "/api/providers/p/mcp/a?confirmation=tok-1", body: undefined });
  });

  it("passes other errors through", async () => {
    mockFetch([{ status: 400, body: { message: "bad" } }]);
    await expect(sendWithConfirmation("PATCH", "/x", { enabled: false }, async () => true)).rejects.toMatchObject({ status: 400, message: "bad" });
  });
});

describe("the open extension list and MCP changes", () => {
  // The debounce and the event are tested over the stream in store/app-store-events.test.ts.
  const panel = Object.values(import.meta.glob<string>("../components/tools/ExtensionsPanel.tsx", { query: "?raw", import: "default", eager: true }))[0];

  it("reads its own Provider's list again, quietly", () => {
    expect(panel).toContain("watchMcpChanges(selectedId, () => void fetchExtensions(true))");
  });
});
