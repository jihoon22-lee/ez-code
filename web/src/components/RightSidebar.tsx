import { lazy, Suspense, useEffect, useLayoutEffect, useMemo, useRef, useState } from "react";
import {
  BarChart3,
  FileCode2,
  GitBranch,
  Github,
  Puzzle,
  Terminal,
  X,
} from "lucide-react";
import { activeToolsScope } from "../lib/tools-scope";
import { cn, workspaceLabel } from "../lib/utils";
import { useAppStore } from "../store/app-store";
import { useDirtyEditors } from "../store/editor-buffers";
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
  const toolsScope = useUI((s) => activeToolsScope(s.toolsScope, getFocusedSessionKey(s)));
  const setProjectWorkspace = useUI((s) => s.setProjectWorkspace);
  const unsaved = useDirtyEditors();
  const unsavedTitle = useMemo(() => {
    if (unsaved.length === 0) return undefined;
    const label = (workspaceId: string) => {
      for (const p of projects) {
        const w = p.workspaces.find((x) => x.id === workspaceId);
        if (w) return workspaceLabel(w, p.name);
      }
      return workspaceId;
    };
    return `저장 안 됨: ${unsaved.map((u) => `${u.path} (${label(u.workspace)})`).join(", ")}`;
  }, [unsaved, projects]);

  const focusedSession = useMemo(
    () => sessions.find((s) => s.key === focusedKey),
    [sessions, focusedKey],
  );

  // Sync project & workspace automatically with whichever session pane is focused!
  const project = useMemo(() => {
    const scoped = toolsScope && projects.find((p) => p.id === toolsScope.projectId);
    if (scoped) return scoped;
    if (focusedSession) {
      return projects.find((p) => p.id === focusedSession.project);
    }
    return projects[0];
  }, [projects, focusedSession, toolsScope]);

  // Scope manual worktree overrides per focused session so switching to a session
  // on a different worktree never gets stuck showing the previous session's worktree.
  const scopeKey = `${project?.id ?? ""}::${focusedSession?.key ?? ""}`;
  const [manualOverride, setManualOverride] = useState<Record<string, string>>({});

  const workspace = useMemo(() => {
    if (!project) return undefined;
    const scopedWs = toolsScope && project.workspaces.find((w) => w.id === toolsScope.workspaceId);
    if (scopedWs) return scopedWs;
    const sessionManual = manualOverride[scopeKey];
    if (sessionManual) {
      const matched = project.workspaces.find((w) => w.id === sessionManual);
      if (matched) return matched;
    }
    if (focusedSession && focusedSession.project === project.id) {
      return project.workspaces.find((w) => w.id === focusedSession.workspace) ?? project.workspaces[0];
    }
    const projOverride = workspaceByProject[project.id];
    if (projOverride) {
      const matched = project.workspaces.find((w) => w.id === projOverride);
      if (matched) return matched;
    }
    return project.workspaces[0];
  }, [project, focusedSession, workspaceByProject, manualOverride, scopeKey, toolsScope]);

  const tabs: { id: RightTab; label: string; icon: React.ReactNode }[] = [
    { id: "files", label: "파일", icon: <FileCode2 size={13} /> },
    { id: "git", label: "Git", icon: <GitBranch size={13} /> },
    { id: "github", label: "GitHub", icon: <Github size={13} /> },
    { id: "usage", label: "사용량", icon: <BarChart3 size={13} /> },
    { id: "extensions", label: "확장", icon: <Puzzle size={13} /> },
    ...(!terminalDockedBottom || mobile ? [{ id: "terminal" as const, label: "터미널", icon: <Terminal size={13} /> }] : []),
  ];

  const activeTab: RightTab = tabs.some((t) => t.id === rightTab) ? rightTab : "files";
  const [visitedTabs, setVisitedTabs] = useState<Record<string, boolean>>(() => ({ [activeTab]: true }));
  useEffect(() => {
    setVisitedTabs((prev) => (prev[activeTab] ? prev : { ...prev, [activeTab]: true }));
  }, [activeTab]);

  // Measured, not guessed: the row goes icon-only when its labels overflow,
  // and back once the panel is as wide as the labels needed.
  const tabRowRef = useRef<HTMLDivElement>(null);
  const [compactTabs, setCompactTabs] = useState(false);
  const labelWidthRef = useRef(0);
  useLayoutEffect(() => {
    const el = tabRowRef.current;
    if (!el || mobile) {
      setCompactTabs(false);
      return;
    }
    const measure = () => {
      setCompactTabs((compact) => {
        if (!compact && el.scrollWidth > el.clientWidth + 1) {
          labelWidthRef.current = el.scrollWidth;
          return true;
        }
        if (compact && el.clientWidth >= labelWidthRef.current) return false;
        return compact;
      });
    };
    measure();
    const ro = new ResizeObserver(measure);
    ro.observe(el);
    return () => ro.disconnect();
  }, [mobile, tabs.length, unsaved.length > 0]);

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
              onChange={(e) => {
                const picked = e.target.value;
                useUI.setState((st) => (st.toolsScope ? { toolsScope: { ...st.toolsScope, workspaceId: picked } } : st));
                setManualOverride((prev) => ({ ...prev, [scopeKey]: e.target.value }));
                setProjectWorkspace(project.id, e.target.value);
              }}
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
        {mobile && onClose && (
          <button
            type="button"
            aria-label="우측 도구 닫기"
            onClick={onClose}
            className="h-7 w-7 inline-flex items-center justify-center rounded-md text-dim hover:text-text hover:bg-panel2 cursor-pointer shrink-0"
          >
            <X size={14} />
          </button>
        )}
      </div>

      {/* Tool tabs: three columns on mobile; one row on desktop that drops to
          icons (names stay as aria-label and tooltip) when the labels do not fit. */}
      <div
        ref={tabRowRef}
        role="tablist"
        aria-label="워크스페이스 도구"
        data-compact={compactTabs ? "true" : undefined}
        className={cn(
          "px-1.5 py-1 border-b border-border bg-panel2/40 gap-0.5 shrink-0",
          mobile ? "grid grid-cols-3" : "flex items-center min-w-0 overflow-hidden",
        )}
      >
        {tabs.map((tab) => {
          const dirtyFiles = tab.id === "files" && unsaved.length > 0;
          return (
            <button
              key={tab.id}
              type="button"
              role="tab"
              aria-label={tab.label}
              aria-describedby={dirtyFiles ? "files-tab-unsaved" : undefined}
              title={dirtyFiles ? unsavedTitle : compactTabs ? tab.label : undefined}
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
              {!compactTabs && <span>{tab.label}</span>}
              {dirtyFiles && (
                <span id="files-tab-unsaved" className="inline-flex items-center gap-0.5 text-warning">
                  <span aria-hidden className="h-1.5 w-1.5 rounded-full bg-warning" />
                  <span className="sr-only">저장 안 됨 ({unsaved.length})</span>
                </span>
              )}
            </button>
          );
        })}
      </div>

      {/* Inspector Panels (keep visited tabs mounted via hidden class so files/diffs/terminals survive tab switches) */}
      <div className="flex-1 min-h-0 relative">
        {!project || !workspace ? (
          <div className="p-4 text-[12.5px] text-faint">프로젝트를 등록하면 파일·Git·사용량·확장을 탐색할 수 있습니다.</div>
        ) : (
          <Suspense fallback={<div className="p-4 text-[12px] text-faint">도구 불러오는 중…</div>}>
            {visitedTabs.files && (
              <div className={activeTab === "files" ? "h-full" : "hidden"}>
                <FilesPanel key={workspace.id} workspaceId={workspace.id} mobile={mobile}
                  quoteSessionKey={focusedSession?.workspace === workspace.id ? focusedSession.key : undefined} />
              </div>
            )}
            {visitedTabs.git && (
              <div className={activeTab === "git" ? "h-full" : "hidden"}>
                <GitPanel key={workspace.id} workspaceId={workspace.id} mobile={mobile}
                  quoteSessionKey={focusedSession?.workspace === workspace.id ? focusedSession.key : undefined} />
              </div>
            )}
            {visitedTabs.github && (
              <div className={activeTab === "github" ? "h-full" : "hidden"}>
                <GitHubPanel workspaceId={workspace.id} projectId={project.id} mobile={mobile} />
              </div>
            )}
            {visitedTabs.usage && (
              <div className={activeTab === "usage" ? "h-full" : "hidden"}>
                <UsageLoadPanel projectId={project.id} />
              </div>
            )}
            {visitedTabs.extensions && (
              <div className={activeTab === "extensions" ? "h-full" : "hidden"}>
                <ExtensionsPanel
                  sessionKey={focusedSession?.key}
                  workspaceId={workspace.id}
                  providerId={focusedSession?.provider}
                />
              </div>
            )}
            {visitedTabs.terminal && (!terminalDockedBottom || mobile) && (
              <div className={activeTab === "terminal" ? "h-full" : "hidden"}>
                <TerminalPanel workspaceId={workspace.id}
                  quoteSessionKey={focusedSession?.workspace === workspace.id ? focusedSession.key : undefined} />
              </div>
            )}
          </Suspense>
        )}
      </div>
    </div>
  );
}
