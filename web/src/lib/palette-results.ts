import { defaultFilter } from "cmdk";
import type { Session } from "./types";
import { isOpen, type NoteRow, type TaskRow } from "./work";

export interface SearchItem {
  kind: "session" | "task" | "project";
  id: string;
  project: string;
  title: string;
  session?: string;
  workspace?: string;
  provider?: string;
}

export interface PaletteMessageHit {
  session: string;
  project: string;
  provider?: string;
  messageId?: string;
  title?: string;
  snippet: string;
  updated?: number;
}

export interface PaletteSearch {
  items?: SearchItem[];
  messages?: PaletteMessageHit[];
  messageCoverage?: {
    complete: number;
    sessions: number;
    characters: number;
    maxBytes?: number;
    chunked?: boolean;
  };
}

interface PaletteHit {
  kind: "session" | "task" | "message";
  session: Session;
  label: string;
  score: number;
  messageId?: string;
}

// One destination per session. A server hit may match a path, a task or
// indexed text that is absent from the label. Don't filter that label twice.
export function paletteResults(
  sessions: Session[], projects: ReadonlyMap<string, string>, query: string, response?: PaletteSearch,
) {
  const q = query.trim().toLowerCase();
  const visible = new Map<string, Session>();
  for (const session of sessions) {
    if (!session.archived && !visible.has(session.key)) visible.set(session.key, session);
  }
  const matches = new Map<string, PaletteHit>();
  const add = (hit: PaletteHit) => {
    if ((matches.get(hit.session.key)?.score ?? 0) < hit.score) matches.set(hit.session.key, hit);
  };

  for (const s of visible.values()) {
    const label = s.title || "제목 없는 세션";
    const exact = q && (s.key.toLowerCase() === q || label.toLowerCase() === q);
    const score = !q || exact ? 1 : defaultFilter(`${label} ${projects.get(s.project) ?? ""} ${s.key}`, q);
    if (score > 0) add({ kind: "session", session: s, label, score });
  }
  if (q) {
    for (const item of response?.items ?? []) {
      if (item.kind !== "session" && item.kind !== "task") continue;
      const s = visible.get(item.session ?? item.id);
      if (!s || item.project !== s.project || (item.workspace && item.workspace !== s.workspace) ||
          (item.provider && item.provider !== s.provider)) continue;
      if (item.kind === "task") {
        add({ kind: "task", session: s, label: item.title || s.title, score: item.id.toLowerCase() === q ? 1 : 0.91 });
      } else {
        add({ kind: "session", session: s, label: s.title || "제목 없는 세션", score: 0.92 });
      }
    }
    for (const item of response?.messages ?? []) {
      const s = visible.get(item.session);
      if (s && s.project === item.project && item.snippet) {
        add({ kind: "message", session: s, label: item.snippet, score: 0.9, messageId: item.messageId });
      }
    }
  }
  const ranked = [...matches.values()].sort((a, b) => b.score - a.score);
  return {
    sessions: ranked.filter((h) => h.kind === "session").slice(0, 200),
    tasks: ranked.filter((h) => h.kind === "task").slice(0, 20),
    messages: ranked.filter((h) => h.kind === "message").slice(0, 8),
  };
}

type Listed<T> = T & { project: string };

/**
 * Tasks by "#12" or the words of their title, and notes by those of theirs:
 * what is open first, then what changed last. Nothing until something is typed.
 */
export function paletteWork<T extends Listed<TaskRow>, N extends Listed<NoteRow>>(tasks: readonly T[], notes: readonly N[], query: string) {
  const q = query.trim().toLowerCase();
  if (!q) return [];
  const words = q.split(/\s+/);
  const score = (title: string) => {
    const text = title.toLowerCase();
    return text.startsWith(q) ? 0.95 : words.every((w) => text.includes(w)) ? 0.93 : 0;
  };
  const hits = [
    ...tasks.map((task) => ({ kind: "task" as const, item: task, score: q === `#${task.number}` || q === String(task.number) ? 1 : score(task.title), open: isOpen(task) })),
    ...notes.map((note) => ({ kind: "note" as const, item: note, score: score(note.title), open: true })),
  ];
  return hits
    .filter((h) => h.score > 0)
    .sort((a, b) => b.score - a.score || Number(b.open) - Number(a.open) || b.item.updated - a.item.updated)
    .slice(0, 8);
}

/** A row of the palette, as far as it matters for finding it. */
export interface PaletteText {
  /** No other row has it. */
  id: string;
  label: string;
  /** What is behind it, in a few words. */
  about?: string;
  /** Where it belongs. It is shown, but not searched. */
  place?: string;
  /** Other words people look for it by. */
  words?: string;
  /** How well it fits, where that was found out already. */
  score?: number;
}

export interface PaletteGroup<Row extends PaletteText = PaletteText> {
  id: string;
  heading: string;
  rows: Row[];
  /** A long list shows its best rows first; the others stand behind everything else, under this heading. */
  others?: string;
}

/** So many rows of a long list stand before the other groups. */
export const BEST_ROWS = 8;

function fits({ label, about, words, score }: PaletteText, q: string): number {
  if (score !== undefined) return score;
  if (label.toLowerCase() === q) return 1;
  // What a row is called counts a little more than what is said about it.
  return Math.max(defaultFilter(label, q), 0.95 * defaultFilter([label, about, words].filter(Boolean).join(" "), q));
}

/**
 * The rows that fit the query, the best first, and the groups by their best
 * row: what is called just like the query stands on top, whatever arrives
 * later. Groups and rows that fit equally well stay in the order given.
 */
export function rankPalette<Row extends PaletteText>(groups: readonly PaletteGroup<Row>[], query: string): PaletteGroup<Row>[] {
  const q = query.trim().toLowerCase();
  if (!q) return groups.filter((g) => g.rows.length > 0);
  const ranked = groups
    .map((g) => {
      const hits = g.rows.map((row) => ({ row, score: fits(row, q) })).filter((h) => h.score > 0).sort((a, b) => b.score - a.score);
      return { group: g, best: hits[0]?.score ?? 0, rows: hits.map((h) => h.row) };
    })
    .filter((g) => g.rows.length > 0)
    .sort((a, b) => b.best - a.best);
  return [
    ...ranked.map(({ group, rows }) => ({ ...group, rows: group.others ? rows.slice(0, BEST_ROWS) : rows })),
    ...ranked.filter(({ group, rows }) => group.others && rows.length > BEST_ROWS).map(({ group, rows }) => ({ id: `${group.id}-others`, heading: group.others!, rows: rows.slice(BEST_ROWS) })),
  ];
}
