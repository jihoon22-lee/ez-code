import { describe, expect, test } from "vitest";
import type { RestoredPrompt } from "../store/composer-memory";
import { holdPrompt, type HoldDeps } from "./held-prompt";

function harness(draft = "", memory: Partial<ReturnType<HoldDeps["memory"]>> = {}) {
  const drafts: Record<string, string> = { s1: draft };
  const restored: Record<string, RestoredPrompt> = {};
  const mem = { attachments: [], references: [], ...memory };
  const deps: HoldDeps = {
    draft: (key) => drafts[key] ?? "",
    setDraft: (key, text) => { drafts[key] = text; },
    memory: () => mem,
    remember: (key, r) => { restored[key] = r; },
  };
  return { deps, drafts, restored, mem };
}

describe("holdPrompt", () => {
  test("a prompt that was not sent waits in the session's composer, which is stored across reloads", () => {
    const h = harness();
    holdPrompt(h.deps, "s1", "첫 요청");
    expect(h.drafts.s1).toBe("첫 요청");
    expect(h.restored).toEqual({});
  });

  test("text already in the composer is kept; the prompt goes after it", () => {
    const h = harness("쓰던 메시지");
    holdPrompt(h.deps, "s1", "첫 요청", "pending:req1");
    expect(h.drafts.s1).toBe("쓰던 메시지\n첫 요청");
    // Sending that composer would send both texts: it is not the bubble's retry.
    expect(h.restored).toEqual({});
  });

  test("an empty composer is linked to the failed bubble, so sending it retries under the same request ID", () => {
    const h = harness();
    holdPrompt(h.deps, "s1", "첫 요청", "pending:req1");
    expect(h.drafts.s1).toBe("첫 요청");
    expect(h.restored.s1).toEqual({ key: "pending:req1", draft: "첫 요청", attachments: h.mem.attachments, references: h.mem.references });
    // The composer compares attachments and references by identity.
    expect(h.restored.s1.attachments).toBe(h.mem.attachments);
    expect(h.restored.s1.references).toBe(h.mem.references);
  });

  test("a composer with attachments is not linked: the retry would drop them", () => {
    const h = harness("", { attachments: [{ id: "a", name: "a.png", mime: "image/png", data: "" }] });
    holdPrompt(h.deps, "s1", "첫 요청", "pending:req1");
    expect(h.drafts.s1).toBe("첫 요청");
    expect(h.restored).toEqual({});
  });
});
