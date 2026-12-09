import { describe, expect, it } from "vitest";
import {
  forgetComposerMemory,
  MAX_REMEMBERED_ATTACHMENTS,
  MAX_REMEMBERED_SESSIONS,
  readMemory,
  rememberedSessionCount,
  setOpenSessionCheck,
  subscribeMemory,
  writeMemory,
} from "./composer-memory";

describe("composer memory", () => {
  it("keeps attachments, references and a restored prompt per session across remounts", () => {
    const file = { id: "f1", name: "a.png", mime: "image/png", data: "AA==" };
    const refs = [{ kind: "file" as const, value: "src/a.ts" }];
    writeMemory("p~a", { attachments: [file], references: refs });
    writeMemory("p~a", { restored: { key: "b1", draft: "hi", attachments: [file], references: refs } });
    // A remounted composer for the same session reads the same objects back,
    // so the identity checks of the restore path still hold.
    expect(readMemory("p~a").attachments[0]).toBe(file);
    expect(readMemory("p~a").restored?.key).toBe("b1");
    expect(readMemory("p~b").attachments).toEqual([]);
  });

  it("drops a session's entry once nothing is left", () => {
    const before = rememberedSessionCount();
    writeMemory("p~c", { references: [{ kind: "agent", value: "general" }] });
    expect(rememberedSessionCount()).toBe(before + 1);
    writeMemory("p~c", { references: [] });
    expect(rememberedSessionCount()).toBe(before);
  });

  it("notifies the mounted composer of a write made after another unmounted", () => {
    // A failed send restores its attachments from a continuation whose
    // composer is gone; the composer now shown for the session re-reads.
    let seen = 0;
    const stop = subscribeMemory("p~d", () => seen++);
    writeMemory("p~d", { attachments: [{ id: "f", name: "b.png", mime: "image/png", data: "" }] });
    writeMemory("p~other", { references: [{ kind: "file", value: "x" }] });
    expect(seen).toBe(1);
    stop();
    writeMemory("p~d", { attachments: [] });
    expect(seen).toBe(1);
  });

  it("is bounded per session and overall, never evicting a session open in a pane", () => {
    const file = (id: string) => ({ id, name: id, mime: "text/plain", data: "" });
    writeMemory("p~many", { attachments: Array.from({ length: 20 }, (_, i) => file(`f${i}`)) });
    expect(readMemory("p~many").attachments).toHaveLength(MAX_REMEMBERED_ATTACHMENTS);
    setOpenSessionCheck((k) => k === "p~open");
    writeMemory("p~open", { references: [{ kind: "file", value: "a" }] });
    for (let i = 0; i < MAX_REMEMBERED_SESSIONS + 5; i++) writeMemory(`p~s${i}`, { references: [{ kind: "file", value: "a" }] });
    expect(rememberedSessionCount()).toBeLessThanOrEqual(MAX_REMEMBERED_SESSIONS);
    expect(readMemory("p~open").references).toHaveLength(1);
    expect(readMemory("p~s0").references).toHaveLength(0);
    expect(readMemory(`p~s${MAX_REMEMBERED_SESSIONS + 4}`).references).toHaveLength(1);
    setOpenSessionCheck(() => false);
  });

  it("forgets a deleted session and tells its composer", () => {
    let seen = 0;
    writeMemory("p~gone", { references: [{ kind: "file", value: "a" }] });
    const stop = subscribeMemory("p~gone", () => seen++);
    forgetComposerMemory("p~gone");
    expect(readMemory("p~gone").references).toEqual([]);
    expect(seen).toBe(1);
    stop();
  });
});
