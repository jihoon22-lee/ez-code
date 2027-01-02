export interface TerminalRecord {
  id: string;
  workspace: string;
  status: string;
  exitCode?: number;
  started?: number;
  /** Folder the shell started in, relative to the workspace ("" = its root). Absent on an older Daemon. */
  cwd?: string;
}

export type TerminalPhase = "running" | "closing" | "exited" | "failed";

// IDs the user closed or that exited cleanly. An older Daemon keeps ended
// terminals in its list after DELETE, so the UI hides them for the page session.
// Shared by every TerminalPanel instance (right sidebar, mobile sheet, bottom dock).
export const dismissedTerminals = new Set<string>();

export function terminalPhase(terminal: Pick<TerminalRecord, "status">): TerminalPhase {
  switch (terminal.status) {
    case "closing":
      return "closing";
    case "failed":
      return "failed";
    case "exited":
    case "closed":
      return "exited";
    default:
      return "running";
  }
}

export function isEnded(terminal: TerminalRecord): boolean {
  const phase = terminalPhase(terminal);
  return phase === "exited" || phase === "failed";
}

// Exit code 0 means the user left the shell (`exit`, Ctrl+D): the tab closes itself.
export function exitedCleanly(terminal: TerminalRecord): boolean {
  return terminalPhase(terminal) === "exited" && terminal.exitCode === 0;
}

export function terminalStatusLabel(terminal: TerminalRecord): string {
  switch (terminalPhase(terminal)) {
    case "closing":
      return "닫는 중";
    case "failed":
      return "정리 실패";
    case "exited":
      return `종료됨 (코드 ${terminal.exitCode ?? 0})`;
    default:
      return "실행 중";
  }
}

export function terminalDotClass(terminal: TerminalRecord): string {
  switch (terminalPhase(terminal)) {
    case "closing":
      return "bg-warning";
    case "failed":
      return "bg-danger";
    case "exited":
      return exitedCleanly(terminal) ? "bg-faint" : "bg-danger";
    default:
      return "bg-success";
  }
}

export function visibleTerminals(list: TerminalRecord[], dismissed: ReadonlySet<string> = dismissedTerminals): TerminalRecord[] {
  return list.filter((terminal) => !dismissed.has(terminal.id));
}

// A failed terminal still blocks project removal and updates on the Daemon, so a
// list that contains one always shows it again, even if the user closed it before.
export function resurfaceFailed(list: TerminalRecord[], dismissed: Set<string> = dismissedTerminals): TerminalRecord[] {
  for (const terminal of list) if (terminalPhase(terminal) === "failed") dismissed.delete(terminal.id);
  return visibleTerminals(list, dismissed);
}

// Terminals whose shell left with exit code 0 and that were not already dismissed.
// Callers add them to the dismissed set before sending DELETE, so each is attempted once.
export function autoDismissTargets(list: TerminalRecord[], dismissed: ReadonlySet<string> = dismissedTerminals): string[] {
  return list.filter((terminal) => exitedCleanly(terminal) && !dismissed.has(terminal.id)).map((terminal) => terminal.id);
}

export type DismissMode = "user" | "auto";

// refetch: the terminal is gone or the epoch is stale, reload the list.
// keep: stay hidden without retrying. rollback: show the tab again and explain.
export function dismissFailureAction(mode: DismissMode, status: number): "refetch" | "keep" | "rollback" {
  if (status === 404) return "refetch";
  if (mode === "auto" && status !== 409) return "keep";
  return "rollback";
}

// Whether "run in terminal" can send input to the active tab.
export function canRunInTerminal(list: TerminalRecord[], activeId: string): boolean {
  return list.some((terminal) => terminal.id === activeId && terminalPhase(terminal) === "running");
}

export interface TerminalView {
  terminals: TerminalRecord[];
  activeId: string;
}

// The tab to select after `closedId` disappears: the neighbour, preferring the next one.
export function nextActiveId(list: TerminalRecord[], closedId: string, activeId: string): string {
  if (activeId !== closedId && list.some((terminal) => terminal.id === activeId)) return activeId;
  const index = list.findIndex((terminal) => terminal.id === closedId);
  const rest = list.filter((terminal) => terminal.id !== closedId);
  return rest[Math.min(Math.max(index, 0), rest.length - 1)]?.id ?? "";
}

// State updaters. They take the previous view so several dismissals in one pass
// cannot bring an already closed tab back.
export function removeTerminal(view: TerminalView, id: string): TerminalView {
  return {
    terminals: view.terminals.filter((terminal) => terminal.id !== id),
    activeId: nextActiveId(view.terminals, id, view.activeId),
  };
}

// List answers can arrive out of order (the reload when the panel is shown can land
// after the one that followed a creation). Only the latest request may replace the view.
export function latestRequests(): { begin: () => number; isLatest: (request: number) => boolean } {
  let latest = 0;
  return { begin: () => ++latest, isLatest: (request) => request === latest };
}

export function replaceTerminals(view: TerminalView, list: TerminalRecord[]): TerminalView {
  return { terminals: list, activeId: list.some((terminal) => terminal.id === view.activeId) ? view.activeId : list[0]?.id ?? "" };
}

/**
 * A restart that asked for the old folder falls back to the workspace root
 * only when the Daemon says that folder is gone or no longer acceptable (for
 * example it became a symlink). It says so with a code. A Daemon older than
 * the codes says it only with its sentence (404 and 400), so that is read
 * when no code came, and only then: a refusal with another code is not one
 * of the two whatever its sentence holds. A bare 404 (unknown workspace or
 * session), the older Daemon's 400 for an unknown field and every other
 * refusal are final.
 */
export function shouldRetryAtRoot(cwd: string, error: { status?: number; message?: string; code?: string } | unknown): boolean {
  if (!cwd || typeof error !== "object" || error === null) return false;
  const { status, message, code } = error as { status?: number; message?: string; code?: string };
  if (code) return code === "terminal-directory-missing" || code === "terminal-directory-invalid";
  if (typeof message !== "string") return false;
  if (status === 404) return message.includes("폴더를 찾을 수 없습니다");
  return status === 400 && message.includes("터미널을 열 폴더를 확인하세요");
}

/**
 * Whether closing this terminal ends a live shell, so the user is asked
 * first. A shell idle at its prompt counts: its history and whatever it
 * started go with it. Ended and failed tabs close at once, and so does one
 * that is already being closed.
 */
export function closeNeedsConfirm(terminal: TerminalRecord | undefined): boolean {
  return terminal !== undefined && terminalPhase(terminal) === "running";
}

/** What the confirmation says before one running terminal is closed (`position` is 1-based, as in its tab). */
export function closeTerminalDescription(position: number, cwd?: string): string {
  return `터미널 ${position}${cwd ? ` (${cwd})` : ""}에서 실행 중인 명령(서버, 빌드 등)이 끝납니다.`;
}

/** What "다른 터미널 닫기" tells the user before it closes `others` (positions come from `all`). */
export function closeOthersDescription(all: TerminalRecord[], others: TerminalRecord[]): string {
  const running = others.filter(closeNeedsConfirm);
  const ended = others.length - running.length;
  if (running.length === 0) return `종료된 터미널 ${others.length}개를 닫습니다.`;
  const names = running.map((t) => all.indexOf(t) + 1).join(", ");
  const base = `터미널 ${names}에서 실행 중인 명령(서버, 빌드 등)이 끝납니다.`;
  return ended > 0 ? `${base} 종료된 터미널 ${ended}개도 함께 닫습니다.` : base;
}

/** Only the tabs selected when the command was invoked, even if another tab appears before confirmation. */
export interface TerminalBatch {
  epoch: string;
  keep: TerminalRecord;
  targets: TerminalRecord[];
  description: string;
}

export function otherTerminals(all: TerminalRecord[], keep: TerminalRecord, epoch: string): TerminalBatch {
  const targets = all.filter((t) => t.id !== keep.id && terminalPhase(t) !== "closing");
  return { epoch, keep, targets, description: closeOthersDescription(all, targets) };
}

export function stillSelected(batch: TerminalBatch, epoch: string, current: TerminalRecord[]): boolean {
  return !!epoch && epoch === batch.epoch && [batch.keep, ...batch.targets].every((old) =>
    current.some((t) => t.id === old.id && t.workspace === old.workspace && t.started === old.started && t.status === old.status),
  );
}

// --- Output stream -----------------------------------------------------------
//
// A terminal's output comes over a WebSocket, or over SSE where WebSockets do
// not pass. Either can drop (a Gateway restart, a sleeping laptop): the panel
// then reconnects from the byte offset it has, with a growing delay, and says
// so when it gives up. These functions decide; TerminalPanel does the I/O.

export type StreamTransport = "ws" | "sse";

export interface StreamLink {
  /** Transport of the current attempt (or of the next one, in a retry step). */
  transport: StreamTransport;
  /** Attempts in a row that ended without a stream, since one last opened. */
  failures: number;
  /** A WebSocket has opened for this terminal, so the path to the Daemon carries them. */
  wsWorked: boolean;
}

/** Retries after the stream is lost before the panel shows "연결 끊김". */
export const STREAM_RETRY_LIMIT = 10;
export const STREAM_RETRY_BASE_MS = 1000;
export const STREAM_RETRY_MAX_MS = 15000;
/** After this many failures in a row the terminal list is checked: the terminal itself may be gone. */
export const STREAM_RECHECK_AFTER = 3;

export const initialStreamLink: StreamLink = { transport: "ws", failures: 0, wsWorked: false };

/** The attempt opened. */
export function streamOpened(link: StreamLink): StreamLink {
  return { transport: link.transport, failures: 0, wsWorked: link.wsWorked || link.transport === "ws" };
}

export type StreamStep =
  | { kind: "retry"; link: StreamLink; delayMs: number }
  | { kind: "give-up"; link: StreamLink };

/**
 * The attempt failed or the open stream dropped. Whether that attempt ever
 * opened makes no difference: every loss schedules the next attempt until
 * the limit. Until a WebSocket has opened once, the two transports alternate
 * (the first switch to SSE is immediate, as a proxy may refuse WebSockets).
 */
export function streamLost(link: StreamLink): StreamStep {
  const failures = link.failures + 1;
  if (failures > STREAM_RETRY_LIMIT) return { kind: "give-up", link: { ...link, failures } };
  const transport: StreamTransport = link.wsWorked || link.transport === "sse" ? "ws" : "sse";
  const immediate = failures === 1 && !link.wsWorked && link.transport === "ws";
  const delayMs = immediate ? 0 : Math.min(STREAM_RETRY_MAX_MS, STREAM_RETRY_BASE_MS * 2 ** (failures - 1));
  return { kind: "retry", link: { transport, failures, wsWorked: link.wsWorked }, delayMs };
}

/** "다시 연결": the count starts over. */
export function streamReconnect(link: StreamLink): StreamLink {
  return { transport: "ws", failures: 0, wsWorked: link.wsWorked };
}

/**
 * A failed reload of the terminal list keeps the tabs when nothing answered
 * (network error, Gateway or Daemon down): the shells are most likely still
 * running. An answer from the Daemon (4xx) is final and clears them.
 */
export function keepTabsOnListFailure(status: number): boolean {
  return status === 0 || status >= 500;
}
