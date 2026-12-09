import { describe, expect, it } from "vitest";
import { readMemory, rememberedSessionCount, subscribeMemory, writeMemory } from "./composer-memory";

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
});
