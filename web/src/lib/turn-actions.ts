// Turn and selection actions need the local Markdown serializer. The
// overview and sidebar export complete documents from the Daemon.
import { useAppStore } from "../store/app-store";
import { announce, byteSize, copiedMessage, downloadBlob, notify, writeClipboard, type CopyFormat } from "./conversation-actions";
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
