import MarkdownIt from "markdown-it";
import { koreanBoldPlugin } from "./markdown";
import type { GroupedTurn } from "./turn-grouping";
import type { ConversationPart, Message } from "./types";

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

function pad(n: number) {
  return n < 10 ? `0${n}` : String(n);
}

/** Local "YYYY-MM-DD HH:mm". */
export function formatStamp(ms: number): string {
  const d = new Date(ms);
  return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())} ${pad(d.getHours())}:${pad(d.getMinutes())}`;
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
  const text = value.replace(/\s*\n\s*/g, " ");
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

function statusLabel(part: ConversationPart) {
  if (part.status === "error" || part.status === "failed" || part.error) return "오류";
  if (part.status === "running" || part.status === "pending") return "실행 중";
  return "완료";
}

function duration(ms?: number) {
  if (!ms || ms <= 0) return "";
  return ms >= 1000 ? `${(ms / 1000).toFixed(1)}s` : `${ms}ms`;
}

function inputSummary(part: ConversationPart, dir?: string) {
  const input = part.input ?? {};
  for (const key of INPUT_KEYS) {
    const value = input[key];
    if (typeof value === "string" && value.trim()) {
      return clip(PATH_KEYS.has(key) ? relative(value, dir) : value.trim(), SUMMARY_CHARS);
    }
  }
  if (part.path) return clip(relative(part.path, dir), SUMMARY_CHARS);
  return "";
}

/** Trims tool output to a readable excerpt; returns the excerpt and the omitted line count. */
function trimOutput(text: string): [string, number] {
  const lines = text.replace(/\n+$/, "").split("\n");
  let kept = lines.slice(0, OUTPUT_LINES);
  let body = kept.join("\n");
  if (codePoints(body).length > OUTPUT_CHARS) {
    body = codePoints(body).slice(0, OUTPUT_CHARS).join("");
    kept = body.split("\n");
  }
  return [body, lines.length - kept.length];
}

const KIND_LABELS: Record<string, string> = {
  shell: "셸",
  patch: "패치",
  file: "파일",
  subtask: "하위 작업",
  compaction: "대화 압축",
};

function stepBlock(part: ConversationPart, dir?: string): string {
  const lines: string[] = [];
  if (part.kind === "tool") {
    const head = [`**도구** ${inlineCode(part.name || "tool")}`, statusLabel(part)];
    const time = duration(part.durationMs);
    if (time) head.push(time);
    lines.push(head.join(" · "));
    const summary = inputSummary(part, dir);
    if (summary) lines.push(`입력: ${inlineCode(summary)}`);
  } else if (part.kind === "shell") {
    lines.push(`**셸** ${inlineCode(part.name || "")} · ${statusLabel(part)}`);
  } else {
    const label = KIND_LABELS[part.kind] ?? part.kind;
    lines.push(part.name ? `**${label}** ${inlineCode(relative(part.name, dir))}` : `**${label}**`);
  }
  if (part.error) lines.push(`오류: ${clip(part.error.split("\n")[0] ?? "", 300)}`);
  const body = part.diff || part.output || (part.kind === "tool" || part.kind === "shell" ? "" : part.detail) || "";
  if (body.trim()) {
    const [excerpt, omitted] = trimOutput(body);
    lines.push("", fenced(excerpt, part.diff ? "diff" : ""));
    if (omitted > 0) lines.push(`… ${omitted}줄 생략`);
  }
  return quote(lines.join("\n"));
}

function errorBlock(part: ConversationPart) {
  const detail = (part.detail || part.error || "").split("\n")[0] ?? "";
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
    const slice = text.slice(start, end).trim();
    if (slice) blocks.push(slice);
  };
  const parts = message.parts ?? [];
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
      blocks.push(stepBlock(part, opts.workspaceDir));
    }
  }
  prose(consumed, text.length);
  return blocks;
}

function attachmentNames(message: Message, dir?: string) {
  return (message.parts ?? [])
    .filter((p) => p.kind === "file" || p.kind === "image" || p.kind === "agent" || p.kind === "skill")
    .map((p) => relative(p.name || p.path || p.kind, dir))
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
    const text = turn.message.text.replace(/\s+$/, "");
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
    return [turn.message.text.replace(/\s+$/, ""), names.length > 0 ? `첨부: ${names.join(", ")}` : ""].filter(Boolean).join("\n\n");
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
  facts.push(`- 내보낸 시각: ${(opts.formatTime ?? formatStamp)(meta.exportedAt)}`);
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
  return `${[...documentHeader(meta, opts), ...sections].join("\n\n")}\n`;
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

const FILENAME_BAD = /[\u0000-\u001f\u007f<>:"/\\|?*]+/g;

/** "<session title>-<YYYYMMDD-HHmm>.<ext>" with characters unsafe in filenames removed. */
export function exportFilename(title: string, at: number, ext = "md"): string {
  const d = new Date(at);
  const stamp = `${d.getFullYear()}${pad(d.getMonth() + 1)}${pad(d.getDate())}-${pad(d.getHours())}${pad(d.getMinutes())}`;
  let base = title.replace(FILENAME_BAD, " ").replace(/\s+/g, " ").trim().replace(/^[.\s]+|[.\s]+$/g, "");
  base = codePoints(base).slice(0, 80).join("").trim();
  return `${base || "대화"}-${stamp}.${ext}`;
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
