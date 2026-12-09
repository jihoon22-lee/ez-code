export interface TerminalRecord {
  id: string;
  workspace: string;
  status: string;
  exitCode?: number;
  created?: number;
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

// The tab to select after `closedId` disappears: the neighbour, preferring the next one.
export function nextActiveId(list: TerminalRecord[], closedId: string, activeId: string): string {
  if (activeId !== closedId && list.some((terminal) => terminal.id === activeId)) return activeId;
  const index = list.findIndex((terminal) => terminal.id === closedId);
  const rest = list.filter((terminal) => terminal.id !== closedId);
  return rest[Math.min(Math.max(index, 0), rest.length - 1)]?.id ?? "";
}
