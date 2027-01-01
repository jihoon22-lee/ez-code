// Item model shared by every menu (the "…" dropdown and the right-click menu).
// Pure data, no React: builders in lib/menus produce it, ui/action-menu.tsx
// renders it, Vitest checks it.

import type { ReactNode } from "react";

/** One selectable entry. */
export interface MenuEntry {
  label: string;
  icon?: ReactNode;
  /** What choosing it means, under the label. */
  detail?: string;
  /** A real keyboard shortcut or a short hint such as "보는 중"; never invented. */
  shortcut?: string;
  danger?: boolean;
  disabled?: boolean;
  /** Why the entry is disabled. Shown under the label and as a tooltip. */
  reason?: string;
  /** Renders a check mark: the entry is a toggle that is currently on. */
  checked?: boolean;
  /** The entry for what is on screen or chosen now: announced as current, and marked where no `shortcut` says so. */
  current?: boolean;
  /** Stable name for tests and for `aria-keyshortcuts`-style lookups. */
  id?: string;
  onSelect: () => void;
}

/** An entry that opens a nested list (use it for groups of more than 7 items). */
export interface MenuSubmenu {
  label: string;
  icon?: ReactNode;
  disabled?: boolean;
  reason?: string;
  id?: string;
  items: MenuNode[];
}

/** A small heading above the entries that follow it. */
export interface MenuGroupLabel {
  groupLabel: string;
}

export type MenuNode = MenuEntry | MenuSubmenu | MenuGroupLabel | "separator";

/** Items, or a function that builds them only when the menu opens. */
export type MenuSource = MenuNode[] | (() => MenuNode[]);

export function isSubmenu(n: MenuNode): n is MenuSubmenu {
  return typeof n === "object" && "items" in n;
}

export function isGroupLabel(n: MenuNode): n is MenuGroupLabel {
  return typeof n === "object" && "groupLabel" in n;
}

export function isEntry(n: MenuNode): n is MenuEntry {
  return typeof n === "object" && !isSubmenu(n) && !isGroupLabel(n);
}

export function resolveMenu(source: MenuSource): MenuNode[] {
  return typeof source === "function" ? source() : source;
}

/**
 * Cleans a built list so builders can concatenate groups freely: empty
 * submenus and group labels without entries are dropped, and separators never
 * lead, trail or repeat.
 */
export function normalizeMenu(nodes: MenuNode[]): MenuNode[] {
  const out: MenuNode[] = [];
  for (const raw of nodes) {
    let node = raw;
    if (isSubmenu(node)) {
      const items = normalizeMenu(node.items);
      if (!items.some((i) => isEntry(i) || isSubmenu(i))) continue;
      node = { ...node, items };
    }
    if (node === "separator") {
      const prev = out[out.length - 1];
      if (!prev || prev === "separator" || isGroupLabel(prev)) continue;
    }
    if (isGroupLabel(node)) {
      const prev = out[out.length - 1];
      if (prev && prev !== "separator" && !isGroupLabel(prev)) out.push("separator");
      if (isGroupLabel(prev ?? "separator")) out.pop();
    }
    out.push(node);
  }
  // A group label needs an entry after it; trailing separators go.
  while (out.length > 0) {
    const last = out[out.length - 1];
    if (last === "separator" || isGroupLabel(last)) out.pop();
    else break;
  }
  return out;
}

/** The entries of a menu in order, submenus flattened (for tests and shortcuts). */
export function flattenEntries(nodes: MenuNode[]): MenuEntry[] {
  const out: MenuEntry[] = [];
  for (const n of nodes) {
    if (isSubmenu(n)) out.push(...flattenEntries(n.items));
    else if (isEntry(n)) out.push(n);
  }
  return out;
}

/** Entry by label or id, searching submenus. */
export function findEntry(nodes: MenuNode[], key: string): MenuEntry | undefined {
  return flattenEntries(nodes).find((e) => e.id === key || e.label === key);
}
