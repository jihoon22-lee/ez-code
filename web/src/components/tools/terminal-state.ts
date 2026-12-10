export interface TerminalRecord {
  id: string;
  workspace: string;
  status: string;
  exitCode?: number;
  created?: number;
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
 * only when the Daemon says that folder is gone (404 with its own message) or
 * no longer acceptable (400 with its own message, e.g. it became a symlink).
 * A bare 404 (unknown workspace or session), the older Daemon's 400 for an
 * unknown field and every other refusal are final.
 */
export function shouldRetryAtRoot(cwd: string, error: { status?: number; message?: string } | unknown): boolean {
  if (!cwd || typeof error !== "object" || error === null) return false;
  const { status, message } = error as { status?: number; message?: string };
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
  return `터미널 ${position}${cwd ? ` (${cwd})` : ""}에서 실행 중인 작업(서버, 빌드 등)이 끝납니다.`;
}

/** What "다른 터미널 닫기" tells the user before it closes `others` (positions come from `all`). */
export function closeOthersDescription(all: TerminalRecord[], others: TerminalRecord[]): string {
  const running = others.filter((t) => !isEnded(t));
  const ended = others.length - running.length;
  if (running.length === 0) return `종료된 터미널 ${others.length}개를 닫습니다.`;
  const names = running.map((t) => all.indexOf(t) + 1).join(", ");
  const base = `터미널 ${names}에서 실행 중인 작업(서버, 빌드 등)이 끝납니다.`;
  return ended > 0 ? `${base} 종료된 터미널 ${ended}개도 함께 닫습니다.` : base;
}
