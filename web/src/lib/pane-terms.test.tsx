import { describe, expect, it } from "vitest";
import { clickShortcutLabel, isApplePlatform, shortcutLabel } from "./shortcuts";
import { dockTerm, PANE_TERMS, RETIRED_PANE_TERMS } from "./pane-terms";
import { buildChipMenu, buildSessionMenu, buildTabMenu } from "./menus/session-menus";
import { buildTerminalMenu } from "./menus/terminal-menus";
import { flattenEntries, type MenuNode } from "../ui/menu-model";

// Every non-test source file, as text (Vite inlines them).
const modules = import.meta.glob<string>("../**/*.{ts,tsx}", { query: "?raw", import: "default", eager: true });
const sources = Object.entries(modules)
  .filter(([path]) => !/\.test\.tsx?$/.test(path) && !path.endsWith("/pane-terms.ts"))
  .map(([path, text]) => ({ path: path.replace(/^\.\.\//, ""), text }));
const code = (text: string) => text.split("\n").filter((line) => !/^\s*(\/\/|\/\*|\*|\{\/\*)/.test(line)).join("\n");

describe("one wording for panes, splits and the terminal dock", () => {
  it("no source file types a canonical term or a retired variant by hand", () => {
    const banned = [...Object.values(PANE_TERMS), ...RETIRED_PANE_TERMS];
    expect(sources.length).toBeGreaterThan(50);
    const hits: string[] = [];
    for (const { path, text } of sources) {
      const body = code(text);
      for (const term of banned) if (body.includes(term)) hits.push(`${path}: ${term}`);
    }
    expect(hits).toEqual([]);
  });

  it("shortcut hints come from the platform-aware helper, never typed", () => {
    const hits: string[] = [];
    for (const { path, text } of sources.filter((f) => !f.path.endsWith("shortcuts.ts"))) {
      const body = code(text).replace(/Ctrl\+[CD]\b/g, "");
      if (/["'`][^"'`\n]*(⌘[A-Za-z\\`]|Ctrl\s*\/\s*⌘|Ctrl\+[A-Z\\`])/.test(body)) hits.push(path);
    }
    expect(hits).toEqual([]);
  });

  it("menus use only table terms for these actions", () => {
    const table = new Set<string>(Object.values(PANE_TERMS));
    const labels = (nodes: MenuNode[]) => flattenEntries(nodes).map((e) => e.label);
    const session = { key: "p~s", native: "s", provider: "p", project: "x", workspace: "w", title: "t", status: "idle", updated: 1, attention: { known: true, permissions: 0, questions: 0 } } as never;
    const base = { session, providers: [], isChild: false, pinned: false, childCount: 0, childrenExpanded: false, subtreeRunning: false, splitAvailable: true };
    const noop = () => {};
    const actions = new Proxy({}, { get: () => noop }) as never;
    const menus: MenuNode[][] = [
      buildSessionMenu({ ...base, placement: { openIn: null, split: false, tabsInPane: 0 } }, actions),
      buildSessionMenu({ ...base, placement: { openIn: "left", split: false, tabsInPane: 2 } }, actions),
      buildSessionMenu({ ...base, placement: { openIn: "left", split: true, tabsInPane: 2 } }, actions),
      buildTabMenu({ session, pinned: false, tabKeys: ["a", "b"], split: false, splitAvailable: true, canSplitCandidate: true }, actions),
      buildTabMenu({ session, pinned: false, tabKeys: ["a", "b"], split: true, splitAvailable: true, canSplitCandidate: true }, actions),
      buildChipMenu({ session, isMain: true, selected: false }, actions),
      buildTerminalMenu({ position: 1, terminalCount: 2, ended: false, failed: false, closing: false, creating: false, canQuote: true, dockedBottom: false, dockAvailable: true }, actions),
      buildTerminalMenu({ position: 1, terminalCount: 2, ended: false, failed: false, closing: false, creating: false, canQuote: true, dockedBottom: true, dockAvailable: true }, actions),
    ];
    const concerning = (label: string) => /분할|패널|도킹|옆|우측으로/.test(label);
    const used = menus.flatMap(labels).filter(concerning);
    expect(used.length).toBeGreaterThan(6);
    for (const label of used) expect(table.has(label), label).toBe(true);
    expect(labels(menus[6])).toContain(dockTerm(false));
    expect(labels(menus[7])).toContain(dockTerm(true));
  });
});

describe("shortcut labels", () => {
  it("read ⌘ on Apple platforms and Ctrl+ elsewhere", () => {
    expect(shortcutLabel("K", "MacIntel")).toBe("⌘K");
    expect(shortcutLabel("K", "iPad")).toBe("⌘K");
    expect(shortcutLabel("K", "Linux x86_64")).toBe("Ctrl+K");
    expect(shortcutLabel("`", "Win32")).toBe("Ctrl+`");
    expect(clickShortcutLabel("MacIntel")).toBe("⌘클릭");
    expect(clickShortcutLabel("Win32")).toBe("Ctrl+클릭");
    expect(isApplePlatform("")).toBe(false);
  });
});
