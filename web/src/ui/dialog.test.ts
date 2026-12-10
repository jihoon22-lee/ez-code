import { describe, expect, it } from "vitest";

const modules = import.meta.glob<string>("../**/*.tsx", { query: "?raw", import: "default", eager: true });

// The opening tag of every Radix dialog content, with the file it is in.
const contents = Object.entries(modules)
  .filter(([path]) => !path.includes(".test."))
  .flatMap(([path, source]) => [...source.matchAll(/<DialogPrimitive\.Content\b[\s\S]*?>/g)].map((m) => ({ path, tag: m[0] })));

// The image viewer in a conversation covers the viewport and holds nothing
// that a close would lose.
const EXEMPT = ["../components/ChatPane.tsx"];

describe("dialogs and toasts", () => {
  it("finds the dialogs it checks", () => {
    expect(contents.map((c) => c.path)).toEqual(expect.arrayContaining(["../components/modals/CommandPalette.tsx", "./dialog.tsx"]));
  });

  it("keeps every dialog open when a toast is pressed", () => {
    const missing = contents.filter((c) => !EXEMPT.includes(c.path) && !c.tag.includes("onInteractOutside={keepOpenForToast}"));
    expect(missing.map((c) => c.path)).toEqual([]);
  });
});
