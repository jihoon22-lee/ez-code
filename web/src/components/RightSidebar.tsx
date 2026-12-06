import { lazy, Suspense, useMemo } from "react";
import {
  BarChart3,
  FileCode2,
  GitBranch,
  Github,
  Puzzle,
  Terminal,
  X,
} from "lucide-react";
import { cn, workspaceLabel } from "../lib/utils";
import { useAppStore } from "../store/app-store";
import { getFocusedSessionKey, useUI, type RightTab } from "../store/ui-store";
import { Select } from "../ui/primitives";

const ExtensionsPanel = lazy(() => import("./tools/ExtensionsPanel").then((m) => ({ default: m.ExtensionsPanel })));
const FilesPanel = lazy(() => import("./tools/FilesPanel").then((m) => ({ default: m.FilesPanel })));
const GitHubPanel = lazy(() => import("./tools/GitHubPanel").then((m) => ({ default: m.GitHubPanel })));
const GitPanel = lazy(() => import("./tools/GitPanel").then((m) => ({ default: m.GitPanel })));
const TerminalPanel = lazy(() => import("./tools/TerminalPanel").then((m) => ({ default: m.TerminalPanel })));
const UsageLoadPanel = lazy(() => import("./tools/UsageLoadPanel").then((m) => ({ default: m.UsageLoadPanel })));

export function RightSidebar({ mobile, onClose }: { mobile?: boolean; onClose?: () => void }) {
  const projects = useAppStore((s) => s.projects);
  const sessions = useAppStore((s) => s.sessions);

  const focusedKey = useUI(getFocusedSessionKey);
  const rightTab = useUI((s) => s.rightTab);
  const setRightTab = useUI((s) => s.setRightTab);
  const terminalDockedBottom = useUI((s) => s.terminalDockedBottom);
  const workspaceByProject = useUI((s) => s.workspaceByProject);
  const setProjectWorkspace = useUI((s) => s.setProjectWorkspace);
  const toggleRightSidebar = useUI((s) => s.toggleRightSidebar);

  const focusedSession = useMemo(
    () => sessions.find((s) => s.key === focusedKey),
    [sessions, focusedKey],
  );

  // Sync project & workspace automatically with whichever session pane is focused!
  const project = useMemo(() => {
    if (focusedSession) {
      return projects.find((p) => p.id === focusedSession.project) ?? projects[0];
    }
    return projects[0];
  }, [projects, focusedSession]);

  const workspace = useMemo(() => {
    if (!project) return undefined;
    // Allow explicit manual worktree selection via workspaceByProject while defaulting to focused session's workspace!
    const override = workspaceByProject[project.id];
    if (override) {
      const matched = project.workspaces.find((w) => w.id === override);
      if (matched) return matched;
    }
    if (focusedSession && focusedSession.project === project.id) {
      return project.workspaces.find((w) => w.id === focusedSession.workspace) ?? project.workspaces[0];
    }
    return project.workspaces[0];
  }, [project, focusedSession, workspaceByProject]);

  const tabs: { id: RightTab; label: string; icon: React.ReactNode }[] = [
    { id: "files", label: "파일", icon: <FileCode2 size={13} /> },
    { id: "git", label: "Git", icon: <GitBranch size={13} /> },
    { id: "github", label: "GitHub", icon: <Github size={13} /> },
    { id: "usage", label: "사용량", icon: <BarChart3 size={13} /> },
    { id: "extensions", label: "확장", icon: <Puzzle size={13} /> },
    ...(!terminalDockedBottom || mobile ? [{ id: "terminal" as const, label: "터미널", icon: <Terminal size={13} /> }] : []),
  ];

  const activeTab: RightTab = tabs.some((t) => t.id === rightTab) ? rightTab : "files";

  return (
    <div className={cn("flex flex-col h-full bg-panel min-w-0", !mobile && "border-l border-border")}>
      {/* Context Header */}
      <div className="px-3 py-2 border-b border-border flex items-center justify-between gap-2 shrink-0">
        <div className="min-w-0 flex-1">
          <div className="flex items-center gap-1.5 min-w-0">
            <span className="text-[12.5px] font-semibold text-text truncate">
              {project?.name ?? "프로젝트 없음"}
            </span>
            {focusedSession && (
              <span className="text-[11px] text-faint truncate hidden sm:inline">
                · {focusedSession.title}
              </span>
            )}
          </div>
          {project && project.workspaces.length > 1 && workspace && (
            <Select
              value={workspace.id}
              onChange={(e) => setProjectWorkspace(project.id, e.target.value)}
              className="mt-1 h-6.5 w-full text-[11.5px] font-mono"
            >
              {project.workspaces.map((w) => (
                <option key={w.id} value={w.id}>
                  {workspaceLabel(w, project.name)}
                </option>
              ))}
            </Select>
          )}
        </div>
        <button
          type="button"
          aria-label="우측 도구 닫기"
          onClick={onClose ?? toggleRightSidebar}
          className="h-7 w-7 inline-flex items-center justify-center rounded-md text-dim hover:text-text hover:bg-panel2 cursor-pointer shrink-0"
        >
          <X size={14} />
        </button>
      </div>

      {/* Compact 6-Tab Strip (fits cleanly without clipping!) */}
      <div
        role="tablist"
        aria-label="워크스페이스 도구"
        className="px-1.5 py-1 border-b border-border bg-panel2/40 grid grid-cols-3 sm:flex sm:items-center gap-0.5 shrink-0"
      >
        {tabs.map((tab) => (
          <button
            key={tab.id}
            type="button"
            role="tab"
            aria-selected={activeTab === tab.id}
            onClick={() => setRightTab(tab.id)}
            className={cn(
              "inline-flex items-center justify-center gap-1 px-2 h-8 sm:h-7.5 rounded-md text-[11.5px] font-medium transition-colors cursor-pointer whitespace-nowrap flex-1",
              activeTab === tab.id
                ? "bg-panel text-text border border-border2 shadow-xs"
                : "text-dim hover:text-text hover:bg-panel2 border border-transparent",
            )}
          >
            <span className={activeTab === tab.id ? "text-accent" : "text-faint"}>{tab.icon}</span>
            <span>{tab.label}</span>
          </button>
        ))}
      </div>

      {/* Active Inspector Panel */}
      <div className="flex-1 min-h-0">
        {!project || !workspace ? (
          <div className="p-4 text-[12.5px] text-faint">프로젝트를 등록하면 파일·Git·사용량·확장을 탐색할 수 있습니다.</div>
        ) : (
          <Suspense fallback={<div className="p-4 text-[12px] text-faint">도구 불러오는 중…</div>}>
            {activeTab === "files" ? (
              <FilesPanel workspaceId={workspace.id} mobile={mobile} />
            ) : activeTab === "git" ? (
              <GitPanel workspaceId={workspace.id} mobile={mobile} />
            ) : activeTab === "github" ? (
              <GitHubPanel workspaceId={workspace.id} projectId={project.id} mobile={mobile} />
            ) : activeTab === "usage" ? (
              <UsageLoadPanel projectId={project.id} />
            ) : activeTab === "extensions" ? (
              <ExtensionsPanel
                sessionKey={focusedSession?.key}
                workspaceId={workspace.id}
                providerId={focusedSession?.provider}
              />
            ) : (
              <TerminalPanel workspaceId={workspace.id} />
            )}
          </Suspense>
        )}
      </div>
    </div>
  );
}
