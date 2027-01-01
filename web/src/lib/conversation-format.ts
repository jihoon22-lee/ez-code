import MarkdownIt from "markdown-it";
import { LINE_BREAK_RE, TRAILING_SPACES_RE, pad, trimSpace } from "./export-text";
import { koreanBoldPlugin } from "./markdown";
import type { GroupedTurn } from "./turn-grouping";
import type { ConversationPart, Message } from "./types";

export { exportFilename } from "./export-text";

// Pure serializers for copying and exporting a conversation. They read the
// transcript data (message text and parts), never the DOM, so no UI chrome
// ("복사", "실행", status badges) can leak into what is copied.
//
// The Markdown document format is shared with the Daemon's export endpoint
// (internal/ade/conversation_export.go). Both render the same golden fixture
// (conversation-format.fixture.json); change them together.

export interface SurfaceSummary {
  message: string;
  title: string;
  kind: string;
}

export interface FormatOptions {
  /** Include tool calls, shell commands and other steps. */
  tools?: boolean;
  /** Paths under this directory are shown relative to it. */
  workspaceDir?: string;
  /** Generated surfaces (A2UI) of the conversation, summarised by title and kind. */
  surfaces?: SurfaceSummary[];
  formatTime?: (ms: number) => string;
}

export interface DocumentMeta {
  title: string;
  /** Time zone of every time in the document, e.g. "UTC+09:00" (default: the browser's). */
  zone?: string;
  /** The session is still running: the last reply may be incomplete. */
  running?: boolean;
  project?: string;
  workspace?: string;
  provider?: string;
  model?: string;
  parent?: string;
  exportedAt: number;
  /** Set when older messages were left out (count of messages kept). */
  omittedOlder?: number;
}

const OUTPUT_LINES = 20;
const OUTPUT_CHARS = 2000;
const SUMMARY_CHARS = 200;
const INPUT_KEYS = ["command", "filePath", "path", "file", "pattern", "query", "url", "description", "prompt"];
const PATH_KEYS = new Set(["filePath", "path", "file"]);

/** Local "YYYY-MM-DD HH:mm". */
export function formatStamp(ms: number): string {
  const d = new Date(ms);
  return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())} ${pad(d.getHours())}:${pad(d.getMinutes())}`;
}

/** "UTC+09:00" for the local offset at `ms`. */
export function zoneLabel(ms: number): string {
  const offset = -new Date(ms).getTimezoneOffset();
  const abs = Math.abs(offset);
  return `UTC${offset < 0 ? "-" : "+"}${pad(Math.floor(abs / 60))}:${pad(abs % 60)}`;
}

function normalizeLines(text: string) {
  return text.replace(/\r\n?/g, "\n");
}

function codePoints(text: string) {
  return Array.from(text);
}

function clip(text: string, limit: number) {
  const chars = codePoints(text);
  return chars.length <= limit ? text : `${chars.slice(0, limit).join("")}…`;
}

function longestRun(text: string, ch: string) {
  let best = 0;
  let run = 0;
  for (const c of text) {
    run = c === ch ? run + 1 : 0;
    if (run > best) best = run;
  }
  return best;
}

/** Inline code that survives backticks in the value. */
export function inlineCode(value: string): string {
  const text = normalizeLines(value).replace(LINE_BREAK_RE, " ");
  const ticks = "`".repeat(longestRun(text, "`") + 1);
  const padded = ticks.length > 1 || text.startsWith("`") || text.endsWith("`") ? ` ${text} ` : text;
  return `${ticks}${padded}${ticks}`;
}

/** A fenced block whose fence is longer than any backtick run inside. */
export function fenced(body: string, lang = ""): string {
  const fence = "`".repeat(Math.max(3, longestRun(body, "`") + 1));
  return `${fence}${lang}\n${body.replace(/\n+$/, "")}\n${fence}`;
}

function quote(block: string): string {
  return block
    .split("\n")
    .map((line) => (line ? `> ${line}` : ">"))
    .join("\n");
}

function relative(path: string, dir?: string) {
  if (dir) {
    const root = dir.replace(/\/+$/, "");
    if (path === root) return ".";
    if (root && path.startsWith(`${root}/`)) return path.slice(root.length + 1);
  }
  return path;
}

function statusLabel(part: ConversationPart, stopped = false) {
  if (stopped) return INTERRUPTED.label;
  if (part.status === "error" || part.status === "failed" || part.error) return "오류";
  if (part.status === "running" || part.status === "pending") return "실행 중";
  return "완료";
}

function duration(ms?: number) {
  if (!ms || ms <= 0) return "";
  if (ms < 1000) return `${ms}ms`;
  const tenths = Math.floor((ms + 50) / 100); // half up, in integers on both sides
  return `${Math.floor(tenths / 10)}.${tenths % 10}s`;
}

function inputSummary(part: ConversationPart, dir?: string) {
  const input = part.input ?? {};
  for (const key of INPUT_KEYS) {
    const value = input[key];
    if (typeof value === "string" && trimSpace(value)) {
      return clip(PATH_KEYS.has(key) ? relative(value, dir) : trimSpace(value), SUMMARY_CHARS);
    }
  }
  if (part.path) return clip(relative(part.path, dir), SUMMARY_CHARS);
  return "";
}

/**
 * Trims tool output to a readable excerpt. Returns the excerpt and how it was
 * cut: the omitted line count, or that a line was cut by the character limit.
 */
function trimOutput(text: string): [string, number, boolean] {
  const lines = normalizeLines(text).replace(/\n+$/, "").split("\n");
  const kept = lines.slice(0, OUTPUT_LINES);
  const body = kept.join("\n");
  const chars = codePoints(body);
  if (chars.length > OUTPUT_CHARS) return [chars.slice(0, OUTPUT_CHARS).join(""), 0, true];
  return [body, lines.length - kept.length, false];
}

/**
 * Keeps one message's Markdown from leaking into the rest of a document: an
 * unclosed code fence gets its closing fence, and a line-initial "<!--" (an
 * HTML block that would swallow everything after it) is escaped, which is how
 * the transcript shows it anyway.
 */
export function balanceMarkdown(source: string): string {
  const lines = normalizeLines(source).split("\n");
  let open: { ch: string; len: number; depth: number; prefix: string; lead: string } | null = null;
  for (let i = 0; i < lines.length; i++) {
    const line = lines[i];
    const quote = /^(?: {0,3}>[ \t]?)*/.exec(line)![0];
    const depth = quote.split(">").length - 1;
    const rest = line.slice(quote.length);
    if (open) {
      if (depth < open.depth) {
        open = null; // the blockquote holding the fence ended, and the fence with it
      } else {
        const close = /^ {0,3}(`{3,}|~{3,})[ \t]*$/.exec(rest);
        if (depth === open.depth && close && close[1][0] === open.ch && close[1].length >= open.len) open = null;
        continue;
      }
    }
    const fence = /^ {0,3}(`{3,}|~{3,})(.*)$/.exec(rest);
    if (fence && !(fence[1][0] === "`" && fence[2].includes("`"))) {
      const lead = rest.slice(0, rest.length - rest.replace(/^ +/, "").length);
      open = { ch: fence[1][0], len: fence[1].length, depth, prefix: quote, lead };
    } else if (depth === 0 && /^ {0,3}<!--/.test(line)) {
      lines[i] = line.replace("<!--", "\\<!--");
    }
  }
  const text = lines.join("\n");
  // Close in the opener's container: the same quote prefix and indent keep
  // the closer inside a list item or blockquote.
  return open ? `${text}\n${open.prefix}${open.lead}${open.ch.repeat(open.len)}` : text;
}

const KIND_LABELS: Record<string, string> = {
  shell: "셸",
  patch: "패치",
  file: "파일",
  subtask: "하위 작업",
  compaction: "대화 압축",
};

function stepBlock(part: ConversationPart, dir?: string, stopped = false): string {
  const lines: string[] = [];
  if (part.kind === "tool") {
    const head = [`**도구** ${inlineCode(part.name || "tool")}`, statusLabel(part, stopped)];
    if (part.exit) head.push(`종료 코드 ${part.exit}`);
    const time = duration(part.durationMs);
    if (time) head.push(time);
    lines.push(head.join(" · "));
    const summary = inputSummary(part, dir);
    if (summary) lines.push(`입력: ${inlineCode(summary)}`);
  } else if (part.kind === "shell") {
    lines.push([part.name ? `**셸** ${inlineCode(part.name)}` : "**셸**", statusLabel(part)].join(" · "));
  } else {
    const label = KIND_LABELS[part.kind] ?? part.kind;
    lines.push(part.name ? `**${label}** ${inlineCode(relative(part.name, dir))}` : `**${label}**`);
  }
  if (part.error && !stopped) lines.push(`오류: ${clip(firstLine(part.error), 300)}`);
  const body = part.diff || (stopped ? stoppedCallOutput(part) : part.output) || (part.kind === "tool" || part.kind === "shell" ? "" : part.detail) || "";
  if (trimSpace(body)) {
    const [excerpt, omitted, cut] = trimOutput(body);
    lines.push("", fenced(excerpt, part.diff ? "diff" : ""));
    if (cut) lines.push("… 이후 생략");
    else if (omitted > 0) lines.push(`… ${omitted}줄 생략`);
  }
  return quote(lines.join("\n"));
}

function firstLine(text: string) {
  return normalizeLines(text).split("\n")[0] ?? "";
}

/** Delegations and files an assistant attached, in one line, when steps are not shown. */
function summaryLine(part: ConversationPart, dir?: string) {
  if (part.kind === "subtask") {
    const what = firstLine(part.detail || part.name || "");
    return quote(what ? `**하위 작업** ${clip(what, SUMMARY_CHARS)}` : "**하위 작업**");
  }
  return quote(part.name ? `**파일** ${inlineCode(relative(part.name, dir))}` : "**파일**");
}

// What Native calls the error of a reply that was stopped: "aborted" is the
// type of V2's Session.StructuredError (message "Step interrupted"),
// "MessageAbortedError" the error class V1 names. Exact names only: any other
// error stays an error. The Daemon's export matches the same two
// (exportInterruptNames).
const INTERRUPT_NAMES = new Set(["aborted", "MessageAbortedError"]);

/**
 * A reply's error part that only says the run was stopped. Native writes the
 * same part when the user pressed 중단 and when the reply ended with its
 * Provider process, so the part does not say who stopped it.
 */
export function isInterruptPart(part: ConversationPart): boolean {
  return part.kind === "error" && INTERRUPT_NAMES.has(part.name ?? "");
}

/**
 * How a stop is shown, in the transcript and in exported Markdown: a state,
 * not a failure, and without naming who stopped it (see isInterruptPart).
 */
export const INTERRUPTED = { label: "중단됨", text: "응답이 끝나기 전에 멈췄습니다" } as const;

/**
 * How a run that ended with its Provider process is shown at the end of the
 * conversation. Nobody stopped it, so it does not read as "the user stopped".
 */
export const CUT_RUN = {
  label: "응답이 끊겼습니다",
  text: "Provider가 다시 시작되면서 마지막 실행이 끝나지 못했습니다. 위 답변은 도중까지일 수 있습니다. 이어서 하려면 다시 요청하세요.",
  step: "끝나지 않음",
} as const;

/** Whether a part reads as a failure in the transcript. A stopped reply does not, nor its stopped call (stoppedCall). */
export function partFailed(part: ConversationPart): boolean {
  if (isInterruptPart(part)) return false;
  return part.kind === "error" || part.status === "error" || part.status === "failed" || Boolean(part.error);
}

/** How the call that ran when its reply ended is shown: 중단됨, or 끝나지 않음 in a cut run. */
export type StoppedCallKind = "stopped" | "cut";

/**
 * The tool call that was running when its reply was stopped: every pinned
 * version closes that call itself as an error and writes the interrupt part
 * after it, in the same message, both when the user pressed 중단 and when the
 * run ended with its Provider process. It is the message's last tool call, in
 * an error state, with nothing after it but the interrupt part. A failed call with any text, reasoning or
 * tool part after it had ended before the stop and stays a failure, as does
 * every failure in a reply that was neither stopped nor cut. Two calls that
 * ran side by side cannot be told apart: only the last one reads as stopped.
 */
export function stoppedCall(message: Message): ConversationPart | undefined {
  const parts = message.parts ?? [];
  if (!parts.some(isInterruptPart)) return undefined;
  for (let i = parts.length - 1; i >= 0; i--) {
    const part = parts[i];
    if (isInterruptPart(part)) continue;
    return part.kind === "tool" && partFailed(part) ? part : undefined;
  }
  return undefined;
}

/**
 * The stopped calls of a turn by their id in `turn.parts` (see
 * groupMessagesIntoTurns). In the answer of a run that ended with its
 * Provider process (`cut`), the call of the last message, where the run
 * ended, did not finish: it reads like a call Native left open. In the
 * message a run is at (`live`), Native's closing words may be about that one
 * command, and the reply may go on after it.
 */
export function stoppedCalls(turn: GroupedTurn, cut: boolean, live = false): Map<string, StoppedCallKind> {
  const found = new Map<string, StoppedCallKind>();
  if (turn.kind !== "assistant") return found;
  turn.messages.forEach((message, i) => {
    if (message.role !== "assistant") return;
    const last = i === turn.messages.length - 1;
    const call = live && last ? stoppedCall(message) : callAtTheStop(message);
    if (call) found.set(`${message.id}:${call.id}`, cut && last ? "cut" : "stopped");
  });
  return found;
}

/** The call a reply ended in when its run was stopped or cut. The Daemon's export follows the same rule (exportStoppedCall). */
function callAtTheStop(message: Message): ConversationPart | undefined {
  return stoppedCall(message) ?? closedCall(message);
}

/**
 * The call at the end of a reply that Native closed in its own words without
 * closing the reply: the process was gone before it wrote the interrupt part
 * (seen on 2.5.1 on a busy machine).
 */
function closedCall(message: Message): ConversationPart | undefined {
  const last = message.parts?.at(-1);
  if (message.completed || last?.kind !== "tool" || !partFailed(last)) return undefined;
  const words = normalizeLines(last.error ?? "").trimEnd().split("\n").at(-1) ?? "";
  return STOP_CLOSING.some((re) => re.test(words.trim())) ? last : undefined;
}

// Native's own words when it closes the call that was running at the stop,
// matched whole, line by line: 2.2.5 (and every version for a call other than
// a shell command) "Tool execution interrupted"; the shell of 2.4.3 and 2.5.1
// ends what the command printed with the file it kept the output in (a path
// under the instance root) and the stop. The Daemon's export drops the same
// lines (exportStopClosing).
const STOP_CLOSING = [
  /^Tool execution interrupted$/,
  /^\[no output; output file: .*\]$/,
  /^\[full output saved to .*\]$/,
  /^Command interrupted by the user \(shell ID: [^)]*\)\.$/,
];

/**
 * What a stopped call printed before the stop: its output, or else the text
 * Native folded into the closing error without Native's own closing lines.
 */
export function stoppedCallOutput(part: ConversationPart): string {
  if (part.output) return part.output;
  return normalizeLines(part.error ?? "")
    .split("\n")
    .filter((line) => !STOP_CLOSING.some((re) => re.test(line.trim())))
    .join("\n")
    .replace(/^\n+|\s+$/g, "");
}

function errorBlock(part: ConversationPart) {
  if (isInterruptPart(part)) return quote(`**${INTERRUPTED.label}** ${INTERRUPTED.text}`);
  const detail = firstLine(part.detail || part.error || "");
  const text = [part.name, detail].filter(Boolean).join(": ");
  return quote(`**오류** ${clip(text, 500)}`);
}

/**
 * Body blocks of one message in on-screen order: prose segments split at the
 * text parts' offsets, with steps between them when `tools` is set.
 */
export function messageBlocks(message: Message, opts: FormatOptions = {}): string[] {
  const text = message.text ?? "";
  const blocks: string[] = [];
  const prose = (start: number, end: number) => {
    const slice = trimSpace(text.slice(start, end));
    if (slice) blocks.push(balanceMarkdown(slice));
  };
  const parts = message.parts ?? [];
  const stopped = callAtTheStop(message);
  let consumed = 0;
  for (const part of parts) {
    if (part.kind === "text") {
      const start = Math.max(consumed, part.start ?? consumed);
      const end = Math.min(text.length, Math.max(start, part.end ?? text.length));
      prose(start, end);
      consumed = end;
    } else if (part.kind === "error") {
      blocks.push(errorBlock(part));
    } else if (opts.tools && part.kind !== "reasoning" && part.kind !== "retry" && message.role !== "user") {
      blocks.push(stepBlock(part, opts.workspaceDir, part === stopped));
    } else if ((part.kind === "subtask" || part.kind === "file") && message.role === "assistant") {
      blocks.push(summaryLine(part, opts.workspaceDir));
    }
  }
  prose(consumed, text.length);
  return blocks;
}

/** What the Daemon itself puts beside a message, by the name of the file it goes in. */
const BRIEFINGS: Record<string, string> = { "project-notes.md": "고정 메모", "role-instructions.md": "역할 지침" };

/** What an attachment of a user's message is called. */
export function attachmentName(part: ConversationPart, dir?: string) {
  const name = part.name || part.path || part.kind;
  return (part.kind === "file" && BRIEFINGS[name]) || relative(name, dir);
}

function attachmentNames(message: Message, dir?: string) {
  return (message.parts ?? [])
    .filter((p) => p.kind === "file" || p.kind === "image" || p.kind === "agent" || p.kind === "skill")
    .map((p) => attachmentName(p, dir))
    .filter(Boolean);
}

const SURFACE_KINDS: Record<string, string> = { panel: "패널", table: "표", review: "리뷰", form: "입력 양식" };

function surfaceLines(ids: string[], surfaces?: SurfaceSummary[]) {
  if (!surfaces?.length) return [];
  return surfaces
    .filter((s) => ids.includes(s.message))
    .map((s) => quote(`생성된 화면 · ${SURFACE_KINDS[s.kind] ?? s.kind}: ${s.title}`));
}

function turnMessages(turn: GroupedTurn): Message[] {
  return turn.kind === "user" ? [turn.message] : turn.messages;
}

/** Shell and compaction rows are steps: shown only together with tools. */
function visibleMessages(turn: GroupedTurn, opts: FormatOptions): Message[] {
  return turnMessages(turn).filter((m) => m.role !== "event" || opts.tools);
}

function turnBodyBlocks(turn: GroupedTurn, opts: FormatOptions): string[] {
  if (turn.kind === "user") {
    const text = balanceMarkdown(turn.message.text.replace(TRAILING_SPACES_RE, ""));
    const names = attachmentNames(turn.message, opts.workspaceDir);
    return [text, names.length > 0 ? `첨부: ${names.map(inlineCode).join(" · ")}` : ""].filter(Boolean);
  }
  const blocks = visibleMessages(turn, opts).flatMap((m) => messageBlocks(m, opts));
  blocks.push(...surfaceLines(turn.messageIds, opts.surfaces));
  return blocks;
}

/** One turn as Markdown, without a heading (what "Markdown으로 복사" puts on the clipboard). */
export function turnMarkdown(turn: GroupedTurn, opts: FormatOptions = {}): string {
  return turnBodyBlocks(turn, opts).join("\n\n");
}

/** One turn as plain text: Markdown syntax removed, code kept verbatim. */
export function turnPlainText(turn: GroupedTurn, opts: FormatOptions = {}): string {
  if (turn.kind === "user") {
    const names = attachmentNames(turn.message, opts.workspaceDir);
    return [turn.message.text.replace(TRAILING_SPACES_RE, ""), names.length > 0 ? `첨부: ${names.join(", ")}` : ""].filter(Boolean).join("\n\n");
  }
  return markdownToPlainText(turnMarkdown(turn, { ...opts, tools: false }));
}

/**
 * Heading text of a turn, e.g. "어시스턴트 (demo/demo) · 2026-12-09 14:01".
 * Model and time come from the turn's first shown message, as in the Daemon's
 * streamed export, which writes the heading before later messages arrive.
 */
export function turnHeading(turn: GroupedTurn, opts: FormatOptions = {}): string {
  const first = visibleMessages(turn, opts)[0] ?? turnMessages(turn)[0];
  const who = turn.kind === "user" ? "사용자" : first?.model ? `어시스턴트 (${first.model})` : "어시스턴트";
  return first?.created ? `${who} · ${(opts.formatTime ?? formatStamp)(first.created)}` : who;
}

function turnSection(turn: GroupedTurn, opts: FormatOptions): string[] {
  if (visibleMessages(turn, opts).length === 0) return [];
  const body = turnBodyBlocks(turn, opts);
  if (turn.kind === "assistant" && body.length === 0) body.push("_(텍스트 응답 없음)_");
  return [`## ${turnHeading(turn, opts)}`, ...body];
}

/** Several turns as Markdown sections with `## 사용자` / `## 어시스턴트` headings. */
export function turnsMarkdown(turns: GroupedTurn[], opts: FormatOptions = {}): string {
  return turns.flatMap((t) => turnSection(t, opts)).join("\n\n");
}

/** Several turns as plain text, each introduced by its heading line. */
export function turnsPlainText(turns: GroupedTurn[], opts: FormatOptions = {}): string {
  const plain = { ...opts, tools: false };
  return turns
    .filter((t) => visibleMessages(t, plain).length > 0)
    .map((t) => {
      const body = turnPlainText(t, opts);
      return body ? `${turnHeading(t, opts)}\n${body}` : turnHeading(t, opts);
    })
    .join("\n\n");
}

/** Header blocks of an exported document. */
export function documentHeader(meta: DocumentMeta, opts: FormatOptions = {}): string[] {
  const place = [
    meta.project && `프로젝트: ${meta.project}`,
    meta.workspace && `워크스페이스: ${meta.workspace}`,
    meta.provider && `Provider: ${meta.provider}`,
    meta.model && `모델: ${meta.model}`,
  ].filter(Boolean);
  const facts: string[] = [];
  if (place.length > 0) facts.push(`- ${place.join(" · ")}`);
  if (meta.parent) facts.push(`- 상위 세션: ${meta.parent}`);
  facts.push(`- 내보낸 시각: ${(opts.formatTime ?? formatStamp)(meta.exportedAt)} · 시각은 모두 ${meta.zone ?? zoneLabel(meta.exportedAt)} 기준`);
  const blocks = [`# ${meta.title.trim() || "제목 없는 세션"}`, facts.join("\n")];
  if (meta.omittedOlder) {
    blocks.push(quote(`최근 메시지 ${meta.omittedOlder.toLocaleString("en-US")}개만 포함했습니다. 이전 기록은 생략되었습니다.`));
  }
  blocks.push("---");
  return blocks;
}

/** A complete Markdown document (header + turns), the same format the Daemon exports. */
export function conversationDocument(meta: DocumentMeta, turns: GroupedTurn[], opts: FormatOptions = {}): string {
  const sections = turns.flatMap((t) => turnSection(t, opts));
  if (sections.length > 0 && (meta.running || lastReplyUnfinished(turns, opts))) sections.push(UNFINISHED);
  return `${[...documentHeader(meta, opts), ...sections].join("\n\n")}\n`;
}

export const UNFINISHED = "_(응답이 끝나지 않았습니다 — 내보낸 시점까지의 내용입니다)_";

/** The document ends with a reply that has no finish reason (still generating, or stopped). */
function lastReplyUnfinished(turns: GroupedTurn[], opts: FormatOptions) {
  const last = [...turns].reverse().find((t) => visibleMessages(t, opts).length > 0);
  if (!last || last.kind !== "assistant") return false;
  const reply = [...last.messages].reverse().find((m) => m.role === "assistant");
  return Boolean(reply && !reply.finish);
}

/**
 * Whether a turn belongs in a copied range or export: a prompt that was never
 * delivered (sending, failed, or missing from history) is left out.
 */
export function isExportableTurn(turn: GroupedTurn): boolean {
  if (turn.kind === "assistant") return true;
  const m = turn.message;
  return !m.pending || (m.pending === "accepted" && !m.pendingStale);
}

/** Message IDs a turn covers in history (for the export endpoint's from/to). */
export function turnMessageIds(turn: GroupedTurn): string[] {
  return turnMessages(turn).map((m) => m.id);
}

// --- Markdown → plain text -------------------------------------------------

let plainParser: InstanceType<typeof MarkdownIt> | null = null;

function parser() {
  if (!plainParser) {
    plainParser = new MarkdownIt({ html: false, linkify: true, breaks: true, typographer: false }).use(koreanBoldPlugin);
  }
  return plainParser;
}

type Token = ReturnType<InstanceType<typeof MarkdownIt>["parse"]>[number];

function inlineText(tokens: Token[] | null): string {
  if (!tokens) return "";
  let out = "";
  let href = "";
  let linkStart = 0;
  for (const t of tokens) {
    switch (t.type) {
      case "text":
      case "code_inline":
        out += t.content;
        break;
      case "softbreak":
      case "hardbreak":
        out += "\n";
        break;
      case "image":
        out += t.content;
        break;
      case "link_open":
        href = String(t.attrGet("href") ?? "");
        linkStart = out.length;
        break;
      case "link_close": {
        const label = out.slice(linkStart);
        const bare = href.replace(/^mailto:/, "");
        if (href && label !== href && label !== bare) out += ` (${href})`;
        href = "";
        break;
      }
      default:
        if (t.children) out += inlineText(t.children);
    }
  }
  return out;
}

/**
 * Converts Markdown to readable plain text: headings and emphasis lose their
 * markers, lists keep "-" / "1." bullets, code is kept verbatim, links show
 * their address, tables become " | " separated rows.
 */
export function markdownToPlainText(source: string): string {
  const tokens = parser().parse(source, {});
  const out: string[] = [];
  // Open lists; `width` is the bullet width of the list's current item.
  const lists: { ordered: boolean; next: number; width: number }[] = [];
  let quoteDepth = 0;
  let pendingBullet = "";
  let row: string[] | null = null;

  const margin = (depth: number) => lists.slice(0, depth).reduce((sum, l) => sum + l.width, 0);
  const emit = (text: string) => {
    const prefix = "> ".repeat(quoteDepth);
    const content = " ".repeat(margin(lists.length));
    const first = pendingBullet ? " ".repeat(margin(lists.length - 1)) + pendingBullet : content;
    pendingBullet = "";
    out.push(text.split("\n").map((line, i) => `${prefix}${i === 0 ? first : content}${line}`.replace(/\s+$/, "")).join("\n"));
    // Inside a list, items follow each other without blank lines.
    if (lists.length === 0) out.push("");
  };

  for (const t of tokens) {
    switch (t.type) {
      case "inline":
        if (row) row.push(inlineText(t.children).replace(/\n/g, " "));
        else emit(inlineText(t.children));
        break;
      case "bullet_list_open":
      case "ordered_list_open":
        if (pendingBullet) emit("");
        lists.push({ ordered: t.type === "ordered_list_open", next: Number(t.attrGet("start") ?? 1), width: 0 });
        break;
      case "bullet_list_close":
      case "ordered_list_close":
        lists.pop();
        if (lists.length === 0) out.push("");
        break;
      case "list_item_open": {
        const list = lists[lists.length - 1];
        pendingBullet = list.ordered ? `${list.next++}. ` : "- ";
        list.width = pendingBullet.length;
        break;
      }
      case "blockquote_open":
        quoteDepth++;
        break;
      case "blockquote_close":
        quoteDepth--;
        break;
      case "fence":
      case "code_block":
        emit(t.content.replace(/\n$/, ""));
        break;
      case "hr":
        emit("---");
        break;
      case "tr_open":
        row = [];
        break;
      case "tr_close":
        if (row) {
          const cells = row;
          row = null;
          out.push(`${"> ".repeat(quoteDepth)}${cells.join(" | ")}`);
        }
        break;
      case "table_close":
        out.push("");
        break;
      default:
        break;
    }
  }
  return out.join("\n").replace(/\n{3,}/g, "\n\n").trim();
}
