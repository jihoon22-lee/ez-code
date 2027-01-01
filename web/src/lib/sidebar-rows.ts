// What the list of the sidebar is made of: which rows there are, in which
// order, and how high each is (LeftSidebar.tsx draws them). A row is known by
// its session's key and reads the rest itself, so a session at work changes
// its own row and not the list.
import { matchWithAncestors, type SessionForest } from "./session-forest";
import type { ListedSession } from "./session-list";
import type { Project, Session } from "./types";
import { basename, primaryWorkspace, workspaceLabel } from "./utils";

export type SidebarRow =
  /** The heading of the pinned sessions. */
  | { kind: "pinned"; key: string }
  | {
      kind: "project";
      key: string;
      project: Project;
      /** How many sessions it has here; the pinned ones stand above. */
      count: number;
      /** Their keys, one per line; only for a folded Project. */
      roots: string;
      folded: boolean;
    }
  | {
      kind: "session";
      key: string;
      session: string;
      /** Two when something is to be said of it below the title. */
      lines: 1 | 2;
      /** Where it works, when that is not the Project's own folder. */
      branch: string;
      depth: number;
      /** Sub-agents directly under it. */
      children: number;
      /** All sub-agents below it. */
      below: number;
      unfolded: boolean;
    }
  | { kind: "empty"; key: string; text: string };

/** Favorites first, then the order the user gave them. */
export function sortProjects(projects: readonly Project[]): Project[] {
  return [...projects].sort(
    (a, b) =>
      Number(Boolean(b.favorite)) - Number(Boolean(a.favorite)) || (a.order ?? 0) - (b.order ?? 0) || a.name.localeCompare(b.name),
  );
}

/** Case and the two ways to store a Korean syllable make no difference. */
const plain = (text: string) => text.normalize("NFC").toLowerCase();

/** The words of a search; each has to be found, in any order. */
export function searchWords(query: string): string[] {
  return plain(query).split(/\s+/).filter(Boolean);
}

export function hasWords(text: string, words: readonly string[]): boolean {
  const all = plain(text);
  return words.every((word) => all.includes(word));
}

/** What a session is found by: all that its row shows, or tells when it is pointed at. */
export function searchText(session: Pick<Session, "title" | "workspace" | "provider" | "model">, project: Project | undefined, provider: string): string {
  const ws = project?.workspaces.find((w) => w.id === session.workspace);
  return [session.title, project?.name, ws?.branch, ws && basename(ws.directory), provider, session.provider, session.model].filter(Boolean).join("\n");
}

export interface SidebarContent {
  /** In the order they are shown. */
  projects: readonly Project[];
  /** Of the sessions in use, or of the archived ones. */
  forest: SessionForest;
  archived: boolean;
  words: readonly string[];
  /** Keys of the sessions a search found; not read without words. */
  found: ReadonlySet<string>;
  pinned: Readonly<Record<string, boolean>>;
  /** Projects the user folded. */
  folded: Readonly<Record<string, boolean>>;
  /** Sessions whose sub-agents the user unfolded. */
  unfolded: Readonly<Record<string, boolean>>;
  /** Sessions with something to say below the title. */
  tall: ReadonlySet<string>;
}

export function sidebarRows({ projects, forest, archived, words, found, pinned, folded, unfolded, tall }: SidebarContent): SidebarRow[] {
  const searching = words.length > 0;
  const match = searching ? matchWithAncestors(forest, (s) => found.has(s.key)) : null;
  const shown = (s: ListedSession) => !match || match.visible.has(s.key);
  const place = new Map(projects.map((project) => [project.id, { project, roots: [] as ListedSession[], pins: 0 }]));

  // A pinned session stands at the top and not in its Project as well. The
  // archive is looked through by Project: what is pinned there stays in its own.
  const pins: ListedSession[] = [];
  for (const root of forest.roots) {
    const at = place.get(root.project);
    if (!at || !shown(root)) continue;
    if (!archived && pinned[root.key]) {
      pins.push(root);
      at.pins++;
    } else at.roots.push(root);
  }

  const rows: SidebarRow[] = [];
  const add = (s: ListedSession, depth: number) => {
    const project = place.get(s.project)!.project;
    const ws = project.workspaces.find((w) => w.id === s.workspace);
    const children = (forest.children.get(s.key) ?? []).filter(shown);
    const open = children.length > 0 && Boolean(unfolded[s.key] || match?.expand.has(s.key));
    rows.push({
      kind: "session",
      key: `s:${s.key}`,
      session: s.key,
      lines: depth === 0 && tall.has(s.key) ? 2 : 1,
      // A sub-agent works where the session that sent it does.
      branch: depth === 0 && ws && ws !== primaryWorkspace(project) ? ws.branch || workspaceLabel(ws) : "",
      depth,
      children: children.length,
      below: children.length ? forest.descendants(s.key).length : 0,
      unfolded: open,
    });
    if (open) for (const child of children) add(child, depth + 1);
  };

  if (pins.length) rows.push({ kind: "pinned", key: "pinned" });
  for (const s of pins) add(s, 0);
  for (const { project, roots, pins: above } of place.values()) {
    if (searching && !roots.length && !hasWords(project.name, words)) continue;
    // What was looked for is not hidden in a folded Project.
    const closed = !searching && Boolean(folded[project.id]);
    rows.push({ kind: "project", key: `p:${project.id}`, project, count: roots.length, roots: closed ? roots.map((r) => r.key).join("\n") : "", folded: closed });
    if (closed) continue;
    for (const s of roots) add(s, 0);
    if (!roots.length) rows.push({ kind: "empty", key: `e:${project.id}`, text: above ? "고정한 세션만 있습니다" : archived ? "보관한 세션 없음" : "세션 없음" });
  }
  return rows;
}

/** px, with a mouse and with a finger. */
const HEIGHTS = { pinned: [28, 32], project: [36, 48], empty: [26, 32], agent: [28, 44], one: [32, 44], two: [50, 58] } as const;

/**
 * How high a row is. It is told and not measured: a row that is drawn first
 * and then found to be higher moves everything below it under the hand.
 */
export function rowHeight(row: SidebarRow, touch: boolean): number {
  const kind = row.kind !== "session" ? row.kind : row.depth > 0 ? "agent" : row.lines === 2 ? "two" : "one";
  return HEIGHTS[kind][touch ? 1 : 0];
}

/**
 * The sessions of `was` as they are now, in the order they had. Those that are
 * gone are left out, and new ones are not there yet.
 */
export function inPlace(was: readonly ListedSession[], now: readonly ListedSession[]): ListedSession[] {
  const current = new Map(now.map((s) => [s.key, s]));
  return was.flatMap((before) => {
    const s = current.get(before.key);
    if (!s) return [];
    return s.updated === before.updated ? s : { ...s, updated: before.updated };
  });
}

/**
 * How far the rows between `top` and `bottom` moved, as most of them did. The
 * list is scrolled as far, so that what the user looks at stays where it is
 * while rows above come, go and grow.
 */
export function shiftOf(before: readonly SidebarRow[], after: readonly SidebarRow[], touch: boolean, top: number, bottom: number): number {
  const begins = new Map<string, number>();
  let end = 0;
  for (const row of after) {
    begins.set(row.key, end);
    end += rowHeight(row, touch);
  }
  const moved = new Map<number, number>();
  end = 0;
  for (const row of before) {
    const begin = end;
    end += rowHeight(row, touch);
    if (end <= top || begin >= bottom) continue;
    const now = begins.get(row.key);
    if (now !== undefined) moved.set(now - begin, (moved.get(now - begin) ?? 0) + 1);
  }
  let shift = 0;
  for (const [by, rows] of moved) if (rows > (moved.get(shift) ?? 0)) shift = by;
  return shift;
}
