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

export function paletteFilter(value: string, search: string, keywords?: string[]) {
  if (keywords?.length === 2 && keywords[0] === search.trim()) return Number(keywords[1]);
  return defaultFilter(value, search);
}
