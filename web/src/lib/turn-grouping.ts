import { summarizeTurnPerformance, type LiveStreamTiming, type TurnPerformance } from "./performance";
import type { ConversationPart, Message } from "./types";

export type GroupedTurn =
  | {
      kind: "user";
      id: string;
      /** Stable render key (survives optimistic → canonical reconciliation). */
      key: string;
      message: Message;
    }
  | {
      kind: "assistant";
      id: string;
      key: string;
      messageIds: string[];
      messages: Message[];
      text: string;
      parts: ConversationPart[];
      created?: number;
      model?: string;
      totalTokens: number;
      performance?: TurnPerformance | null;
      liveTiming?: LiveStreamTiming;
      truncated?: boolean;
      /** A live preview that began while the stream was down and may miss earlier text. */
      unverified?: boolean;
    };

/**
 * Group consecutive assistant messages (multi-step tool loops) into a single
 * cohesive visual Turn, preserving chronological part order and text offsets.
 */
export function groupMessagesIntoTurns(messages: Message[]): GroupedTurn[] {
  return groupFrom(messages, 0, []);
}

/** Groups messages[from..end) after the complete turns of messages[..from). */
function groupFrom(messages: Message[], from: number, turns: GroupedTurn[], end = messages.length): GroupedTurn[] {
  const first = turns.length;
  for (let index = from; index < end; index++) {
    const msg = messages[index];
    if (msg.role === "user") {
      turns.push({ kind: "user", id: msg.id, key: msg.clientKey ?? msg.id, message: msg });
      continue;
    }

    const prev = turns[turns.length - 1];
    if (prev && prev.kind === "assistant" && !msg.turnStart) {
      const baseOffset = prev.text.length;
      const needsSep = baseOffset > 0 && msg.text.length > 0 && !prev.text.endsWith("\n") && !msg.text.startsWith("\n");
      const sep = needsSep ? "\n\n" : "";
      const shiftedStart = baseOffset + sep.length;

      const msgParts = normalizeMessageParts(msg, shiftedStart);
      prev.messageIds.push(msg.id);
      prev.messages.push(msg);
      prev.text = prev.text + sep + msg.text;
      prev.parts.push(...msgParts);
      if (msg.model) prev.model = msg.model;
      if (msg.usage?.total) prev.totalTokens += msg.usage.total;
      if (msg.truncated) prev.truncated = true;
      if (msg.unverified) prev.unverified = true;
    } else {
      turns.push({
        kind: "assistant",
        id: msg.id,
        key: msg.clientKey ?? msg.id,
        messageIds: [msg.id],
        messages: [msg],
        text: msg.text,
        parts: normalizeMessageParts(msg, 0),
        created: msg.created,
        model: msg.model,
        totalTokens: msg.usage?.total ?? 0,
        truncated: msg.truncated,
        ...(msg.unverified ? { unverified: true } : {}),
      });
    }
  }

  for (let i = first; i < turns.length; i++) {
    const turn = turns[i];
    if (turn.kind !== "assistant") continue;
    turn.performance = summarizeTurnPerformance(turn.messages);
    let startedAt: number | undefined;
    let firstTokenAt: number | undefined;
    let firstTextAt: number | undefined;
    let chars = turn.text.length;
    for (const part of turn.parts) {
      if (part.kind === "reasoning" && part.detail) chars += part.detail.length;
    }
    for (const m of turn.messages) {
      const lt = m.liveTiming;
      if (!lt) continue;
      if (startedAt === undefined && lt.startedAt) startedAt = lt.startedAt;
      if (firstTokenAt === undefined && lt.firstTokenAt) firstTokenAt = lt.firstTokenAt;
      if (firstTextAt === undefined && lt.firstTextAt) firstTextAt = lt.firstTextAt;
    }
    if (startedAt || firstTokenAt || firstTextAt || chars > 0) {
      turn.liveTiming = { startedAt, firstTokenAt, firstTextAt, chars };
    }
  }

  return turns;
}

/** The answer a running session is at. Questions that Native has not read yet can stand below it. */
export function answerAtWork(turns: readonly GroupedTurn[]): GroupedTurn | undefined {
  for (let i = turns.length - 1; i >= 0; i--) {
    const turn = turns[i];
    if (turn.kind === "assistant") return turn;
    if (!turn.message.pending) return undefined;
  }
  return undefined;
}

/** The answers that come from another model than the one before. What came before the first one is not known. */
export function modelChanges(turns: readonly GroupedTurn[]): ReadonlySet<string> {
  const changed = new Set<string>();
  let before = "";
  for (const turn of turns) {
    if (turn.kind === "user" || !turn.model) continue;
    if (before && turn.model !== before) changed.add(turn.key);
    before = turn.model;
  }
  return changed;
}

function turnSize(turn: GroupedTurn): number {
  return turn.kind === "user" ? 1 : turn.messages.length;
}

/**
 * A grouper for one conversation that is asked again and again as text
 * streams in. It gives the same turns as groupMessagesIntoTurns, and a turn
 * whose messages are the objects they were last time is the object it was
 * last time: a streamed batch changes the last turn and leaves every other
 * one alone, so only that one is drawn again.
 *
 * Messages are compared by identity, so a caller must not change a message it
 * has passed in; buildDisplayMessages makes a new object for one it changes.
 */
export function createTurnGrouper(): (messages: Message[]) => GroupedTurn[] {
  let lastMessages: Message[] = [];
  let lastTurns: GroupedTurn[] = [];
  return (messages) => {
    if (messages === lastMessages) return lastTurns;
    const added = messages.length - lastMessages.length;
    if (added > 0 && lastMessages.length > 0 && lastMessages.every((m, i) => messages[added + i] === m)) {
      // The entire old page is still here. Only its first assistant turn
      // can cross the seam. Rebuild that turn with its new text offsets.
      const merge = lastTurns[0].kind === "assistant" && !lastMessages[0].turnStart && messages[added - 1].role !== "user";
      const turns = groupFrom(messages, 0, [], added + (merge ? turnSize(lastTurns[0]) : 0));
      for (let i = merge ? 1 : 0; i < lastTurns.length; i++) turns.push(lastTurns[i]);
      lastMessages = messages;
      lastTurns = turns;
      return turns;
    }
    let same = 0;
    const limit = Math.min(messages.length, lastMessages.length);
    while (same < limit && messages[same] === lastMessages[same]) same++;
    if (same === messages.length && same === lastMessages.length) return lastTurns;
    // A turn that ends before the first changed message is followed by the
    // message that followed it last time, so it is the turn it was. The one
    // that ends right at the change may grow, and is grouped again.
    const turns: GroupedTurn[] = [];
    let covered = 0;
    for (const turn of lastTurns) {
      const end = covered + turnSize(turn);
      if (end >= same) break;
      turns.push(turn);
      covered = end;
    }
    const kept = turns.length;
    groupFrom(messages, covered, turns);
    // Past the change, a turn can still be what it was (history read again
    // around a message that did not change).
    if (lastTurns.length > kept) {
      const before = new Map<string, GroupedTurn>();
      for (let i = kept; i < lastTurns.length; i++) before.set(lastTurns[i].key, lastTurns[i]);
      for (let i = kept; i < turns.length; i++) {
        const was = before.get(turns[i].key);
        if (was && sameTurn(was, turns[i])) turns[i] = was;
      }
    }
    lastMessages = messages;
    lastTurns = turns;
    return turns;
  };
}

/**
 * Keeps, for each key, the list last given for it: a list with the same
 * items in the same order comes back as the earlier object, and an empty one
 * as `empty`. For lists built anew on every render and handed to a memoized
 * component.
 */
export function createListKeeper<T>(empty: T[]): (key: string, list: T[]) => T[] {
  const kept = new Map<string, T[]>();
  return (key, list) => {
    if (list.length === 0) {
      kept.delete(key);
      return empty;
    }
    const was = kept.get(key);
    if (was && was.length === list.length && was.every((item, i) => item === list[i])) return was;
    kept.set(key, list);
    return list;
  };
}

/** Whether two turns of one key were grouped from the same message objects. */
function sameTurn(a: GroupedTurn, b: GroupedTurn): boolean {
  if (a.kind === "user") return b.kind === "user" && a.message === b.message;
  if (b.kind === "user") return false;
  const other = b.messages;
  return a.messages.length === other.length && a.messages.every((m, i) => m === other[i]);
}

function normalizeMessageParts(msg: Message, baseOffset: number): ConversationPart[] {
  const parts = msg.parts ?? [];
  if (parts.length === 0) {
    if (!msg.text) return [];
    return [
      {
        id: `${msg.id}:text`,
        kind: "text",
        start: baseOffset,
        end: baseOffset + msg.text.length,
      },
    ];
  }

  let consumed = 0;
  let thoughts = 0;
  const out: ConversationPart[] = [];
  for (const p of parts) {
    if (p.kind === "text") {
      const start = Math.max(consumed, p.start ?? consumed);
      const end = Math.min(msg.text.length, Math.max(start, p.end ?? msg.text.length));
      out.push({
        ...p,
        id: `${msg.id}:${p.id}`,
        start: baseOffset + start,
        end: baseOffset + end,
      });
      consumed = end;
    } else {
      // A thought has one ID on the stream and another in history.
      out.push({
        ...p,
        id: `${msg.id}:${p.kind === "reasoning" ? `thought-${thoughts++}` : p.id}`,
      });
    }
  }
  if (consumed < msg.text.length) {
    out.push({
      id: `${msg.id}:tail`,
      kind: "text",
      start: baseOffset + consumed,
      end: baseOffset + msg.text.length,
    });
  }
  return out;
}

export interface DiffLine {
  kind: "context" | "add" | "del" | "meta";
  text: string;
  oldNum: number | null;
  newNum: number | null;
}

export interface SplitDiffRow {
  left: DiffLine | null;
  right: DiffLine | null;
}

export interface DiffHunk {
  index: number;
  header: string;
  patch: string;
  lines: DiffLine[];
  added: number;
  deleted: number;
}

export interface ParsedUnifiedDiff {
  fileHeader: string;
  hunks: DiffHunk[];
  added: number;
  deleted: number;
}

const HUNK_HEADER_RE = /^@@ -(\d+)(?:,\d+)? \+(\d+)(?:,\d+)? @@/;

export function parseUnifiedDiffHunks(raw: string): ParsedUnifiedDiff {
  if (!raw) return { fileHeader: "", hunks: [], added: 0, deleted: 0 };
  const allLines = raw.split("\n");
  const headerLines: string[] = [];
  const rawHunks: { header: string; rawLines: string[] }[] = [];
  let current: { header: string; rawLines: string[] } | null = null;

  for (const line of allLines) {
    if (line.startsWith("@@ ")) {
      current = { header: line, rawLines: [line] };
      rawHunks.push(current);
    } else if (current) {
      current.rawLines.push(line);
    } else {
      headerLines.push(line);
    }
  }

  // Drop trailing empty line from final split if present
  if (rawHunks.length > 0) {
    const last = rawHunks[rawHunks.length - 1];
    if (last.rawLines.length > 1 && last.rawLines[last.rawLines.length - 1] === "") {
      last.rawLines.pop();
    }
  }

  const fileHeader = headerLines.join("\n");
  let totalAdded = 0;
  let totalDeleted = 0;

  const hunks: DiffHunk[] = rawHunks.map((rh, index) => {
    const match = HUNK_HEADER_RE.exec(rh.header);
    let oldLine = match ? Number(match[1]) : 1;
    let newLine = match ? Number(match[2]) : 1;
    let added = 0;
    let deleted = 0;
    const lines: DiffLine[] = [];

    for (let i = 1; i < rh.rawLines.length; i++) {
      const l = rh.rawLines[i];
      if (l.startsWith("+")) {
        added++;
        totalAdded++;
        lines.push({ kind: "add", text: l.slice(1), oldNum: null, newNum: newLine++ });
      } else if (l.startsWith("-")) {
        deleted++;
        totalDeleted++;
        lines.push({ kind: "del", text: l.slice(1), oldNum: oldLine++, newNum: null });
      } else if (l.startsWith("\\")) {
        lines.push({ kind: "meta", text: l, oldNum: null, newNum: null });
      } else {
        const text = l.startsWith(" ") ? l.slice(1) : l;
        lines.push({ kind: "context", text, oldNum: oldLine++, newNum: newLine++ });
      }
    }

    const patch = (fileHeader ? `${fileHeader}\n` : "") + rh.rawLines.join("\n") + "\n";
    return { index, header: rh.header, patch, lines, added, deleted };
  });

  return { fileHeader, hunks, added: totalAdded, deleted: totalDeleted };
}

export function buildSplitRows(lines: DiffLine[]): SplitDiffRow[] {
  const rows: SplitDiffRow[] = [];
  let i = 0;
  while (i < lines.length) {
    const cur = lines[i];
    if (cur.kind === "context" || cur.kind === "meta") {
      rows.push({ left: cur, right: cur });
      i++;
      continue;
    }
    const dels: DiffLine[] = [];
    const adds: DiffLine[] = [];
    while (i < lines.length && lines[i].kind === "del") {
      dels.push(lines[i++]);
    }
    while (i < lines.length && lines[i].kind === "add") {
      adds.push(lines[i++]);
    }
    const maxLen = Math.max(dels.length, adds.length);
    for (let k = 0; k < maxLen; k++) {
      rows.push({ left: dels[k] ?? null, right: adds[k] ?? null });
    }
  }
  return rows;
}
