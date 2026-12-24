// Menu builders for sidebar project and workspace rows.

import { ChevronsDownUp, ChevronsUpDown, Copy, FileCode2, FolderGit2, FolderTree, GitBranch, Plus, Settings2, Star, StarOff, Terminal, Unplug } from "lucide-react";
import type { MenuNode } from "../../ui/menu-model";
import type { Project, Provider, Session, Workspace } from "../types";
import { isRunningStatus, pendingOf } from "../utils";

const ICON = 13;

/** The workspace at the project's own directory, else the first. */
export function primaryWorkspace(project: Project): Workspace | undefined {
  return project.workspaces.find((w) => w.directory === project.directory) ?? project.workspaces[0];
}

/**
 * Why a project cannot be unregistered right now, from what the browser
 * knows. The Daemon still has the last word (it also counts open terminals)
 * and its reason is shown when it refuses.
 */
export function unregisterBlock(project: Project, sessions: Session[], providers: Provider[] = []): string | undefined {
  // The Daemon refuses while any Provider's state cannot be read.
  const unready = providers.find((p) => p.lifecycle !== "running" || !p.health?.api);
  if (unready) return `${unready.name}의 작업 상태를 확인할 수 없습니다`;
  const own = sessions.filter((s) => s.project === project.id);
  const running = own.filter((s) => isRunningStatus(s.status)).length;
  if (running > 0) return `실행 중인 작업이 ${running}개 있습니다`;
  const pending = own.reduce((n, s) => n + pendingOf(s), 0);
  if (pending > 0) return `응답을 기다리는 요청이 ${pending}건 있습니다`;
  if (own.some((s) => !s.attention.known)) return "응답이 필요한 요청이 있는지 확인할 수 없습니다";
  return undefined;
}

export interface ProjectMenuState {
  project: Project;
  /** Some provider is running and can start a session. */
  canStartSession: boolean;
  /** Every project id in the sidebar and how many are folded. */
  projectCount: number;
  collapsedCount: number;
  unregisterBlock?: string;
}

export interface ProjectMenuActions {
  newSession: () => void;
  openTerminal: () => void;
  openFiles: () => void;
  openGit: () => void;
  showWorktrees: () => void;
  toggleFavorite: () => void;
  collapseAll: () => void;
  expandAll: () => void;
  copyPath: () => void;
  settings: () => void;
  unregister: () => void;
}

export function buildProjectMenu(s: ProjectMenuState, a: ProjectMenuActions): MenuNode[] {
  const { project } = s;
  const hasWorkspace = project.workspaces.length > 0;
  const noWorkspace = "등록된 작업 경로가 없습니다";
  const favorite = Boolean(project.favorite);
  return [
    { id: "new-session", label: "새 세션", icon: <Plus size={ICON} />, disabled: !s.canStartSession, reason: "실행 중인 Provider가 없습니다", onSelect: a.newSession },
    "separator",
    { id: "terminal", label: "터미널 열기", icon: <Terminal size={ICON} />, disabled: !hasWorkspace, reason: noWorkspace, onSelect: a.openTerminal },
    { id: "files", label: "파일 보기", icon: <FileCode2 size={ICON} />, disabled: !hasWorkspace, reason: noWorkspace, onSelect: a.openFiles },
    { id: "git", label: "Git 변경 보기", icon: <GitBranch size={ICON} />, disabled: !hasWorkspace, reason: noWorkspace, onSelect: a.openGit },
    { id: "worktrees", label: "Worktree 목록", icon: <FolderGit2 size={ICON} />, onSelect: a.showWorktrees },
    "separator",
    { id: "favorite", label: favorite ? "즐겨찾기 해제" : "즐겨찾기", icon: favorite ? <StarOff size={ICON} /> : <Star size={ICON} />, onSelect: a.toggleFavorite },
    // Only the bulk actions that would change something are offered.
    ...(s.collapsedCount < s.projectCount
      ? [{ id: "collapse-all", label: "모든 프로젝트 접기", icon: <ChevronsDownUp size={ICON} />, onSelect: a.collapseAll }]
      : []),
    ...(s.collapsedCount > 0
      ? [{ id: "expand-all", label: "모든 프로젝트 펼치기", icon: <ChevronsUpDown size={ICON} />, onSelect: a.expandAll }]
      : []),
    "separator",
    { id: "copy-path", label: "경로 복사", icon: <Copy size={ICON} />, onSelect: a.copyPath },
    { id: "settings", label: "프로젝트 설정", icon: <Settings2 size={ICON} />, onSelect: a.settings },
    "separator",
    {
      id: "unregister",
      label: "등록 해제",
      icon: <Unplug size={ICON} />,
      danger: true,
      disabled: Boolean(s.unregisterBlock),
      reason: s.unregisterBlock,
      onSelect: a.unregister,
    },
  ];
}

export interface WorkspaceMenuState {
  workspace: Workspace;
  canStartSession: boolean;
}

export interface WorkspaceMenuActions {
  newSession: () => void;
  openTerminal: () => void;
  openFiles: () => void;
  copyPath: () => void;
  copyBranch: () => void;
}

export function buildWorkspaceMenu(s: WorkspaceMenuState, a: WorkspaceMenuActions): MenuNode[] {
  return [
    { id: "new-session", label: "이 작업 경로에 새 세션", icon: <Plus size={ICON} />, disabled: !s.canStartSession, reason: "실행 중인 Provider가 없습니다", onSelect: a.newSession },
    "separator",
    { id: "terminal", label: "터미널 열기", icon: <Terminal size={ICON} />, onSelect: a.openTerminal },
    { id: "files", label: "파일 보기", icon: <FolderTree size={ICON} />, onSelect: a.openFiles },
    "separator",
    { id: "copy-path", label: "경로 복사", icon: <Copy size={ICON} />, onSelect: a.copyPath },
    {
      id: "copy-branch",
      label: "브랜치 이름 복사",
      icon: <GitBranch size={ICON} />,
      disabled: !s.workspace.branch,
      reason: "브랜치를 확인할 수 없습니다 (Git 저장소가 아니거나 분리된 HEAD입니다)",
      onSelect: a.copyBranch,
    },
  ];
}
