import { createElement } from "react";
import { ArrowDownToLine, ClipboardCopy, Copy, FileCode2, FileDown, FileJson, ListChecks, Wrench } from "lucide-react";
import { create } from "zustand";
import type { MenuEntry } from "../ui/action-menu";
import { useAppStore } from "../store/app-store";
import { toast } from "../store/toast-store";
import {
  conversationDocument,
  exportFilename,
  turnMarkdown,
  turnPlainText,
  turnsMarkdown,
  turnsPlainText,
  type DocumentMeta,
  type FormatOptions,
} from "./conversation-format";
import type { GroupedTurn } from "./turn-grouping";
import type { Session } from "./types";
import { basename } from "./utils";

// Copy and export actions, independent of any component so a turn's menu,
// the pane's context bar, a context menu or the sidebar can all call them.

export const EXPORT_FEATURE = "conversation-export";
/** Above this size "대화 전체 복사" asks before filling the clipboard. */
export const LARGE_COPY_BYTES = 1 << 20;

export type CopyFormat = "text" | "markdown" | "tools";

// --- dialogs -----------------------------------------------------------------

export interface CopyFallback {
  title: string;
  text: string;
  reason: string;
}

export interface LargeCopy {
  sessionKey: string;
  title: string;
  bytes: number;
  text: string;
  opts: ConversationOptions;
}

interface CopyDialogState {
  fallback: CopyFallback | null;
  large: LargeCopy | null;
  setFallback: (fallback: CopyFallback | null) => void;
  setLarge: (large: LargeCopy | null) => void;
}

/** State of the copy dialogs (rendered once by CopyDialogs). */
export const useCopyDialogs = create<CopyDialogState>((set) => ({
  fallback: null,
  large: null,
  setFallback: (fallback) => set({ fallback }),
  setLarge: (large) => set({ large }),
}));

// --- clipboard -----------------------------------------------------------------

/** Copies through a selected off-screen textarea (works without the Clipboard API inside a user gesture). */
function legacyCopy(text: string): boolean {
  if (typeof document === "undefined" || typeof document.execCommand !== "function") return false;
  const area = document.createElement("textarea");
  area.value = text;
  area.setAttribute("readonly", "");
  area.style.position = "fixed";
  area.style.opacity = "0";
  area.style.pointerEvents = "none";
  document.body.appendChild(area);
  const active = document.activeElement as HTMLElement | null;
  area.select();
  let ok = false;
  try {
    ok = document.execCommand("copy");
  } catch {
    ok = false;
  }
  area.remove();
  active?.focus?.({ preventScroll: true });
  return ok;
}

/**
 * Writes text to the clipboard. When the browser refuses (no Clipboard API,
 * no permission, lost user gesture), the text opens in a dialog to copy by
 * hand, so nothing is silently lost. Resolves true when the clipboard has it.
 */
export async function writeClipboard(text: string, title = "복사할 내용"): Promise<boolean> {
  let reason = "이 브라우저는 클립보드 쓰기를 지원하지 않습니다.";
  if (typeof navigator !== "undefined" && navigator.clipboard?.writeText) {
    try {
      await navigator.clipboard.writeText(text);
      return true;
    } catch (err) {
      reason = err instanceof Error && err.name === "NotAllowedError"
        ? "브라우저가 클립보드 쓰기를 허용하지 않았습니다."
        : "클립보드에 쓰지 못했습니다.";
    }
  }
  if (legacyCopy(text)) return true;
  toast("클립보드에 복사하지 못했습니다", "error", "열린 창에서 내용을 직접 복사하세요.");
  useCopyDialogs.getState().setFallback({ title, text, reason });
  return false;
}

// --- per turn and ranges ---------------------------------------------------

export interface TurnContext {
  workspaceDir?: string;
  surfaces?: FormatOptions["surfaces"];
}

/** The text one turn copies to in the given format. */
export function turnText(turn: GroupedTurn, format: CopyFormat, ctx: TurnContext = {}): string {
  const opts = { workspaceDir: ctx.workspaceDir, surfaces: ctx.surfaces };
  if (format === "text") return turnPlainText(turn, opts);
  return turnMarkdown(turn, { ...opts, tools: format === "tools" });
}

/** Copies one turn. `announce` shows a success toast (callers with inline feedback leave it off). */
export async function copyTurn(
  turn: GroupedTurn,
  format: CopyFormat = "text",
  ctx: TurnContext & { announce?: boolean } = {},
): Promise<boolean> {
  const text = turnText(turn, format, ctx);
  if (!text) {
    toast("복사할 내용이 없습니다", "info");
    return false;
  }
  const ok = await writeClipboard(text, "메시지 복사");
  if (ok && ctx.announce) toast("메시지를 복사했습니다", "success");
  return ok;
}

/** Copies several turns (a range or a selection), each under its role heading. */
export async function copyRange(
  turns: GroupedTurn[],
  format: CopyFormat = "markdown",
  ctx: TurnContext = {},
): Promise<boolean> {
  if (turns.length === 0) {
    toast("복사할 메시지가 없습니다", "info");
    return false;
  }
  const opts = { workspaceDir: ctx.workspaceDir, surfaces: ctx.surfaces, tools: format === "tools" };
  const text = format === "text" ? turnsPlainText(turns, opts) : turnsMarkdown(turns, opts);
  const ok = await writeClipboard(text, `${turns.length}개 턴 복사`);
  if (ok) toast(`${turns.length}개 턴을 복사했습니다`, "success", format === "text" ? "텍스트" : "Markdown");
  return ok;
}

// --- documents -------------------------------------------------------------

function downloadBlob(blob: Blob, filename: string) {
  const url = URL.createObjectURL(blob);
  const link = document.createElement("a");
  link.href = url;
  link.download = filename;
  link.rel = "noopener";
  document.body.appendChild(link);
  link.click();
  link.remove();
  window.setTimeout(() => URL.revokeObjectURL(url), 30_000);
}

/** Header facts of a session's document, from what the app already knows. */
export function sessionDocumentMeta(session: Session, at = Date.now()): DocumentMeta {
  const { projects, providers, sessions } = useAppStore.getState();
  const project = projects.find((p) => p.id === session.project);
  const workspace = project?.workspaces.find((w) => w.id === session.workspace);
  const parent = session.parentNative
    ? sessions.find((s) => s.provider === session.provider && s.native === session.parentNative)
    : undefined;
  return {
    title: session.title,
    project: project?.name,
    workspace: workspace ? workspace.branch || basename(workspace.directory) : undefined,
    provider: providers.find((p) => p.id === session.provider)?.name,
    model: session.model,
    parent: parent ? parent.title || "제목 없는 세션" : undefined,
    exportedAt: at,
  };
}

/** Downloads selected turns as a Markdown document (built in the browser; the turns are on screen). */
export function exportTurns(session: Session, turns: GroupedTurn[], ctx: TurnContext = {}, tools = false) {
  if (turns.length === 0) return;
  const at = Date.now();
  const doc = conversationDocument(sessionDocumentMeta(session, at), turns, { ...ctx, tools });
  downloadBlob(new Blob([doc], { type: "text/markdown;charset=utf-8" }), exportFilename(session.title, at));
  toast(`${turns.length}개 턴을 파일로 내보냈습니다`, "success");
}

export interface ConversationOptions {
  format?: "markdown" | "json";
  tools?: boolean;
  /** First message ID to include (a turn's first message). */
  from?: string;
  /** Last message ID to include (a turn's last message). */
  to?: string;
}

export function exportUrl(sessionKey: string, opts: ConversationOptions = {}): string {
  const query = new URLSearchParams({ format: opts.format ?? "markdown" });
  if (opts.tools) query.set("tools", "1");
  if (opts.from) query.set("from", opts.from);
  if (opts.to) query.set("to", opts.to);
  return `/api/sessions/${encodeURIComponent(sessionKey)}/export?${query}`;
}

/** Filename from `Content-Disposition` (RFC 5987 `filename*` first). */
export function dispositionFilename(header: string | null): string {
  if (!header) return "";
  const star = /filename\*\s*=\s*UTF-8''([^;]+)/i.exec(header);
  if (star) {
    try {
      return decodeURIComponent(star[1].trim());
    } catch {
      /* fall through to the plain name */
    }
  }
  const plain = /filename\s*=\s*"([^"]*)"/i.exec(header) ?? /filename\s*=\s*([^;]+)/i.exec(header);
  return plain ? plain[1].trim() : "";
}

async function fetchExport(sessionKey: string, opts: ConversationOptions): Promise<Response> {
  let res: Response;
  try {
    res = await fetch(exportUrl(sessionKey, opts), { credentials: "same-origin" });
  } catch {
    throw new Error("서버와 연결할 수 없습니다. 네트워크 또는 Daemon 상태를 확인하세요.");
  }
  if (!res.ok) {
    const text = (await res.text().catch(() => "")).trim();
    throw new Error(text || `요청 실패 (${res.status})`);
  }
  return res;
}

function errorText(err: unknown) {
  return err instanceof Error ? err.message : undefined;
}

/** Downloads the whole conversation (or `from`–`to`), assembled by the Daemon across all history pages. */
export async function exportConversation(sessionKey: string, opts: ConversationOptions = {}): Promise<boolean> {
  try {
    const res = await fetchExport(sessionKey, opts);
    const blob = await res.blob();
    const ext = opts.format === "json" ? "json" : "md";
    const session = useAppStore.getState().sessionsByKey[sessionKey];
    const name = dispositionFilename(res.headers.get("Content-Disposition")) || exportFilename(session?.title ?? "", Date.now(), ext);
    downloadBlob(blob, name);
    toast("대화를 파일로 내보냈습니다", "success", name);
    return true;
  } catch (err) {
    toast("대화를 내보내지 못했습니다", "error", errorText(err));
    return false;
  }
}

class TooLarge extends Error {
  constructor(readonly text: string) {
    super("too large");
  }
}

/**
 * Copies the whole conversation as Markdown. The Daemon assembles every
 * history page; above LARGE_COPY_BYTES the user chooses between the
 * clipboard and a file.
 */
export async function copyConversation(sessionKey: string, opts: ConversationOptions = {}): Promise<boolean> {
  const title = useAppStore.getState().sessionsByKey[sessionKey]?.title ?? "";
  const load = async () => {
    const text = await (await fetchExport(sessionKey, { ...opts, format: "markdown" })).text();
    if (new Blob([text]).size > LARGE_COPY_BYTES) throw new TooLarge(text);
    return text;
  };
  const askLarge = (text: string) => {
    useCopyDialogs.getState().setLarge({ sessionKey, title, bytes: new Blob([text]).size, text, opts });
    return false;
  };
  const done = () => {
    toast("대화 전체를 복사했습니다", "success", opts.tools ? "Markdown · 도구 단계 포함" : "Markdown");
    return true;
  };

  // A ClipboardItem accepts a pending value, so the copy keeps the click's
  // user activation while the Daemon assembles the transcript.
  if (typeof ClipboardItem !== "undefined" && navigator.clipboard?.write) {
    const pending = load();
    try {
      await navigator.clipboard.write([
        new ClipboardItem({ "text/plain": pending.then((text) => new Blob([text], { type: "text/plain" })) }),
      ]);
      return done();
    } catch {
      try {
        const text = await pending;
        return (await writeClipboard(text, "대화 전체 복사")) ? done() : false;
      } catch (err) {
        if (err instanceof TooLarge) return askLarge(err.text);
        toast("대화를 복사하지 못했습니다", "error", errorText(err));
        return false;
      }
    }
  }
  try {
    const text = await load();
    return (await writeClipboard(text, "대화 전체 복사")) ? done() : false;
  } catch (err) {
    if (err instanceof TooLarge) return askLarge(err.text);
    toast("대화를 복사하지 못했습니다", "error", errorText(err));
    return false;
  }
}

/** "그래도 복사" in the size dialog: a fresh click, so the clipboard accepts it. */
export async function copyLargeAnyway(large: LargeCopy): Promise<boolean> {
  const ok = await writeClipboard(large.text, "대화 전체 복사");
  if (ok) toast("대화 전체를 복사했습니다", "success", formatBytes(large.bytes));
  return ok;
}

/** "파일로 저장" in the size dialog: saves the text already fetched. */
export function saveLargeAsFile(large: LargeCopy) {
  const name = exportFilename(large.title, Date.now());
  downloadBlob(new Blob([large.text], { type: "text/markdown;charset=utf-8" }), name);
  toast("대화를 파일로 내보냈습니다", "success", name);
}

export function formatBytes(bytes: number): string {
  if (bytes >= 1 << 20) return `${(bytes / (1 << 20)).toFixed(1)}MB`;
  if (bytes >= 1024) return `${Math.round(bytes / 1024)}KB`;
  return `${bytes}B`;
}

// --- capabilities and menu entries -----------------------------------------

export interface ExportCapability {
  available: boolean;
  /** Why export is unavailable, shown next to the disabled entries. */
  reason?: string;
}

/** Whether the Daemon can assemble the session's whole conversation now. */
export function exportCapability(features: readonly string[], providerOnline: boolean): ExportCapability {
  if (!features.includes(EXPORT_FEATURE)) {
    return { available: false, reason: "Daemon을 업데이트하면 대화 전체를 복사하거나 내보낼 수 있습니다." };
  }
  if (!providerOnline) return { available: false, reason: "Provider가 오프라인이라 전체 기록을 읽을 수 없습니다." };
  return { available: true };
}

const icon = (component: typeof Copy) => createElement(component, { size: 13 });

export interface TurnMenuCapabilities {
  /** The turn has tool calls or other steps. */
  hasSteps: boolean;
  /** Starts selection mode with this turn selected (omit where selection is unavailable). */
  onSelect?: () => void;
  /** Copies from this turn to the end of the loaded conversation. */
  onCopyFromHere?: () => void;
}

/** Menu entries for one turn: copy formats, then range actions. */
export function turnMenuEntries(
  copy: (format: CopyFormat) => void,
  caps: TurnMenuCapabilities,
): (MenuEntry | "separator")[] {
  const entries: (MenuEntry | "separator")[] = [
    { label: "텍스트로 복사", icon: icon(Copy), onSelect: () => copy("text") },
    { label: "Markdown으로 복사", icon: icon(FileCode2), onSelect: () => copy("markdown") },
  ];
  if (caps.hasSteps) entries.push({ label: "도구 단계 포함해 복사", icon: icon(Wrench), onSelect: () => copy("tools") });
  const range: MenuEntry[] = [];
  if (caps.onCopyFromHere) range.push({ label: "여기부터 끝까지 복사", icon: icon(ArrowDownToLine), onSelect: caps.onCopyFromHere });
  if (caps.onSelect) range.push({ label: "여러 메시지 선택", icon: icon(ListChecks), onSelect: caps.onSelect });
  if (range.length > 0) entries.push("separator", ...range);
  return entries;
}

/** Menu entries for a whole session (context bar, sidebar session menu, tab menu). */
export function sessionMenuEntries(
  sessionKey: string,
  capability: ExportCapability,
  extra: { onSelect?: () => void } = {},
): (MenuEntry | "separator")[] {
  const disabled = !capability.available;
  const entries: (MenuEntry | "separator")[] = [
    { label: "대화 전체 복사", icon: icon(ClipboardCopy), disabled, onSelect: () => void copyConversation(sessionKey) },
    { label: "도구 단계 포함해 전체 복사", icon: icon(Wrench), disabled, onSelect: () => void copyConversation(sessionKey, { tools: true }) },
    "separator",
    { label: "Markdown 파일로 내보내기", icon: icon(FileDown), disabled, onSelect: () => void exportConversation(sessionKey) },
    { label: "JSON 파일로 내보내기", icon: icon(FileJson), disabled, onSelect: () => void exportConversation(sessionKey, { format: "json", tools: true }) },
  ];
  if (extra.onSelect) entries.push("separator", { label: "선택해서 복사", icon: icon(ListChecks), onSelect: extra.onSelect });
  return entries;
}
