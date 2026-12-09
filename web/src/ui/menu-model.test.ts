import { describe, expect, it } from "vitest";
import { findEntry, flattenEntries, normalizeMenu, resolveMenu, type MenuNode } from "./menu-model";

const e = (label: string): MenuNode => ({ label, onSelect: () => {} });
const labels = (nodes: MenuNode[]) => nodes.map((n) => (n === "separator" ? "-" : "groupLabel" in n ? `#${n.groupLabel}` : n.label));

describe("normalizeMenu", () => {
  it("drops leading, trailing and repeated separators", () => {
    expect(labels(normalizeMenu(["separator", e("a"), "separator", "separator", e("b"), "separator"]))).toEqual(["a", "-", "b"]);
  });

  it("drops submenus without entries and the separators they leave behind", () => {
    const out = normalizeMenu([e("a"), "separator", { label: "empty", items: ["separator"] }, "separator", e("b")]);
    expect(labels(out)).toEqual(["a", "-", "b"]);
  });

  it("keeps a submenu that has an entry, normalized inside", () => {
    const out = normalizeMenu([{ label: "more", items: ["separator", e("x"), "separator"] }]);
    expect(out).toHaveLength(1);
    expect(labels((out[0] as { items: MenuNode[] }).items)).toEqual(["x"]);
  });

  it("separates group labels from what precedes and drops labels without entries", () => {
    expect(labels(normalizeMenu([e("a"), { groupLabel: "G" }, e("b")]))).toEqual(["a", "-", "#G", "b"]);
    expect(labels(normalizeMenu([e("a"), { groupLabel: "G" }]))).toEqual(["a"]);
    expect(labels(normalizeMenu([{ groupLabel: "G1" }, { groupLabel: "G2" }, e("b")]))).toEqual(["#G2", "b"]);
  });

  it("returns an empty list for nothing but separators", () => {
    expect(normalizeMenu(["separator", "separator"])).toEqual([]);
  });
});

describe("helpers", () => {
  const nodes: MenuNode[] = [e("a"), { id: "deep", label: "sub", items: [{ id: "inner", label: "b", onSelect: () => {} }] }];
  it("flattens entries through submenus and finds by label or id", () => {
    expect(flattenEntries(nodes).map((x) => x.label)).toEqual(["a", "b"]);
    expect(findEntry(nodes, "inner")?.label).toBe("b");
    expect(findEntry(nodes, "a")?.label).toBe("a");
    expect(findEntry(nodes, "zzz")).toBeUndefined();
  });

  it("resolves lazy sources only when asked", () => {
    let calls = 0;
    const source = () => {
      calls++;
      return [e("x")];
    };
    expect(calls).toBe(0);
    expect(resolveMenu(source)).toHaveLength(1);
    expect(calls).toBe(1);
    expect(resolveMenu([e("y")])).toHaveLength(1);
  });
});
