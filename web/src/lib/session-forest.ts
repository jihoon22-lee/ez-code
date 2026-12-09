// Turns the flat session list into a forest of root sessions and their
// sub-agent (child) sessions, using Native `parentID` (`Session.parentNative`).
//
// A child is only nested under a parent that is in the same list, project,
// workspace and archive state; otherwise it is treated as a root, so nothing
// ever disappears from view. Parent cycles are broken deterministically.

import type { Session } from "./types";
import { isRunningStatus } from "./utils";

export interface SubtreeStats {
  /** Number of descendants (sub-agent sessions at any depth). */
  count: number;
  /** Descendants currently running. */
  running: number;
  /** Pending requests of descendants. */
  pending: number;
}

export interface SessionForest {
  /** Root sessions in input order. */
  roots: Session[];
  byKey: Map<string, Session>;
  parentOf: Map<string, string>;
  /** Children per parent: running first, then newest. */
  children: Map<string, Session[]>;
  rootOf(key: string): string;
  depthOf(key: string): number;
  /** Ancestors from the parent up to the root. */
  ancestors(key: string): string[];
  /** Depth-first descendants of a session (children order), depth 1 = child. */
  descendants(key: string): { session: Session; depth: number }[];
  stats(key: string): SubtreeStats;
}

export function parentKeyOf(s: Pick<Session, "provider" | "parentNative">): string {
  return s.parentNative ? `${s.provider}~${s.parentNative}` : "";
}

export function pendingOf(s: Session): number {
  return s.attention.permissions + s.attention.questions;
}

export function isLiveRunning(s: Session): boolean {
  return isRunningStatus(s.status) && !s.offline;
}

export function compareChildren(a: Session, b: Session): number {
  const ra = isLiveRunning(a) ? 1 : 0;
  const rb = isLiveRunning(b) ? 1 : 0;
  return rb - ra || (b.updated ?? 0) - (a.updated ?? 0) || a.key.localeCompare(b.key);
}

export function buildSessionForest(sessions: Session[]): SessionForest {
  const byKey = new Map<string, Session>();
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

  const children = new Map<string, Session[]>();
  const roots: Session[] = [];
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
  for (const list of children.values()) list.sort(compareChildren);

  const ancestors = (key: string): string[] => {
    const out: string[] = [];
    let cur = parentOf.get(key);
    while (cur !== undefined && out.length <= byKey.size) {
      out.push(cur);
      cur = parentOf.get(cur);
    }
    return out;
  };

  const descendants = (key: string): { session: Session; depth: number }[] => {
    const out: { session: Session; depth: number }[] = [];
    const walk = (k: string, depth: number) => {
      for (const c of children.get(k) ?? []) {
        out.push({ session: c, depth });
        walk(c.key, depth + 1);
      }
    };
    walk(key, 1);
    return out;
  };

  const statsCache = new Map<string, SubtreeStats>();
  const stats = (key: string): SubtreeStats => {
    const hit = statsCache.get(key);
    if (hit) return hit;
    const out = { count: 0, running: 0, pending: 0 };
    for (const { session } of descendants(key)) {
      out.count++;
      if (isLiveRunning(session)) out.running++;
      out.pending += pendingOf(session);
    }
    statsCache.set(key, out);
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
    stats,
  };
}

const cache = new WeakMap<Session[], SessionForest>();

/** Memoized per session-array identity (the store replaces the array on change). */
export function getSessionForest(sessions: Session[]): SessionForest {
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
export function matchWithAncestors(forest: SessionForest, match: (s: Session) => boolean): { visible: Set<string>; expand: Set<string> } {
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

/** A root counts as running when it or any descendant is running. */
export function runningRoots(forest: SessionForest): Session[] {
  return forest.roots.filter((r) => isLiveRunning(r) || forest.stats(r.key).running > 0);
}
