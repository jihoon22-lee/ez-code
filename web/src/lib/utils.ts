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

export function workspaceLabel(ws: Workspace, projectName?: string): string {
  const base = basename(ws.directory);
  if (ws.branch && ws.branch !== base) {
    return `${ws.branch} · ${base}`;
  }
  if (projectName && base === projectName && ws.primary) {
    return ws.branch ? `${ws.branch} (기본)` : `${base} (기본)`;
  }
  return base;
}

/**
 * Where a session runs, as one line: project · workspace · provider. The
 * project's own folder reads as its branch (or nothing); other worktrees by
 * their label.
 */
export function sessionPlace(
  session: Pick<Session, "project" | "workspace" | "provider">,
  projects: readonly Project[],
  providers: readonly Provider[],
): string {
  const project = projects.find((p) => p.id === session.project);
  const ws = project?.workspaces.find((w) => w.id === session.workspace);
  const wsText = ws
    ? ws.directory.replace(/\/+$/, "").endsWith(`/${project?.name ?? ""}`)
      ? ws.branch ?? ""
      : workspaceLabel(ws, project?.name)
    : "";
  const provider = providers.find((p) => p.id === session.provider);
  return [project?.name, wsText, provider?.name].filter(Boolean).join(" · ");
}

export function isRunningStatus(status?: string): boolean {
  return status === "running" || status === "busy" || status === "retry";
}

export function statusMeta(status?: string): {
  label: string;
  dotClass: string;
  badgeClass: string;
} {
  switch (status) {
    case "running":
    case "busy":
      return { label: "실행 중", dotClass: "bg-status-running", badgeClass: "text-status-running bg-status-running/12 border-status-running/30" };
    case "retry":
      return { label: "재시도", dotClass: "bg-warning", badgeClass: "text-warning bg-warning/12 border-warning/30" };
    case "succeeded":
      return { label: "완료", dotClass: "bg-success", badgeClass: "text-success bg-success/12 border-success/30" };
    case "failed":
    case "error":
      return { label: "오류", dotClass: "bg-danger", badgeClass: "text-danger bg-danger/12 border-danger/30" };
    case "interrupted":
      return { label: "중단됨", dotClass: "bg-warning", badgeClass: "text-warning bg-warning/12 border-warning/30" };
    default:
      return { label: "대기", dotClass: "bg-faint/60", badgeClass: "text-dim bg-panel2 border-border" };
  }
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

export function formatRelativeTime(ms?: number): string {
  if (!ms) return "";
  const diff = Math.max(0, Date.now() - ms);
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
