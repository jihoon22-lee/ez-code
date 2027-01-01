import type { Project, Provider, Session, Workspace } from "./types";

export function cn(...classes: (string | false | null | undefined)[]): string {
  return classes.filter(Boolean).join(" ");
}

export function basename(dir: string): string {
  const cleaned = dir.replace(/\/+$/, "");
  const idx = cleaned.lastIndexOf("/");
  return idx >= 0 ? cleaned.slice(idx + 1) : cleaned || dir;
}

export function shortPath(dir: string): string {
  const cleaned = dir.replace(/\/+$/, "");
  const parts = cleaned.split("/").filter(Boolean);
  if (parts.length <= 2) return cleaned;
  return `…/${parts.slice(-2).join("/")}`;
}

export function workspaceLabel(ws: Workspace): string {
  const base = basename(ws.directory);
  // ez-code names the folder of a Worktree it makes by an ID, which says nothing to a reader.
  if (/\/managed-worktrees\/[0-9a-f]{32}\/?$/.test(ws.directory)) return ws.branch || `Worktree ${base.slice(0, 8)}`;
  return ws.branch && ws.branch !== base ? `${ws.branch} · ${base}` : base;
}

/** The workspace at the project's own directory, else the first. */
export function primaryWorkspace(project: Project): Workspace | undefined {
  return project.workspaces.find((w) => w.directory === project.directory) ?? project.workspaces[0];
}

/** The name of a model without its provider's: "anthropic/claude-sonnet-4-5" reads "claude-sonnet-4-5". */
export function modelLabel(id: string): string {
  return id.includes("/") ? id.slice(id.indexOf("/") + 1) : id;
}

/**
 * Where a session works: its Project, and the branch. A branch names its
 * folder, because Git has it checked out in one only; without a branch it is
 * the folder's name, or nothing when that is the Project's own.
 */
export function sessionPlace(session: Pick<Session, "project" | "workspace">, projects: readonly Project[]): string[] {
  const project = projects.find((p) => p.id === session.project);
  const ws = project?.workspaces.find((w) => w.id === session.workspace);
  const at = ws && (ws.branch || (ws.directory === project?.directory ? "" : workspaceLabel(ws)));
  return [project?.name, at].filter((part) => part !== undefined).filter(Boolean);
}

/** The same in one line: "결제 서비스 / main". */
export function sessionWhere(session: Pick<Session, "project" | "workspace">, projects: readonly Project[]): string {
  return sessionPlace(session, projects).join(" / ");
}

/** What the title of a session leaves out: where it works, and on which Provider and model. */
export function sessionFacts(
  session: Pick<Session, "project" | "workspace" | "provider" | "model"> | undefined,
  projects: readonly Project[],
  providers: readonly Provider[],
): string {
  if (!session) return "";
  const provider = providers.find((p) => p.id === session.provider)?.name ?? session.provider;
  return [sessionWhere(session, projects), provider, session.model && modelLabel(session.model)].filter(Boolean).join(" · ");
}

export function isRunningStatus(status?: string): boolean {
  return status === "running" || status === "busy" || status === "retry";
}

/** Requests of the session itself that wait for an answer. */
export function pendingOf(s: Pick<Session, "attention">): number {
  return s.attention.permissions + s.attention.questions;
}

export function formatTokens(n?: number): string {
  if (!n || n <= 0) return "0";
  if (n >= 1_000_000) return `${(n / 1_000_000).toFixed(2)}M`;
  if (n >= 1_000) return `${(n / 1_000).toFixed(1)}k`;
  return String(n);
}

export function formatKiB(kib?: number): string {
  if (!kib || kib <= 0) return "0 MB";
  if (kib >= 1024 * 1024) return `${(kib / (1024 * 1024)).toFixed(2)} GB`;
  return `${(kib / 1024).toFixed(1)} MB`;
}

// The same formatter serves all rows. Constructing a locale formatter for
// each mounted message dominates rendering when a history page is prepended.
let shortDate: Intl.DateTimeFormat | undefined;
let clock: Intl.DateTimeFormat | undefined;

export function formatRelativeTime(ms?: number, now = Date.now()): string {
  if (!ms) return "";
  const diff = Math.max(0, now - ms);
  const sec = Math.floor(diff / 1000);
  if (sec < 60) return "방금";
  const min = Math.floor(sec / 60);
  if (min < 60) return `${min}분 전`;
  const hr = Math.floor(min / 60);
  if (hr < 24) return `${hr}시간 전`;
  const day = Math.floor(hr / 24);
  if (day < 7) return `${day}일 전`;
  if (!Number.isFinite(ms) || Math.abs(ms) > 8.64e15) return "";
  shortDate ??= new Intl.DateTimeFormat("ko-KR", { month: "short", day: "numeric" });
  return shortDate.format(ms);
}

export function formatClockTime(ms?: number): string {
  if (!ms || !Number.isFinite(ms) || Math.abs(ms) > 8.64e15) return "";
  clock ??= new Intl.DateTimeFormat("ko-KR", { hour: "2-digit", minute: "2-digit" });
  return clock.format(ms);
}
