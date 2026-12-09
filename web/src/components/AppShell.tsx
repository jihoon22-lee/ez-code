import { lazy, Suspense, useEffect, useMemo, useRef, useState } from "react";
import {
  Bell,
  Cpu,
  FolderKanban,
  GitCompareArrows,
  Menu,
  MessageSquare,
  PanelLeft,
  PanelRight,
  Plus,
  Search,
  Settings,
  Terminal,
  WifiOff,
  X,
} from "lucide-react";
import { Group, Panel, Separator } from "react-resizable-panels";
import { cn, isRunningStatus } from "../lib/utils";
import { connectEventStream, disconnectEventStream, useAppStore } from "../store/app-store";
import { applyDocumentPreferences, getFocusedSessionKey, useUI } from "../store/ui-store";
import { EzMark } from "../ui/brand";
import { Button, IconButton, Kbd } from "../ui/primitives";
import { ToastHost } from "../ui/toast-host";
import { DashboardView } from "./DashboardView";
import { DraftSessionPane } from "./DraftSessionPane";
import { LeftSidebar } from "./LeftSidebar";
import { PairingGate } from "./PairingGate";

const RightSidebar = lazy(() => import("./RightSidebar").then((m) => ({ default: m.RightSidebar })));
const SessionWorkspace = lazy(() => import("./SessionWorkspace").then((m) => ({ default: m.SessionWorkspace })));
const ProviderManagerView = lazy(() =>
  import("./modals/ProviderManagerView").then((m) => ({ default: m.ProviderManagerView })),
);
const TerminalPanel = lazy(() => import("./tools/TerminalPanel").then((m) => ({ default: m.TerminalPanel })));
const AddProjectModal = lazy(() => import("./modals/AddProjectModal").then((m) => ({ default: m.AddProjectModal })));
const AttentionModal = lazy(() => import("./modals/AttentionModal").then((m) => ({ default: m.AttentionModal })));
const CollaborateModal = lazy(() => import("./modals/CollaborateModal").then((m) => ({ default: m.CollaborateModal })));
const CommandPalette = lazy(() => import("./modals/CommandPalette").then((m) => ({ default: m.CommandPalette })));
const NewSessionModal = lazy(() => import("./modals/NewSessionModal").then((m) => ({ default: m.NewSessionModal })));
const ProjectSettingsModal = lazy(() =>
  import("./modals/ProjectSettingsModal").then((m) => ({ default: m.ProjectSettingsModal })),
);
const SettingsModal = lazy(() => import("./modals/SettingsModal").then((m) => ({ default: m.SettingsModal })));

function LazyFallback({ label = "불러오는 중…" }: { label?: string }) {
  return <div className="h-full w-full flex items-center justify-center text-[12px] text-faint">{label}</div>;
}

function useIsDesktop() {
  const [isDesktop, setIsDesktop] = useState(() =>
    typeof window !== "undefined" ? window.matchMedia("(min-width: 768px)").matches : true,
  );
  useEffect(() => {
    const mq = window.matchMedia("(min-width: 768px)");
    const onChange = (e: MediaQueryListEvent) => setIsDesktop(e.matches);
    setIsDesktop(mq.matches);
    mq.addEventListener("change", onChange);
    return () => mq.removeEventListener("change", onChange);
  }, []);
  return isDesktop;
}

export function AppShell() {
  const isDesktop = useIsDesktop();
  const authState = useAppStore((s) => s.authState);
  const bootstrapError = useAppStore((s) => s.bootstrapError);
  const connected = useAppStore((s) => s.connected);
  const projects = useAppStore((s) => s.projects);
  const sessions = useAppStore((s) => s.sessions);
  const attention = useAppStore((s) => s.attention);
  const bootstrap = useAppStore((s) => s.bootstrap);

  const theme = useUI((s) => s.theme);
  const reducedMotion = useUI((s) => s.reducedMotion);
  const desktopNotifications = useUI((s) => s.desktopNotifications);
  const mainView = useUI((s) => s.mainView);
  const leftSidebarOpen = useUI((s) => s.leftSidebarOpen);
  const rightSidebarOpen = useUI((s) => s.rightSidebarOpen);
  const mobileNavOpen = useUI((s) => s.mobileNavOpen);
  const mobileToolsOpen = useUI((s) => s.mobileToolsOpen);
  const rightTab = useUI((s) => s.rightTab);
  const terminalDockedBottom = useUI((s) => s.terminalDockedBottom);
  const activeSessionLeft = useUI((s) => s.activeSessionLeft);
  const activeSessionRight = useUI((s) => s.activeSessionRight);
  const splitMode = useUI((s) => s.splitMode);
  const focusedKey = useUI(getFocusedSessionKey);

  const toggleLeftSidebar = useUI((s) => s.toggleLeftSidebar);
  const toggleRightSidebar = useUI((s) => s.toggleRightSidebar);
  const toggleSplitMode = useUI((s) => s.toggleSplitMode);
  const toggleTerminalDockedBottom = useUI((s) => s.toggleTerminalDockedBottom);
  const setMobileNavOpen = useUI((s) => s.setMobileNavOpen);
  const setMobileToolsOpen = useUI((s) => s.setMobileToolsOpen);
  const openMobileTool = useUI((s) => s.openMobileTool);
  const openOverview = useUI((s) => s.openOverview);
  const openDraftSession = useUI((s) => s.openDraftSession);
  const openSession = useUI((s) => s.openSession);
  const setCommandPaletteOpen = useUI((s) => s.setCommandPaletteOpen);
  const setSettingsOpen = useUI((s) => s.setSettingsOpen);
  const setAttentionOpen = useUI((s) => s.setAttentionOpen);
  const commandPaletteOpen = useUI((s) => s.commandPaletteOpen);
  const settingsOpen = useUI((s) => s.settingsOpen);
  const attentionOpen = useUI((s) => s.attentionOpen);
  const newSessionProjectId = useUI((s) => s.newSessionProjectId);
  const addProjectOpen = useUI((s) => s.addProjectOpen);
  const projectSettingsId = useUI((s) => s.projectSettingsId);
  const collaborateSessionKey = useUI((s) => s.collaborateSessionKey);

  // Apply theme & CPU saver motion preferences immediately
  useEffect(() => {
    applyDocumentPreferences(theme, reducedMotion);
    if (theme !== "system") return;
    const mq = window.matchMedia?.("(prefers-color-scheme: light)");
    const listener = () => applyDocumentPreferences("system", reducedMotion);
    mq?.addEventListener?.("change", listener);
    return () => mq?.removeEventListener?.("change", listener);
  }, [theme, reducedMotion]);

  // Initial auth & state bootstrap
  useEffect(() => {
    void bootstrap();
  }, [bootstrap]);

  // Document <title> badge for pending attention items
  useEffect(() => {
    document.title = attention.length > 0 ? `(${attention.length}) ez-code` : "ez-code";
  }, [attention.length]);

  // Desktop Notification API for completed runs & incoming attention when tab is hidden
  const prevAttentionIdsRef = useRef<Set<string> | null>(null);
  const prevRunningKeysRef = useRef<Set<string> | null>(null);

  useEffect(() => {
    const nextIds = new Set(attention.map((a) => a.id));
    if (prevAttentionIdsRef.current && desktopNotifications && document.hidden && typeof Notification !== "undefined" && Notification.permission === "granted") {
      for (const item of attention) {
        if (!prevAttentionIdsRef.current.has(item.id)) {
          new Notification("ez-code 응답 필요", {
            body: item.title || (item.kind === "permission" ? "권한 승인 요청이 도착했습니다." : "에이전트 질문이 도착했습니다."),
            tag: `ez-att-${item.id}`,
          });
        }
      }
    }
    prevAttentionIdsRef.current = nextIds;
  }, [attention, desktopNotifications]);

  useEffect(() => {
    const runningNow = new Set(sessions.filter((s) => isRunningStatus(s.status)).map((s) => s.key));
    if (prevRunningKeysRef.current && desktopNotifications && document.hidden && typeof Notification !== "undefined" && Notification.permission === "granted") {
      for (const key of prevRunningKeysRef.current) {
        if (!runningNow.has(key)) {
          const done = sessions.find((s) => s.key === key);
          if (done) {
            new Notification("ez-code 작업 완료", {
              body: `"${done.title || done.key}" 세션의 실행이 완료되었습니다.`,
              tag: `ez-done-${key}`,
            });
          }
        }
      }
    }
    prevRunningKeysRef.current = runningNow;
  }, [sessions, desktopNotifications]);

  // Fallback to Overview if persisted session no longer exists after auth/snapshot loads
  useEffect(() => {
    if (authState !== "authenticated" || mainView !== "session") return;
    if (sessions.length === 0) {
      openOverview();
      return;
    }
    const leftExists = sessions.some((s) => s.key === activeSessionLeft);
    const rightExists = splitMode && sessions.some((s) => s.key === activeSessionRight);
    if (!leftExists && !rightExists) {
      openOverview();
    }
  }, [authState, mainView, sessions, activeSessionLeft, activeSessionRight, splitMode, openOverview]);

  // Maintain single multiplexed SSE stream scoped to visible session(s)
  useEffect(() => {
    if (authState !== "authenticated") {
      disconnectEventStream();
      return;
    }
    const visible = mainView === "session"
      ? [activeSessionLeft, ...(splitMode ? [activeSessionRight] : [])].filter(Boolean)
      : [];
    connectEventStream(visible);
  }, [authState, mainView, activeSessionLeft, activeSessionRight, splitMode]);

  // Terminal-aware global keyboard shortcuts (Cmd/Ctrl + K, B, J, \, `)
  // Never hijack Ctrl+B (tmux), Ctrl+K, Ctrl+J, Ctrl+\ when typing inside xterm!
  useEffect(() => {
    const onKeyDown = (e: KeyboardEvent) => {
      if (!(e.metaKey || e.ctrlKey)) return;
      const key = e.key.toLowerCase();
      if (key === "`") {
        e.preventDefault();
        toggleTerminalDockedBottom();
        return;
      }
      const active = document.activeElement as HTMLElement | null;
      const inTerminal = Boolean(active?.closest(".xterm"));
      if (inTerminal && !e.metaKey) return;
      if (key === "k") {
        e.preventDefault();
        setCommandPaletteOpen(true);
      } else if (key === "b") {
        e.preventDefault();
        toggleLeftSidebar();
      } else if (key === "j") {
        e.preventDefault();
        toggleRightSidebar();
      } else if (key === "\\") {
        e.preventDefault();
        toggleSplitMode();
      }
    };
    window.addEventListener("keydown", onKeyDown);
    return () => window.removeEventListener("keydown", onKeyDown);
  }, [setCommandPaletteOpen, toggleLeftSidebar, toggleRightSidebar, toggleSplitMode, toggleTerminalDockedBottom]);

  // Sync focused workspace for bottom-docked terminal
  const focusedWorkspaceId = useMemo(() => {
    const sess = sessions.find((s) => s.key === focusedKey);
    if (sess) return sess.workspace;
    return projects[0]?.workspaces[0]?.id ?? "";
  }, [sessions, focusedKey, projects]);

  // Preserve mobile RightSidebar state once opened instead of unmounting terminals/files on close
  const [mobileToolsVisited, setMobileToolsVisited] = useState(false);
  useEffect(() => {
    if (mobileToolsOpen) setMobileToolsVisited(true);
  }, [mobileToolsOpen]);

  const showRightSidebarAvailable = mainView !== "providers" && projects.length > 0;
  const showDesktopRightSidebar = rightSidebarOpen && showRightSidebarAvailable;

  if (authState === "checking") {
    return (
      <div className="h-dvh flex flex-col items-center justify-center gap-3 bg-bg text-dim text-[13px] px-4 text-center">
        {bootstrapError ? (
          <>
            <p className="text-danger">{bootstrapError}</p>
            <Button size="sm" variant="primary" onClick={() => void bootstrap()}>
              다시 연결
            </Button>
          </>
        ) : (
          <span>연결 확인 중…</span>
        )}
      </div>
    );
  }

  if (authState === "unauthenticated") {
    return <PairingGate />;
  }

  const centerContent =
    mainView === "providers" ? (
      <Suspense fallback={<LazyFallback />}>
        <ProviderManagerView />
      </Suspense>
    ) : mainView === "draft" ? (
      <DraftSessionPane />
    ) : mainView === "session" ? (
      <Suspense fallback={<LazyFallback />}>
        <SessionWorkspace />
      </Suspense>
    ) : (
      <DashboardView />
    );

  return (
    <div className="flex flex-col h-dvh w-screen overflow-hidden bg-bg text-text">
      {/* Slim Paseo Top Header (40px) */}
      <header className="h-10 px-2.5 border-b border-border bg-panel flex items-center justify-between gap-2 shrink-0">
        <div className="flex items-center gap-1.5 min-w-0">
          {!isDesktop ? (
            <IconButton
              aria-label="세션 목록 열기"
              className="touch-target"
              onClick={() => setMobileNavOpen(true)}
            >
              <Menu size={16} />
            </IconButton>
          ) : (
            <IconButton
              aria-label="좌측 사이드바 전환"
              title="좌측 사이드바 (⌘B)"
              active={leftSidebarOpen}
              onClick={toggleLeftSidebar}
            >
              <PanelLeft size={15} />
            </IconButton>
          )}

          {/* Brand -> 1-click Home / Overview */}
          <button
            type="button"
            onClick={openOverview}
            className="inline-flex items-center gap-2 px-1.5 h-7.5 rounded-md hover:bg-panel2 transition-colors cursor-pointer shrink-0"
          >
            <EzMark size={20} />
            <span className="font-mono font-bold text-[13.5px] tracking-tight text-text">ez-code</span>
          </button>

          {/* Subtle Daemon live indicator dot */}
          <span
            title={connected ? "Daemon 실시간 연결됨" : "Daemon 재연결 중"}
            className="inline-flex items-center gap-1.5 px-1.5 h-6 rounded-full text-[11px] text-faint"
          >
            <span
              className={cn(
                "h-1.5 w-1.5 rounded-full",
                connected ? "bg-success" : "bg-danger ez-living-dot",
              )}
            />
            <span className="hidden sm:inline">{connected ? "연결됨" : "재연결 중"}</span>
          </span>

          {reducedMotion && (
            <span
              title="CPU 절약 모드 활성화됨 (애니메이션·블러 꺼짐)"
              className="hidden lg:inline-flex items-center gap-1 px-2 h-6 rounded-full bg-panel2 border border-border text-[11px] text-accent"
            >
              <Cpu size={11} /> CPU 절약
            </span>
          )}
        </div>

        {/* Center Quick Command Palette Trigger */}
        <button
          type="button"
          onClick={() => setCommandPaletteOpen(true)}
          className="hidden md:flex items-center gap-2 h-7 w-64 lg:w-80 px-2.5 rounded-md bg-bg border border-border hover:border-border2 text-[12px] text-faint cursor-pointer transition-colors"
        >
          <Search size={12} />
          <span className="flex-1 text-left truncate">세션·프로젝트·파일·명령 검색…</span>
          <Kbd>⌘K</Kbd>
        </button>

        {/* Right Controls */}
        <div className="flex items-center gap-1 shrink-0">
          {!isDesktop && (
            <IconButton
              aria-label="검색"
              className="touch-target"
              onClick={() => setCommandPaletteOpen(true)}
            >
              <Search size={15} />
            </IconButton>
          )}

          <Button
            size="xs"
            variant="primary"
            className="h-7 px-2.5"
            onClick={() => openDraftSession()}
            aria-label="새 세션"
          >
            <Plus size={13} />
            <span className="hidden sm:inline">새 세션</span>
          </Button>

          <button
            type="button"
            onClick={() => setAttentionOpen(true)}
            aria-label={`요청함 (${attention.length}건)`}
            className={cn(
              "inline-flex items-center gap-1.5 h-7 px-2 rounded-md border text-[12px] font-medium cursor-pointer transition-colors",
              attention.length > 0
                ? "bg-status-input/18 border-status-input/45 text-status-input"
                : "bg-transparent border-transparent text-dim hover:text-text hover:bg-panel2",
            )}
          >
            <Bell size={14} />
            <span className="hidden sm:inline">요청함</span>
            {attention.length > 0 && <span className="font-mono text-[11px] tabular-nums">{attention.length}</span>}
          </button>

          {isDesktop && showRightSidebarAvailable && (
            <IconButton
              aria-label="우측 컨텍스트 사이드바 전환"
              title="우측 도구 드로어 (⌘J)"
              active={rightSidebarOpen}
              onClick={toggleRightSidebar}
            >
              <PanelRight size={15} />
            </IconButton>
          )}

          <IconButton
            aria-label="설정"
            title="설정"
            className="touch-target"
            onClick={() => setSettingsOpen(true)}
          >
            <Settings size={15} />
          </IconButton>
        </div>
      </header>

      {/* Mobile & Desktop Offline / Reconnecting Banner */}
      {!connected && (
        <div
          role="status"
          className="px-3 py-1.5 bg-danger/12 border-b border-danger/30 text-[12px] text-danger flex items-center justify-center gap-2 shrink-0"
        >
          <WifiOff size={13} className="shrink-0" />
          <span>Daemon 연결이 끊겨 재연결을 시도하고 있습니다…</span>
        </div>
      )}

      {/* Main Workspace: mount EITHER Desktop 3-Pane OR Mobile layout (never duplicate!) */}
      {isDesktop ? (
        <div className="flex-1 min-h-0 flex">
          <Group orientation="horizontal" className="h-full w-full">
            {leftSidebarOpen && (
              <>
                <Panel id="left-sidebar" defaultSize="20%" minSize="15%" maxSize="32%" className="min-w-0 h-full">
                  <LeftSidebar />
                </Panel>
                <Separator className="w-1 bg-border hover:bg-accent/60 transition-colors cursor-col-resize" />
              </>
            )}

            {/* Center Pane (+ optional Bottom Docked Terminal) */}
            <Panel id="center-main" minSize="32%" className="min-w-0 h-full">
              {terminalDockedBottom ? (
                <Group orientation="vertical" className="h-full">
                  <Panel id="center-top" defaultSize="66%" minSize="35%" className="min-h-0">
                    {centerContent}
                  </Panel>
                  <Separator className="h-1 bg-border hover:bg-accent/60 transition-colors cursor-row-resize" />
                  <Panel id="bottom-terminal" defaultSize="34%" minSize="18%" className="min-h-0">
                    <Suspense fallback={<LazyFallback label="터미널 불러오는 중…" />}>
                      <TerminalPanel workspaceId={focusedWorkspaceId} dockedBottom />
                    </Suspense>
                  </Panel>
                </Group>
              ) : (
                centerContent
              )}
            </Panel>

            {showDesktopRightSidebar && (
              <>
                <Separator className="w-1 bg-border hover:bg-accent/60 transition-colors cursor-col-resize" />
                <Panel id="right-sidebar" defaultSize="28%" minSize="20%" maxSize="45%" className="min-w-0 h-full">
                  <Suspense fallback={<LazyFallback />}>
                    <RightSidebar />
                  </Suspense>
                </Panel>
              </>
            )}
          </Group>
        </div>
      ) : (
        <>
          {/* Mobile Main Area (never hidden with display:none — slide-over drawers overlay cleanly!) */}
          <div className="flex-1 min-h-0 relative">
            {centerContent}
          </div>

          {/* Mobile Thumb-Friendly Bottom Navigation Bar */}
          <nav
            aria-label="모바일 하단 탐색"
            className="h-13 px-1 border-t border-border bg-panel flex items-center justify-around shrink-0 pb-[env(safe-area-inset-bottom)]"
          >
            <MobileNavTab
              icon={<FolderKanban size={18} />}
              label="세션"
              active={mobileNavOpen || (!mobileToolsOpen && (mainView === "overview" || mainView === "collection"))}
              onClick={() => {
                setMobileToolsOpen(false);
                setMobileNavOpen(true);
              }}
            />
            <MobileNavTab
              icon={<MessageSquare size={18} />}
              label="대화"
              active={!mobileNavOpen && !mobileToolsOpen && (mainView === "session" || mainView === "draft")}
              onClick={() => {
                setMobileNavOpen(false);
                setMobileToolsOpen(false);
                if (activeSessionLeft) {
                  openSession(activeSessionLeft);
                } else {
                  openDraftSession();
                }
              }}
            />
            <MobileNavTab
              icon={<GitCompareArrows size={18} />}
              label="변경"
              active={mobileToolsOpen && rightTab === "git"}
              disabled={projects.length === 0}
              onClick={() => openMobileTool("git")}
            />
            <MobileNavTab
              icon={<Terminal size={18} />}
              label="터미널"
              active={mobileToolsOpen && rightTab === "terminal"}
              disabled={projects.length === 0}
              onClick={() => openMobileTool("terminal")}
            />
            <MobileNavTab
              icon={<Bell size={18} />}
              label="요청함"
              badge={attention.length}
              active={attentionOpen}
              onClick={() => {
                setMobileNavOpen(false);
                setMobileToolsOpen(false);
                setAttentionOpen(true);
              }}
            />
          </nav>

          {/* Mobile Left Slide-Over Drawer */}
          {mobileNavOpen && (
            <div className="fixed inset-0 z-40 flex">
              <div className="fixed inset-0 bg-scrim" onClick={() => setMobileNavOpen(false)} />
              <div className="relative z-10 w-[84vw] max-w-[320px] h-full bg-panel border-r border-border2 shadow-2xl flex flex-col">
                <div className="h-10 px-3 border-b border-border flex items-center justify-between shrink-0">
                  <span className="font-mono font-bold text-[13.5px] text-text">프로젝트 · 세션</span>
                  <IconButton aria-label="사이드바 닫기" onClick={() => setMobileNavOpen(false)}>
                    <X size={16} />
                  </IconButton>
                </div>
                <div className="flex-1 min-h-0">
                  <LeftSidebar mobile />
                </div>
              </div>
            </div>
          )}

          {/* Mobile Full-Screen Context Tools Sheet (kept mounted via CSS hidden once visited so scroll/terminal state persists!) */}
          {mobileToolsVisited && (
            <div className={cn("fixed inset-0 z-40 bg-panel flex flex-col", !mobileToolsOpen && "hidden")}>
              <Suspense fallback={<LazyFallback />}>
                <RightSidebar mobile onClose={() => setMobileToolsOpen(false)} />
              </Suspense>
            </div>
          )}
        </>
      )}

      {/* Lazy-loaded Modals (mounted only when open) & Toasts */}
      <Suspense fallback={null}>
        {commandPaletteOpen && <CommandPalette />}
        {settingsOpen && <SettingsModal />}
        {attentionOpen && <AttentionModal />}
        {newSessionProjectId !== null && <NewSessionModal />}
        {addProjectOpen && <AddProjectModal />}
        {projectSettingsId !== null && <ProjectSettingsModal />}
        {collaborateSessionKey !== null && <CollaborateModal />}
      </Suspense>
      <ToastHost />
    </div>
  );
}

function MobileNavTab({
  icon,
  label,
  active,
  badge,
  disabled,
  onClick,
}: {
  icon: React.ReactNode;
  label: string;
  active?: boolean;
  badge?: number;
  disabled?: boolean;
  onClick: () => void;
}) {
  return (
    <button
      type="button"
      disabled={disabled}
      onClick={onClick}
      className={cn(
        "relative flex flex-col items-center justify-center gap-0.5 flex-1 h-11 rounded-lg transition-colors cursor-pointer disabled:opacity-35 disabled:cursor-not-allowed",
        active ? "text-accent" : "text-dim hover:text-text",
      )}
    >
      <span className="relative">
        {icon}
        {badge !== undefined && badge > 0 && (
          <span className="absolute -top-1.5 -right-2.5 min-w-[16px] h-4 px-1 rounded-full bg-status-input text-accent-fg text-[10px] font-mono tabular-nums font-bold inline-flex items-center justify-center">
            {badge}
          </span>
        )}
      </span>
      <span className="text-[10.5px] font-medium leading-none">{label}</span>
    </button>
  );
}
