import type { ConversationPart, LiveToolUpdate, Message } from "./types";

// Pure transcript reconciliation for ChatPane. Canonical history (REST),
// the live SSE overlay and locally sent prompts are merged here so every
// rule can be tested without a DOM.
//
// Prompt identity (verified on OpenCode 2.2.5 and 2.4.3): the 202 receipt's
// messageID is the ID of the user message in history. A prompt sent during a
// run waits in Native's inbox and reaches history only after the current
// assistant message ends, so an accepted prompt may stay pending for a while.

export type PendingState = "sending" | "accepted" | "uncertain" | "failed";

export interface PendingPrompt {
  /** Render key of the bubble; kept by the canonical message that replaces it. */
  key: string;
  requestId: string;
  messageId?: string;
  text: string;
  parts: ConversationPart[];
  state: PendingState;
  error?: string;
  /**
   * definite: the Daemon answered with a rejection, nothing reached Native.
   * indeterminate: the response was lost; the prompt may have been stored.
   */
  failure?: "definite" | "indeterminate";
  /** Accepted, but missing from history read after its run ended. */
  stale?: boolean;
  /** False when history will not use the receipt ID (slash commands, ID-less receipts). */
  matchById: boolean;
  /** Canonical user message IDs known when the prompt was sent. */
  baselineUserIds: string[];
  /** Order among live-only messages and other pending prompts. */
  seq: number;
  steer: boolean;
  /** A Native command (sent without the message ID). */
  command?: boolean;
  /**
   * Uncertain, and the Daemon no longer follows it
   * (prompt-receipt-unresolved-v1): only a later read or history can still
   * settle it.
   */
  unresolved?: boolean;
}

export interface LiveMeta {
  seq: number;
  /** Run counter of the pane when the message was first seen; 0 = unknown. */
  run: number;
}

export interface LiveMessage extends LiveMeta {
  text?: string;
  truncated?: boolean;
  /** The preview began while the stream was down and may miss earlier text. */
  unverified?: boolean;
  startedAt?: number;
  firstTokenAt?: number;
  firstTextAt?: number;
}

export interface LiveOverlay {
  messages: Record<string, LiveMessage>;
  current: string;
  reasoning: { id: string; text: string } | null;
  tools: Record<string, LiveToolUpdate & { seq: number }>;
  /** First message ID seen in each observed run. */
  runStarts: Record<number, string>;
}

export const EMPTY_OVERLAY: LiveOverlay = { messages: {}, current: "", reasoning: null, tools: {}, runStarts: {} };

let tailSeq = 0;
/** Monotonic order shared by live messages and pending prompts. */
export function nextTailSeq() {
  return ++tailSeq;
}

export interface HistoryPage {
  messages: Message[];
  olderCursor: string;
  /** True when the cached tail was trimmed while inactive; next head read replaces it cleanly. */
  trimmed?: boolean;
}

export interface HistoryResponse {
  messages?: Message[];
  older?: string;
  next?: string;
  offline?: boolean;
}

/** Removes repeated IDs, keeping the first position and the latest data. */
export function dedupeMessages(list: Message[]): Message[] {
  const index = new Map<string, number>();
  const out: Message[] = [];
  for (const m of list) {
    const at = index.get(m.id);
    if (at === undefined) {
      index.set(m.id, out.length);
      out.push(m);
    } else {
      out[at] = m;
    }
  }
  return out.length === list.length ? list : out;
}

/**
 * Applies a head-page response. An offline response never replaces what is
 * shown. The head page is authoritative from its first message on; messages
 * before it (older pages already loaded) stay when the page overlaps them.
 */
export function applyHistoryHead(prev: HistoryPage, res: HistoryResponse): HistoryPage & { offline: boolean } {
  if (res.offline) return { ...prev, offline: true };
  const head = dedupeMessages(res.messages ?? []);
  const headCursor = res.older ?? res.next ?? "";
  if (head.length > 0 && !prev.trimmed) {
    const at = prev.messages.findIndex((m) => m.id === head[0].id);
    if (at > 0) {
      const inHead = new Set(head.map((m) => m.id));
      const prefix = prev.messages.slice(0, at).filter((m) => !inHead.has(m.id));
      return { messages: [...prefix, ...head], olderCursor: prev.olderCursor, offline: false };
    }
  }
  return { messages: head, olderCursor: headCursor, offline: false };
}

export function mergeOlderPage(prev: Message[], res: HistoryResponse): HistoryPage {
  // Index only the incoming page. Repeated IDs retain their first position
  // and last value, and a newer copy already on screen always wins.
  const older = new Map<string, Message>();
  for (const row of res.messages ?? []) older.set(row.id, row);
  for (const row of prev) older.delete(row.id);
  return { messages: older.size ? [...older.values(), ...prev] : prev, olderCursor: res.older ?? res.next ?? "" };
}

function remember(o: LiveOverlay, id: string, meta: LiveMeta): Pick<LiveOverlay, "messages" | "runStarts"> {
  if (o.messages[id]) return { messages: o.messages, runStarts: o.runStarts };
  const runStarts = meta.run > 0 && !o.runStarts[meta.run] ? { ...o.runStarts, [meta.run]: id } : o.runStarts;
  return { messages: { ...o.messages, [id]: { seq: meta.seq, run: meta.run } }, runStarts };
}

export interface LiveTimingHint {
  startedAt?: number;
  firstTokenAt?: number;
  firstTextAt?: number;
}

function mergeLiveTiming(prev: LiveMessage, timing?: LiveTimingHint): Pick<LiveMessage, "startedAt" | "firstTokenAt" | "firstTextAt"> {
  const startedAt = prev.startedAt ?? timing?.startedAt;
  const firstTokenAt = prev.firstTokenAt ?? timing?.firstTokenAt;
  const firstTextAt = prev.firstTextAt ?? timing?.firstTextAt;
  return {
    ...(startedAt ? { startedAt } : {}),
    ...(firstTokenAt ? { firstTokenAt } : {}),
    ...(firstTextAt ? { firstTextAt } : {}),
  };
}

export function overlayWithText(
  o: LiveOverlay,
  id: string,
  text: string,
  truncated: boolean | undefined,
  meta: LiveMeta,
  unverified?: boolean,
  timing?: LiveTimingHint,
): LiveOverlay {
  const base = remember(o, id, meta);
  const prev = base.messages[id];
  return {
    ...o,
    ...base,
    current: id,
    messages: {
      ...base.messages,
      [id]: { ...prev, text, truncated, unverified, ...mergeLiveTiming(prev, timing) },
    },
  };
}

export function overlayWithReasoning(o: LiveOverlay, id: string, text: string, meta: LiveMeta, timing?: LiveTimingHint): LiveOverlay {
  const base = remember(o, id, meta);
  const prev = base.messages[id];
  return {
    ...o,
    ...base,
    messages: timing
      ? { ...base.messages, [id]: { ...prev, ...mergeLiveTiming(prev, timing) } }
      : base.messages,
    reasoning: { id, text },
  };
}

export function overlayWithTool(o: LiveOverlay, update: LiveToolUpdate, meta: LiveMeta): LiveOverlay {
  const base = update.messageID ? remember(o, update.messageID, meta) : {};
  const key = update.call || update.name;
  const prev = o.tools[key];
  const seq = prev?.seq ?? meta.seq;
  // A running tool's update without output (the Daemon reports a shell as soon
  // as it finds it, before it printed anything) keeps the output already shown.
  const keep = update.output === undefined && update.status === "running" && prev?.output !== undefined;
  return { ...o, ...base, tools: { ...o.tools, [key]: { ...update, ...(keep ? { output: prev?.output } : {}), seq } } };
}

export function overlayIsEmpty(o: LiveOverlay): boolean {
  return Object.keys(o.messages).length === 0 && !o.reasoning && Object.keys(o.tools).length === 0;
}

const FINAL_TOOL = new Set(["completed", "error", "failed", "cancelled", "canceled"]);

/**
 * Drops overlay entries that canonical history now covers: text at least as
 * long, reasoning at least as long, tools in a final state. Returns the same
 * object when nothing changed.
 */
export function retireOverlay(o: LiveOverlay, canonical: Message[]): LiveOverlay {
  if (overlayIsEmpty(o)) return o;
  const byId = new Map(canonical.map((m) => [m.id, m]));
  const canonicalTools = new Map<string, ConversationPart>();
  for (const m of canonical) {
    for (const p of m.parts ?? []) {
      if (p.kind !== "reasoning" && p.call) canonicalTools.set(p.call, p);
    }
  }
  let changed = false;
  const tools: LiveOverlay["tools"] = {};
  for (const [key, t] of Object.entries(o.tools)) {
    const part = t.call ? canonicalTools.get(t.call) : undefined;
    if (part && FINAL_TOOL.has(part.status ?? "")) changed = true;
    else tools[key] = t;
  }
  const toolMessages = new Set(Object.values(tools).map((t) => t.messageID).filter(Boolean));
  let reasoning = o.reasoning;
  if (reasoning) {
    const part = byId.get(reasoning.id)?.parts?.find((p) => p.kind === "reasoning");
    if (part && (part.detail?.length ?? 0) >= reasoning.text.length) {
      reasoning = null;
      changed = true;
    }
  }
  const messages: LiveOverlay["messages"] = {};
  for (const [id, live] of Object.entries(o.messages)) {
    const m = byId.get(id);
    const textDone = live.text === undefined || (m !== undefined && m.text.length >= live.text.length);
    if (m && textDone && !toolMessages.has(id) && reasoning?.id !== id) {
      changed = true;
      continue;
    }
    messages[id] = live;
  }
  if (!changed) return o;
  const current = messages[o.current] ? o.current : "";
  return { ...o, messages, tools, reasoning, current };
}

const MESSAGE_ID = /^msg_[A-Za-z0-9]+$/;

/**
 * Reads a prompt receipt (202 body or GET …/prompt-receipts/{id}). Old
 * Gateways answer 202 without a body. `unseen` means the Daemon never stored
 * the request ID; any other unknown status is not proof of acceptance.
 */
export function receiptOutcome(body: unknown): {
  state: PendingState;
  messageId?: string;
  error?: string;
  unseen?: boolean;
  abandoned?: boolean;
  unresolved?: boolean;
} {
  if (body === undefined || body === null || body === "") return { state: "accepted" };
  const rec = typeof body === "object" ? (body as { messageID?: unknown; status?: unknown; unresolved?: unknown }) : {};
  const messageId = typeof rec.messageID === "string" && MESSAGE_ID.test(rec.messageID) ? rec.messageID : undefined;
  // Closed as rejected when Native refused the dispatch, or answered later
  // that it does not have the message: either way Native never took it. The
  // receipt carries no further reason.
  if (rec.status === "rejected") return { state: "failed", error: "Provider가 메시지를 받지 않았습니다." };
  if (rec.status === "unseen") return { state: "failed", unseen: true, error: "요청이 전달되지 않았습니다." };
  // Fenced by the client (POST …/abandon): the ID can never be dispatched.
  if (rec.status === "abandoned") return { state: "failed", abandoned: true, error: "요청이 취소되었습니다." };
  const state: PendingState = rec.status === "accepted" ? "accepted" : "uncertain";
  // Uncertain, and the Daemon no longer follows it (prompt-receipt-unresolved-v1).
  const unresolved = state === "uncertain" && rec.unresolved === true ? { unresolved: true } : {};
  return messageId ? { state, messageId, ...unresolved } : { state, ...unresolved };
}

/**
 * Resolves pending prompts that reached canonical history. Returns the
 * prompts still pending and [messageId, renderKey] aliases for resolved ones.
 */
export function reconcilePending<T extends PendingPrompt>(
  pending: readonly T[],
  canonical: Message[],
  canonicalUsers?: readonly Message[],
) {
  if (pending.length === 0) return { remaining: pending, aliases: [] as [string, string][] };
  const users = canonicalUsers ?? canonical.filter((m) => m.role === "user");
  const userIds = new Set(users.map((m) => m.id));
  const reserved = new Set(pending.map((p) => p.messageId).filter((id): id is string => Boolean(id)));
  const claimed = new Set<string>();
  const aliases: [string, string][] = [];
  const remaining: T[] = [];
  for (const p of [...pending].sort((a, b) => a.seq - b.seq)) {
    if (p.state === "failed" && p.failure !== "indeterminate") {
      remaining.push(p);
      continue;
    }
    if (p.messageId && userIds.has(p.messageId)) {
      claimed.add(p.messageId);
      aliases.push([p.messageId, p.key]);
      continue;
    }
    // Without a usable ID (still sending, command, ID-less receipt) a new
    // user message with the same text claims the prompt; commands and
    // ID-less receipts fall back to the first new user message.
    if (!p.matchById || !p.messageId) {
      const baseline = new Set(p.baselineUserIds);
      const fresh = users.filter((m) => !baseline.has(m.id) && !claimed.has(m.id) && !reserved.has(m.id));
      const fallback = !p.matchById && p.state !== "sending" && p.state !== "failed" ? fresh[0] : undefined;
      const match = fresh.find((m) => m.text.trim() === p.text.trim()) ?? fallback;
      if (match) {
        claimed.add(match.id);
        aliases.push([match.id, p.key]);
        continue;
      }
    }
    remaining.push(p);
  }
  if (remaining.length === pending.length) return { remaining: pending, aliases };
  return { remaining: pending.filter((p) => remaining.includes(p)), aliases };
}

/**
 * After a run ended and history was read again, accepted prompts sent before
 * the run ended that are still missing get an explanation and actions (a
 * steer dropped by an interrupt, a receipt that stayed uncertain). They are
 * never removed automatically and still resolve if they land later.
 */
export function markStalePending<T extends PendingPrompt>(pending: readonly T[], idleSeq: number): readonly T[] {
  let changed = false;
  const next = pending.map((p) => {
    if (p.stale || p.seq >= idleSeq || (p.state !== "accepted" && p.state !== "uncertain") || !p.matchById) return p;
    changed = true;
    return { ...p, stale: true };
  });
  return changed ? next : pending;
}

/**
 * Bounded fallback for prompts that history cannot match by ID: once the run
 * that started after them has finished and history was read, drop them.
 */
export function expireUnmatchedCommands<T extends PendingPrompt>(pending: readonly T[], beforeSeq: number): readonly T[] {
  const next = pending.filter((p) => p.matchById || p.state === "failed" || p.state === "sending" || p.seq >= beforeSeq);
  return next.length === pending.length ? pending : next;
}

// The part has the ID history will give it: a line stays the line it is, open
// or not, when the page reads the call from there.
function livePart(t: LiveToolUpdate): ConversationPart {
  return { id: t.call || `live-tool-${t.name}`, kind: "tool", call: t.call, name: t.name, status: t.status, title: t.summary, output: t.output, error: t.error };
}

function withLive(existing: Message, live: LiveMessage | undefined, overlay: LiveOverlay, tools: LiveToolUpdate[]): Message {
  const liveText = live?.text;
  const shownLive = liveText !== undefined && liveText.length >= existing.text.length;
  const text = shownLive ? liveText : existing.text;
  // Only a preview still ahead of history can be missing text; history that
  // holds as much is the Native's own copy.
  const unverified = shownLive && live?.unverified && liveText !== existing.text ? true : undefined;
  const reasoning = overlay.reasoning?.id === existing.id ? overlay.reasoning : null;
  const liveTiming =
    live && (live.startedAt || live.firstTokenAt || live.firstTextAt)
      ? { startedAt: live.startedAt, firstTokenAt: live.firstTokenAt, firstTextAt: live.firstTextAt }
      : undefined;
  if (text === existing.text && !reasoning && tools.length === 0 && !(live?.truncated && !existing.truncated) && !liveTiming) return existing;
  const parts = existing.parts ? [...existing.parts] : [];
  if (reasoning) {
    const at = parts.findIndex((p) => p.kind === "reasoning");
    if (at < 0) parts.unshift({ id: "live-reason", kind: "reasoning", status: "streaming", detail: reasoning.text });
    else if (reasoning.text.length >= (parts[at].detail?.length ?? 0)) parts[at] = { ...parts[at], detail: reasoning.text };
  }
  for (const t of tools) {
    const key = t.call || t.name;
    const at = parts.findIndex((p) => (p.kind === "tool" || p.kind === "shell" || p.kind === "patch") && (p.call === key || (!p.call && p.name === t.name)));
    if (at >= 0) {
      const prev = parts[at];
      parts[at] = {
        ...prev,
        call: t.call || prev.call,
        name: t.name || prev.name,
        status: t.status || prev.status,
        title: t.summary ?? prev.title,
        output: t.output ?? prev.output,
        error: t.error ?? prev.error,
      };
    } else {
      parts.push(livePart(t));
    }
  }
  return {
    ...existing,
    text,
    truncated: existing.truncated || live?.truncated,
    ...(unverified ? { unverified } : {}),
    ...(liveTiming ? { liveTiming } : {}),
    parts,
  };
}

function pendingMessage(p: PendingPrompt): Message {
  return {
    id: p.key,
    clientKey: p.key,
    role: "user",
    text: p.text,
    parts: p.parts,
    pending: p.state,
    pendingSteer: p.steer || undefined,
    pendingError: p.error,
    pendingStale: p.stale || undefined,
    pendingUnresolved: (p.state === "uncertain" && p.unresolved) || undefined,
    pendingCommand: p.command || undefined,
  };
}

// OpenCode 2.2.5 / 2.4.3 `finish` enum: stop, length, tool-calls,
// content-filter, error, unknown. Only values that end a turn count;
// tool-calls, unknown and absent values keep the turn open.
const TERMINAL_FINISH = new Set(["stop", "length", "content-filter", "error"]);

function terminalFinish(m: Message | undefined) {
  return TERMINAL_FINISH.has(m?.finish ?? "");
}

/**
 * Canonical history + live overlay + pending prompts → display list.
 * Live-only messages and pending prompts form the tail, ordered by when they
 * were first seen: an idle send precedes its answer, a steer follows the
 * output that was streaming when it was sent.
 */
export function buildDisplayMessages(
  canonical: Message[],
  overlay: LiveOverlay,
  pending: readonly PendingPrompt[],
  aliases: ReadonlyMap<string, string>,
): Message[] {
  return createDisplayBuilder()(canonical, overlay, pending, aliases);
}

/**
 * `buildDisplayMessages` for one transcript, called again for every batch
 * of streamed text. While history stays the same list, which is the case
 * during a run, what depends only on it (its IDs and user messages, and the
 * history with the prompts' render keys) is kept from the call before, and a
 * batch costs a copy of that list plus the messages the live overlay touches.
 * The result equals `buildDisplayMessages`'s, message for message.
 */
export function createDisplayBuilder() {
  let history: Message[] | null = null;
  // Every position of an ID: history should not repeat one, but if it did,
  // each copy is shown live as the plain map would show it.
  let index = new Map<string, number[]>();
  let users: Message[] = [];
  let keyed: { aliases: ReadonlyMap<string, string>; fresh: string; list: Message[] } | null = null;
  return function build(
    canonical: Message[],
    overlay: LiveOverlay,
    pending: readonly PendingPrompt[],
    aliases: ReadonlyMap<string, string>,
  ): Message[] {
    if (canonical !== history) {
      history = canonical;
      index = new Map();
      canonical.forEach((m, i) => {
        const at = index.get(m.id);
        if (at) at.push(i);
        else index.set(m.id, [i]);
      });
      users = canonical.filter((m) => m.role === "user");
      keyed = null;
    }
    // Reconcile here too, so a render that sees new history before the store
    // has resolved the prompt neither duplicates nor re-keys it.
    const { remaining, aliases: fresh } = reconcilePending(pending, canonical, users);
    const freshKey = fresh.map(([id, key]) => `${id}\u0000${key}`).join("\u0001");
    if (!keyed || keyed.aliases !== aliases || keyed.fresh !== freshKey) {
      const resolved = new Map(aliases);
      for (const [id, key] of fresh) resolved.set(id, key);
      keyed = {
        aliases,
        fresh: freshKey,
        list: resolved.size === 0 ? canonical : canonical.map((m) => {
          const key = resolved.get(m.id);
          return key && m.clientKey !== key ? { ...m, clientKey: key } : m;
        }),
      };
    }
    return withOverlay(keyed.list, index, overlay, remaining);
  };
}

/** History (with render keys) + live overlay + unresolved prompts → display list. */
function withOverlay(base: Message[], index: ReadonlyMap<string, readonly number[]>, overlay: LiveOverlay, remaining: readonly PendingPrompt[]): Message[] {
  const toolsByMessage = new Map<string, LiveToolUpdate[]>();
  const orphanTools: (LiveToolUpdate & { seq: number })[] = [];
  for (const t of Object.values(overlay.tools)) {
    const target = t.messageID || overlay.current;
    if (!target) {
      orphanTools.push(t);
      continue;
    }
    const list = toolsByMessage.get(target);
    if (list) list.push(t);
    else toolsByMessage.set(target, [t]);
  }

  // Only the messages the overlay touches differ from history.
  const list = base.slice();
  const touched = new Set<string>([...Object.keys(overlay.messages), ...toolsByMessage.keys()]);
  if (overlay.reasoning) touched.add(overlay.reasoning.id);
  for (const id of touched) {
    const live = overlay.messages[id];
    const tools = toolsByMessage.get(id) ?? [];
    if (!live && tools.length === 0 && overlay.reasoning?.id !== id) continue;
    for (const at of index.get(id) ?? []) list[at] = withLive(base[at], live, overlay, tools);
  }

  const tail: { seq: number; message: Message; run: number }[] = [];
  for (const [id, live] of Object.entries(overlay.messages)) {
    if (index.has(id)) continue;
    const message = withLive({ id, role: "assistant", text: "" }, live, overlay, toolsByMessage.get(id) ?? []);
    tail.push({ seq: live.seq, message, run: live.run });
  }
  for (const [id, tools] of toolsByMessage) {
    if (index.has(id) || overlay.messages[id]) continue;
    const message = withLive({ id, role: "assistant", text: "" }, undefined, overlay, tools);
    tail.push({ seq: Math.min(...tools.map((t) => (t as { seq?: number }).seq ?? 0)), message, run: 0 });
  }
  if (orphanTools.length > 0) {
    const message = withLive({ id: "live-streaming", role: "assistant", text: "" }, undefined, overlay, orphanTools);
    tail.push({ seq: Math.min(...orphanTools.map((t) => t.seq)), message, run: 0 });
  }
  for (const p of remaining) tail.push({ seq: p.seq, message: pendingMessage(p), run: -1 });
  tail.sort((a, b) => a.seq - b.seq);

  for (const item of tail) {
    const prev = list[list.length - 1];
    if (item.run >= 0 && prev?.role === "assistant") {
      const opensRun = item.run > 0 && overlay.runStarts[item.run] === item.message.id;
      if (opensRun || (!prev.pending && terminalFinish(prev))) {
        item.message = { ...item.message, turnStart: true };
      }
    }
    list.push(item.message);
  }
  return list;
}

/**
 * A gap cannot be repaired from REST mid-run, so one refetch per gapped
 * message is enough. The latch clears on a snapshot, a successful append or
 * a delta for another message.
 */
export function createGapLatch() {
  let gapped = "";
  return {
    /** True when this gap should trigger a refetch. */
    gap(id: string) {
      if (gapped === id) return false;
      gapped = id;
      return true;
    },
    clear() {
      gapped = "";
    },
  };
}
