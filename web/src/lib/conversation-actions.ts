import { createElement } from "react";
import { ArrowDownToLine, ClipboardCopy, Copy, FileCode2, FileDown, FileJson, ListChecks, MessagesSquare, Wrench } from "lucide-react";
import { create } from "zustand";
import type { MenuEntry } from "../ui/action-menu";
import { useAppStore } from "../store/app-store";
import { toast, useToasts } from "../store/toast-store";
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

// --- announcements -----------------------------------------------------------

interface CopyStatusState {
  status: string;
  alert: string;
}

/** Text of the always-mounted live regions rendered by CopyDialogs. */
export const useCopyStatus = create<CopyStatusState>(() => ({ status: "", alert: "" }));

/**
 * Announces a result to assistive tech. The region is cleared first so the
 * same sentence twice in a row is announced twice.
 */
export function announce(text: string, kind: "status" | "alert" = "status") {
  useCopyStatus.setState({ [kind]: "" });
  const set = () => useCopyStatus.setState({ [kind]: text });
  if (typeof window === "undefined") {
    set();
    return;
  }
  window.clearTimeout(clearTimers[kind]);
  window.setTimeout(set, 30);
  // Clear it again so a reader browsing the page later does not find a stale sentence.
  clearTimers[kind] = window.setTimeout(() => {
    if (useCopyStatus.getState()[kind] === text) useCopyStatus.setState({ [kind]: "" });
  }, ANNOUNCE_MS);
}

const ANNOUNCE_MS = 8000;
const clearTimers: Record<"status" | "alert", number> = { status: 0, alert: 0 };

/** A visible toast that is also announced. */
function notify(title: string, kind: "info" | "success" | "error", detail?: string) {
  toast(title, kind, detail);
  announce(detail ? `${title} · ${detail}` : title, kind === "error" ? "alert" : "status");
}

// --- formats and feedback ------------------------------------------------------

/** How each format is named in labels and feedback, with its Korean particle. */
export function formatName(format: CopyFormat): string {
  if (format === "text") return "텍스트로";
  if (format === "tools") return "Markdown(도구 단계 포함)으로";
  return "Markdown으로";
}

export function byteSize(text: string): number {
  return new Blob([text]).size;
}

/** "메시지 3개를 Markdown으로 복사했습니다 · 4.2KB" */
export function copiedMessage(what: string, format: CopyFormat, bytes: number): string {
  return `${what} ${formatName(format)} 복사했습니다 · ${formatBytes(bytes)}`;
}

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
  // The dialog says what happened; a toast behind its scrim would repeat it.
  useCopyDialogs.getState().setFallback({ title, text, reason });
  announce(`클립보드에 복사하지 못했습니다. ${reason} 열린 창에서 직접 복사하세요.`, "alert");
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

/** "응답을" / "내 메시지를": the object of a single-turn copy. */
function turnObject(turn: GroupedTurn) {
  return turn.kind === "user" ? "내 메시지를" : "응답을";
}

/**
 * Copies one turn (Markdown unless another format is asked for). The result
 * is announced; `toast` also shows it (callers with inline feedback leave it off).
 * Resolves the feedback sentence, or "" when nothing was copied.
 */
export async function copyTurn(
  turn: GroupedTurn,
  format: CopyFormat = "markdown",
  ctx: TurnContext & { toast?: boolean } = {},
): Promise<string> {
  const text = turnText(turn, format, ctx);
  if (!text) {
    notify("복사할 내용이 없습니다", "info");
    return "";
  }
  if (!(await writeClipboard(text, "메시지 복사"))) return "";
  const message = copiedMessage(turnObject(turn), format, byteSize(text));
  if (ctx.toast) notify(message, "success");
  else announce(message);
  return message;
}

/** Copies several turns (a range or a selection), each under its role heading. */
export async function copyRange(
  turns: GroupedTurn[],
  format: CopyFormat = "markdown",
  ctx: TurnContext & { note?: string } = {},
): Promise<boolean> {
  if (turns.length === 0) {
    notify("복사할 메시지가 없습니다", "info");
    return false;
  }
  const opts = { workspaceDir: ctx.workspaceDir, surfaces: ctx.surfaces, tools: format === "tools" };
  const text = format === "text" ? turnsPlainText(turns, opts) : turnsMarkdown(turns, opts);
  const ok = await writeClipboard(text, `메시지 ${turns.length}개 복사`);
  if (ok) notify(copiedMessage(`메시지 ${turns.length}개를`, format, byteSize(text)), "success", ctx.note);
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
  const name = exportFilename(session.title, at);
  downloadBlob(new Blob([doc], { type: "text/markdown;charset=utf-8" }), name);
  notify(`메시지 ${turns.length}개를 Markdown 파일로 저장했습니다`, "success", name);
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

/** A whole-conversation job gives up after this long without progress (no headers, then no new bytes). */
export const EXPORT_IDLE_MS = 120_000;
export const EXPORT_TIMED_OUT = "대화를 불러오는 동안 2분 넘게 진행이 없어 멈췄습니다. 다시 시도하세요.";

async function fetchExport(sessionKey: string, opts: ConversationOptions, signal?: AbortSignal): Promise<Response> {
  let res: Response;
  try {
    res = await fetch(exportUrl(sessionKey, opts), { credentials: "same-origin", signal });
  } catch {
    throw new Error(signal?.aborted ? EXPORT_TIMED_OUT : "서버와 연결할 수 없습니다. 네트워크 또는 Daemon 상태를 확인하세요.");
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

export const ABORTED_EXPORT = "내보내기 도중 연결이 끊겼거나 대화가 바뀌었습니다. 다시 시도하세요.";

/** Reads the body; a connection cut mid-stream (the Daemon aborts on errors) reads as a Korean sentence. */
/** Reads the body chunk by chunk, reporting progress so a slow but moving download is not cut off. */
async function readChunks(res: Response, progress: () => void): Promise<Blob> {
  const type = res.headers.get("Content-Type") ?? "";
  if (!res.body) return res.blob();
  const reader = res.body.getReader();
  const parts: Uint8Array<ArrayBuffer>[] = [];
  for (;;) {
    const { done, value } = await reader.read();
    if (done) break;
    parts.push(new Uint8Array(value));
    progress();
  }
  return new Blob(parts, { type });
}

async function readBody<T>(read: () => Promise<T>, signal?: AbortSignal): Promise<T> {
  try {
    return await read();
  } catch {
    throw new Error(signal?.aborted ? EXPORT_TIMED_OUT : ABORTED_EXPORT);
  }
}

// --- in-flight guard -----------------------------------------------------------

interface BusyState {
  /** Session keys with a whole-conversation copy or export in flight. */
  busy: Record<string, true>;
}

export const useConversationBusy = create<BusyState>(() => ({ busy: {} }));

export function conversationBusy(sessionKey: string): boolean {
  return Boolean(useConversationBusy.getState().busy[sessionKey]);
}

/**
 * Runs one whole-conversation job per session with a progress toast that
 * stays until the job settles. A second request while one runs is refused.
 */
async function guarded(
  sessionKey: string,
  progress: string,
  run: (
    finish: (title: string, kind: "success" | "error" | "info", detail?: string) => void,
    signal: AbortSignal,
    progress: () => void,
  ) => Promise<boolean>,
): Promise<boolean> {
  if (conversationBusy(sessionKey)) {
    notify("이미 이 대화를 불러오고 있습니다", "info", "끝나면 다시 시도하세요.");
    return false;
  }
  useConversationBusy.setState((s) => ({ busy: { ...s.busy, [sessionKey]: true } }));
  const toasts = useToasts.getState();
  const id = toasts.push({ kind: "info", title: progress, detail: "전체 기록을 모으고 있습니다." }, true);
  announce(progress);
  let settled = false;
  const finish = (title: string, kind: "success" | "error" | "info", detail?: string) => {
    settled = true;
    useToasts.getState().update(id, { kind, title, detail });
    announce(detail ? `${title} · ${detail}` : title, kind === "error" ? "alert" : "status");
  };
  // A Daemon that stops answering must not leave the session busy for good.
  const controller = new AbortController();
  let timer: ReturnType<typeof setTimeout> | undefined;
  const tick = () => {
    clearTimeout(timer);
    timer = setTimeout(() => controller.abort(), EXPORT_IDLE_MS);
  };
  tick();
  try {
    return await run(finish, controller.signal, tick);
  } finally {
    clearTimeout(timer);
    if (!settled) useToasts.getState().dismiss(id);
    useConversationBusy.setState((s) => {
      const busy = { ...s.busy };
      delete busy[sessionKey];
      return { busy };
    });
  }
}

/** Downloads the whole conversation (or `from`–`to`), assembled by the Daemon across all history pages. */
export function exportConversation(sessionKey: string, opts: ConversationOptions = {}): Promise<boolean> {
  const kind = opts.format === "json" ? "JSON" : "Markdown";
  return guarded(sessionKey, `대화를 ${kind} 파일로 내보내는 중…`, async (finish, signal, progress) => {
    try {
      const res = await fetchExport(sessionKey, opts, signal);
      progress();
      const blob = await readBody(() => readChunks(res, progress), signal);
      const ext = opts.format === "json" ? "json" : "md";
      const session = useAppStore.getState().sessionsByKey[sessionKey];
      const name = dispositionFilename(res.headers.get("Content-Disposition")) || exportFilename(session?.title ?? "", Date.now(), ext);
      downloadBlob(blob, name);
      finish(`대화를 ${kind} 파일로 저장했습니다 · ${formatBytes(blob.size)}`, "success", name);
      return true;
    } catch (err) {
      finish("대화를 내보내지 못했습니다", "error", errorText(err));
      return false;
    }
  });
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
export function copyConversation(sessionKey: string, opts: ConversationOptions = {}): Promise<boolean> {
  const title = useAppStore.getState().sessionsByKey[sessionKey]?.title ?? "";
  const format: CopyFormat = opts.tools ? "tools" : "markdown";
  return guarded(sessionKey, "대화 전체를 불러오는 중…", async (finish, signal, progress) => {
    let size = 0;
    const load = async () => {
      const res = await fetchExport(sessionKey, { ...opts, format: "markdown" }, signal);
      progress();
      const text = await readBody(async () => (await readChunks(res, progress)).text(), signal);
      size = byteSize(text);
      if (size > LARGE_COPY_BYTES) throw new TooLarge(text);
      return text;
    };
    const askLarge = (text: string) => {
      // The dialog asks; the progress toast just goes away behind it.
      useCopyDialogs.getState().setLarge({ sessionKey, title, bytes: size, text, opts });
      return false;
    };
    const failed = (err: unknown) => {
      if (err instanceof TooLarge) return askLarge(err.text);
      finish("대화를 복사하지 못했습니다", "error", errorText(err));
      return false;
    };
    const done = () => {
      finish(copiedMessage("대화 전체를", format, size), "success");
      return true;
    };
    const viaFallback = async (text: string) => {
      // On refusal the fallback dialog explains; the progress toast just goes away.
      return (await writeClipboard(text, "대화 전체 복사")) ? done() : false;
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
          return await viaFallback(await pending);
        } catch (err) {
          return failed(err);
        }
      }
    }
    try {
      return await viaFallback(await load());
    } catch (err) {
      return failed(err);
    }
  });
}

/** "그래도 복사" in the size dialog: a fresh click, so the clipboard accepts it. */
export async function copyLargeAnyway(large: LargeCopy): Promise<boolean> {
  const ok = await writeClipboard(large.text, "대화 전체 복사");
  if (ok) notify(copiedMessage("대화 전체를", large.opts.tools ? "tools" : "markdown", large.bytes), "success");
  return ok;
}

/** "파일로 저장" in the size dialog: saves the text already fetched. */
export function saveLargeAsFile(large: LargeCopy) {
  const name = exportFilename(large.title, Date.now());
  downloadBlob(new Blob([large.text], { type: "text/markdown;charset=utf-8" }), name);
  notify(`대화를 Markdown 파일로 저장했습니다 · ${formatBytes(large.bytes)}`, "success", name);
}

export function formatBytes(bytes: number): string {
  const trim = (n: number) => n.toFixed(1).replace(/\.0$/, "");
  if (bytes >= 1 << 20) return `${trim(bytes / (1 << 20))}MB`;
  if (bytes >= 10 * 1024) return `${Math.round(bytes / 1024)}KB`;
  if (bytes >= 1024) return `${trim(bytes / 1024)}KB`;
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
  /** Copies the question this answer replies to together with it (assistant turns). */
  onCopyWithQuestion?: () => void;
  /** Starts selection mode with this turn selected (omit where selection is unavailable). */
  onSelect?: () => void;
  /** Copies from this turn to the end of the loaded conversation. */
  onCopyFromHere?: () => void;
}

/** Names of the selection mode and its entry, the same everywhere. */
export const SELECT_MODE = "메시지 선택";

/** Menu entries for one turn: copy formats, then range actions. The button beside the menu copies Markdown. */
export function turnMenuEntries(
  copy: (format: CopyFormat) => void,
  caps: TurnMenuCapabilities,
): (MenuEntry | "separator")[] {
  const entries: (MenuEntry | "separator")[] = [
    { label: "Markdown으로 복사 (제목·코드 서식 유지)", icon: icon(FileCode2), onSelect: () => copy("markdown") },
    { label: "텍스트로 복사 (서식 없이)", icon: icon(Copy), onSelect: () => copy("text") },
  ];
  if (caps.hasSteps) entries.push({ label: "도구 단계 포함해 복사", icon: icon(Wrench), onSelect: () => copy("tools") });
  const range: MenuEntry[] = [];
  if (caps.onCopyWithQuestion) range.push({ label: "질문과 함께 복사", icon: icon(MessagesSquare), onSelect: caps.onCopyWithQuestion });
  if (caps.onCopyFromHere) range.push({ label: "여기부터 끝까지 복사 (Markdown)", icon: icon(ArrowDownToLine), onSelect: caps.onCopyFromHere });
  if (caps.onSelect) range.push({ label: `${SELECT_MODE}…`, icon: icon(ListChecks), onSelect: caps.onSelect });
  if (range.length > 0) entries.push("separator", ...range);
  return entries;
}

/** Menu entries for a whole session (context bar, sidebar session menu, tab menu). */
export function sessionMenuEntries(
  sessionKey: string,
  capability: ExportCapability,
  extra: { busy?: boolean } = {},
): (MenuEntry | "separator")[] {
  const disabled = !capability.available || Boolean(extra.busy);
  return [
    { label: "대화 전체 복사 (Markdown)", icon: icon(ClipboardCopy), disabled, onSelect: () => void copyConversation(sessionKey) },
    { label: "도구 단계 포함해 전체 복사", icon: icon(Wrench), disabled, onSelect: () => void copyConversation(sessionKey, { tools: true }) },
    "separator",
    { label: "Markdown 파일로 저장", icon: icon(FileDown), disabled, onSelect: () => void exportConversation(sessionKey) },
    { label: "JSON 파일로 저장 (도구 단계 포함)", icon: icon(FileJson), disabled, onSelect: () => void exportConversation(sessionKey, { format: "json", tools: true }) },
  ];
}
