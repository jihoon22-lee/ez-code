// Turns the flat session list into a forest of root sessions and their
// sub-agent (child) sessions, using Native `parentID` (`Session.parentNative`).
//
// A child is only nested under a parent that is in the same list, project,
// workspace and archive state; otherwise it is treated as a root, so nothing
// ever disappears from view. Parent cycles are broken deterministically.

import { compareListed, type ListedSession } from "./session-list";

/** What a forest is made of. It changes only when sessions come, go or move, not while they work. */
export type ForestSession = Pick<ListedSession, "key" | "provider" | "parentNative" | "project" | "workspace" | "archived" | "updated">;

export interface SessionForest<T extends ForestSession = ListedSession> {
  /** Root sessions in input order. */
  roots: T[];
  byKey: Map<string, T>;
  parentOf: Map<string, string>;
  /** Children per parent, newest first. */
  children: Map<string, T[]>;
  rootOf(key: string): string;
  depthOf(key: string): number;
  /** Ancestors from the parent up to the root. */
  ancestors(key: string): string[];
  /** Depth-first descendants of a session (children order), depth 1 = child. */
  descendants(key: string): { session: T; depth: number }[];
}

export function parentKeyOf(s: Pick<ForestSession, "provider" | "parentNative">): string {
  return s.parentNative ? `${s.provider}~${s.parentNative}` : "";
}

export function buildSessionForest<T extends ForestSession>(sessions: T[]): SessionForest<T> {
  const byKey = new Map<string, T>();
  for (const s of sessions) if (!byKey.has(s.key)) byKey.set(s.key, s);

  const parentOf = new Map<string, string>();
  for (const s of byKey.values()) {
    const pk = parentKeyOf(s);
    const p = pk ? byKey.get(pk) : undefined;
    if (
      p &&
      p.key !== s.key &&
      p.project === s.project &&
      p.workspace === s.workspace &&
      Boolean(p.archived) === Boolean(s.archived)
    ) {
      parentOf.set(s.key, p.key);
    }
  }

  // Break cycles: the smallest key of each cycle becomes a root.
  for (const start of byKey.keys()) {
    const path: string[] = [];
    const onPath = new Set<string>();
    let cur: string | undefined = start;
    while (cur !== undefined && !onPath.has(cur)) {
      path.push(cur);
      onPath.add(cur);
      cur = parentOf.get(cur);
    }
    if (cur !== undefined) {
      const cycle = path.slice(path.indexOf(cur));
      parentOf.delete(cycle.reduce((a, b) => (b < a ? b : a)));
    }
  }

  const children = new Map<string, T[]>();
  const roots: T[] = [];
  for (const s of byKey.values()) {
    const p = parentOf.get(s.key);
    if (!p) {
      roots.push(s);
      continue;
    }
    const list = children.get(p) ?? [];
    list.push(s);
    children.set(p, list);
  }
  for (const list of children.values()) list.sort(compareListed);

  const ancestors = (key: string): string[] => {
    const out: string[] = [];
    let cur = parentOf.get(key);
    while (cur !== undefined && out.length <= byKey.size) {
      out.push(cur);
      cur = parentOf.get(cur);
    }
    return out;
  };

  const descendants = (key: string): { session: T; depth: number }[] => {
    const out: { session: T; depth: number }[] = [];
    const walk = (k: string, depth: number) => {
      for (const c of children.get(k) ?? []) {
        out.push({ session: c, depth });
        walk(c.key, depth + 1);
      }
    };
    walk(key, 1);
    return out;
  };

  return {
    roots,
    byKey,
    parentOf,
    children,
    rootOf: (key) => {
      const up = ancestors(key);
      return up.length ? up[up.length - 1] : key;
    },
    depthOf: (key) => ancestors(key).length,
    ancestors,
    descendants,
  };
}

const cache = new WeakMap<ListedSession[], SessionForest>();

/** Memoized per array identity: every list reads the store's `listed`. */
export function getSessionForest(sessions: ListedSession[]): SessionForest {
  let f = cache.get(sessions);
  if (!f) {
    f = buildSessionForest(sessions);
    cache.set(sessions, f);
  }
  return f;
}

/**
 * Sidebar filtering: the sessions to show for a query are the matches plus
 * their ancestors (as context); ancestors of a matching child are expanded.
 */
export function matchWithAncestors<T extends ForestSession>(forest: SessionForest<T>, match: (s: T) => boolean): { visible: Set<string>; expand: Set<string> } {
  const visible = new Set<string>();
  const expand = new Set<string>();
  for (const s of forest.byKey.values()) {
    if (!match(s)) continue;
    visible.add(s.key);
    for (const a of forest.ancestors(s.key)) {
      visible.add(a);
      expand.add(a);
    }
  }
  return { visible, expand };
}
