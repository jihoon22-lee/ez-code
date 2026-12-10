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
      truncated?: boolean;
      /** A live preview that began while the stream was down and may miss earlier text. */
      unverified?: boolean;
    };

/**
 * Group consecutive assistant messages (multi-step tool loops) into a single
 * cohesive visual Turn, preserving chronological part order and text offsets.
 */
export function groupMessagesIntoTurns(messages: Message[]): GroupedTurn[] {
  const turns: GroupedTurn[] = [];

  for (const msg of messages) {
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

  return turns;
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
      out.push({
        ...p,
        id: `${msg.id}:${p.id}`,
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
