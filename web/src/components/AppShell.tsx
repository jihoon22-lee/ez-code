import { lazy, Suspense, useEffect, useMemo, useRef, useState } from "react";
import {
  Bell,
  Cpu,
  FolderKanban,
  GitCompareArrows,
  MessageSquare,
  PanelLeft,
  PanelRight,
  Plus,
  Search,
  Settings,
  Terminal,
  X,
} from "lucide-react";
import { Group, Panel, Separator } from "react-resizable-panels";
import { cn } from "../lib/utils";
import { connectEventStream, disconnectEventStream, useAppStore } from "../store/app-store";
import { conversationsShown } from "../store/progress-seen";
import { useReplyCount } from "../store/session-lists";
import { shownKey, visibleKeys } from "../lib/pane-layout";
import { listenForLinks } from "../lib/session-link";
import { showRoute } from "../store/navigation";
import { titleWaiting } from "../store/page-title";
import { startHere } from "../store/start-from";
import { applyDocumentPreferences, getFocusedSessionKey, useUI } from "../store/ui-store";
import { EzMark } from "../ui/brand";
import { Button, CountBadge, IconButton, Kbd } from "../ui/primitives";
import { ToastHost } from "../ui/toast-host";
import { CopyDialogs } from "./CopyDialogs";
import { CompactionConfirm } from "./SessionActivity";
import { ErrorBoundary } from "./ErrorBoundary";
import { useToolsWorkspace } from "../store/use-tools-workspace";
import { useChangeCount } from "../store/workspace-git";
import { useIsDesktop } from "../ui/use-is-desktop";
import { useCover } from "../ui/covers";
import { closesOverlay, keepTabInside, useOverlayFocus } from "../ui/overlay";
import { DashboardView } from "./DashboardView";
import { DraftSessionPane } from "./DraftSessionPane";
import { LeftSidebar } from "./LeftSidebar";
import { PairingGate } from "./PairingGate";
import { UpdateBanner } from "./settings/UpdateBanner";
import { StreamBanner, StreamIndicator } from "./StreamStatus";
import { PANE_TERMS } from "../lib/pane-terms";
import { shortcutLabel } from "../lib/shortcuts";
import { useT } from "../lib/use-t";
import { TabNotifications } from "./TabNotifications";

const RightSidebar = lazy(() => import("./RightSidebar").then((m) => ({ default: m.RightSidebar })));
type WorkspaceModule = typeof import("./SessionWorkspace");
let workspace: WorkspaceModule | undefined;
export async function loadSessionWorkspace() {
  workspace ??= await import("./SessionWorkspace");
  return workspace;
}

// A restored conversation is the first screen. Rendering the Suspense
// fallback here delayed its first history request even with a cached chunk.
// Mount as soon as the local module is ready, independently of other panels.
function SessionView() {
  const [loaded, setLoaded] = useState<{ module?: WorkspaceModule; error?: unknown }>(() => ({ module: workspace }));
  useEffect(() => {
    if (loaded.module) return;
    let active = true;
    void loadSessionWorkspace().then(
      (module) => { if (active) setLoaded({ module }); },
      (error) => { if (active) setLoaded({ error }); },
    );
    return () => { active = false; };
  }, [loaded.module]);
  if ("error" in loaded) throw loaded.error;
  if (!loaded.module) return <LazyFallback />;
  const { SessionWorkspace } = loaded.module;
  return <SessionWorkspace />;
}
const ProviderManagerView = lazy(() =>
  import("./modals/ProviderManagerView").then((m) => ({ default: m.ProviderManagerView })),
);
const UsageView = lazy(() => import("./usage/UsageView").then((m) => ({ default: m.UsageView })));
const DiagnosticsView = lazy(() => import("./diagnostics/DiagnosticsView").then((m) => ({ default: m.DiagnosticsView })));
const SchedulesView = lazy(() => import("./schedules/SchedulesView").then((m) => ({ default: m.SchedulesView })));
const WorkView = lazy(() => import("./work/WorkView").then((m) => ({ default: m.WorkView })));
const TerminalPanel = lazy(() => import("./tools/TerminalPanel").then((m) => ({ default: m.TerminalPanel })));
const AddProjectModal = lazy(() => import("./modals/AddProjectModal").then((m) => ({ default: m.AddProjectModal })));
const AttentionModal = lazy(() => import("./modals/AttentionModal").then((m) => ({ default: m.AttentionModal })));
const CollaborateModal = lazy(() => import("./modals/CollaborateModal").then((m) => ({ default: m.CollaborateModal })));
const CommandPalette = lazy(() => import("./modals/CommandPalette").then((m) => ({ default: m.CommandPalette })));
const AppSettings = lazy(() => import("./settings/AppSettings").then((m) => ({ default: m.AppSettings })));
const ProjectSettings = lazy(() => import("./settings/ProjectSettings").then((m) => ({ default: m.ProjectSettings })));
const PresetsDialog = lazy(() => import("./presets/PresetsDialog").then((m) => ({ default: m.PresetsDialog })));
const SnippetManagerModal = lazy(() =>
  import("./modals/SnippetManagerModal").then((m) => ({ default: m.SnippetManagerModal })),
);
const ShortcutsModal = lazy(() =>
  import("./modals/ShortcutsModal").then((m) => ({ default: m.ShortcutsModal })),
);
const SessionDialogs = lazy(() => import("./SessionDialogs").then((m) => ({ default: m.SessionDialogs })));
const ProjectAutoDialog = lazy(() => import("./ProjectAuto").then((m) => ({ default: m.ProjectAutoDialog })));
const ProjectHooksDialog = lazy(() => import("./ProjectHooks").then((m) => ({ default: m.ProjectHooksDialog })));
const FlowDialogs = lazy(() => import("./flow/FlowDialogs").then((m) => ({ default: m.FlowDialogs })));
const WorkDialogs = lazy(() => import("./work/WorkDialogs").then((m) => ({ default: m.WorkDialogs })));

function LazyFallback({ label = "불러오는 중…" }: { label?: string }) {
  return <div className="h-full w-full flex items-center justify-center text-12 text-faint">{label}</div>;
}

export function AppShell() {
  const isDesktop = useIsDesktop();
  const authState = useAppStore((s) => s.authState);
  const bootstrapError = useAppStore((s) => s.bootstrapError);
  const projects = useAppStore((s) => s.projects);
  const listed = useAppStore((s) => s.listed);
  const registered = useAppStore((s) => s.providers.map((p) => p.id).join("\n"));
  const waiting = useReplyCount();
  const bootstrap = useAppStore((s) => s.bootstrap);

  const theme = useUI((s) => s.theme);
  const locale = useUI((s) => s.locale);
  const reducedMotion = useUI((s) => s.reducedMotion);
  const { t } = useT();
  const mainView = useUI((s) => s.mainView);
  const collection = useUI((s) => s.collection);
  const leftSidebarOpen = useUI((s) => s.leftSidebarOpen);
  const rightSidebarOpen = useUI((s) => s.rightSidebarOpen);
  const mobileNavOpen = useUI((s) => s.mobileNavOpen);
  const mobileToolsOpen = useUI((s) => s.mobileToolsOpen);
  const rightTab = useUI((s) => s.rightTab);
  const terminalDockedBottom = useUI((s) => s.terminalDockedBottom);
  const layout = useUI((s) => s.layout);
  const focusedKey = useUI(getFocusedSessionKey);

  const toggleLeftSidebar = useUI((s) => s.toggleLeftSidebar);
  const toggleRightSidebar = useUI((s) => s.toggleRightSidebar);
  const toggleSplitMode = useUI((s) => s.toggleSplitMode);
  const toggleTerminalDockedBottom = useUI((s) => s.toggleTerminalDockedBottom);
  const setMobileNavOpen = useUI((s) => s.setMobileNavOpen);
  const setMobileToolsOpen = useUI((s) => s.setMobileToolsOpen);
  const openMobileTool = useUI((s) => s.openMobileTool);
  const openOverview = useUI((s) => s.openOverview);
  const showConversation = useUI((s) => s.showConversation);
  const pruneSessions = useUI((s) => s.pruneSessions);
  const setCommandPaletteOpen = useUI((s) => s.setCommandPaletteOpen);
  const setAttentionOpen = useUI((s) => s.setAttentionOpen);
  const setAddProjectOpen = useUI((s) => s.setAddProjectOpen);
  const setCollaborateSessionKey = useUI((s) => s.setCollaborateSessionKey);
  const setPresetsDialog = useUI((s) => s.setPresetsDialog);
  const presetsDialogOpen = useUI((s) => s.presetsDialog !== null);
  const setSnippetsOpen = useUI((s) => s.setSnippetsOpen);
  const snippetsOpen = useUI((s) => s.snippetsOpen);
  const setShortcutsOpen = useUI((s) => s.setShortcutsOpen);
  const shortcutsOpen = useUI((s) => s.shortcutsOpen);
  const setWorkDialog = useUI((s) => s.setWorkDialog);
  const setFlowDialog = useUI((s) => s.setFlowDialog);
  const commandPaletteOpen = useUI((s) => s.commandPaletteOpen);
  const attentionOpen = useUI((s) => s.attentionOpen);
  const addProjectOpen = useUI((s) => s.addProjectOpen);
  const askingAuto = useUI((s) => s.autoProjectId !== null);
  const askingHooks = useUI((s) => s.hooksQuestion !== null);
  const sessionDialog = useUI((s) => s.sessionDialog);
  const collaborateSessionKey = useUI((s) => s.collaborateSessionKey);
  const workDialogOpen = useUI((s) => s.workDialog !== null);
  const flowDialogOpen = useUI((s) => s.flowDialog !== null);

  // Apply theme, language & CPU saver motion preferences immediately
  useEffect(() => {
    applyDocumentPreferences(theme, reducedMotion, locale);
    if (theme !== "system") return;
    const mq = window.matchMedia?.("(prefers-color-scheme: light)");
    const listener = () => applyDocumentPreferences("system", reducedMotion, locale);
    mq?.addEventListener?.("change", listener);
    return () => mq?.removeEventListener?.("change", listener);
  }, [theme, reducedMotion, locale]);

  // The title of the page has the number too. Again with t: a language arrives after the first screen.
  useEffect(() => titleWaiting(waiting, locale), [waiting, locale, t]);

  // Drop tabs, sub-agent views, pins and expansion of sessions that are gone,
  // and fold tabs of sessions that turned out to be sub-agents into their root.
  // Only an authenticated snapshot is authoritative.
  useEffect(() => {
    if (authState !== "authenticated") return;
    // An empty list is not a reason to leave the session view: it can be a
    // snapshot taken while the providers were still listing. pruneSessions
    // decides from the tabs, and drops them only when their sessions are gone.
    pruneSessions(listed.map((s) => s.key));
  }, [authState, listed, registered, pruneSessions]);

  // A tab whose session is not listed is held while its provider may still be
  // listing, and let go after a grace period. Nothing else runs the check
  // again when the list stays as it is, so it is repeated while such a tab is open.
  const hasUnlistedTab = useMemo(() => {
    const known = new Set(listed.map((s) => s.key));
    return [...layout.left.tabs, ...(layout.right?.tabs ?? [])].some((key) => !known.has(key));
  }, [listed, layout]);
  useEffect(() => {
    if (authState !== "authenticated" || !hasUnlistedTab) return;
    const timer = window.setInterval(() => {
      pruneSessions(useAppStore.getState().listed.map((s) => s.key));
    }, 5000);
    return () => window.clearInterval(timer);
  }, [authState, hasUnlistedTab, pruneSessions]);

  // A push notification clicked while this page is open: sw.js posts where it leads.
  useEffect(() => {
    if (authState !== "authenticated" || typeof navigator === "undefined") return;
    // A page that was asleep may not have its session in the list yet.
    return listenForLinks(navigator.serviceWorker, (route) => (route.view === "session" ? useUI.getState().openSession(route.session) : showRoute(route)));
  }, [authState]);

  // One multiplexed SSE stream scoped to the conversations on screen: the shown
  // session (root or selected sub-agent) of each visible pane.
  const streamKeys = useMemo(() => {
    if (mainView !== "session") return "";
    const keys = isDesktop ? visibleKeys(layout) : [shownKey(layout, layout.right ? layout.focused : "left")];
    return keys.filter(Boolean).join("\n");
  }, [mainView, layout, isDesktop]);
  useEffect(() => {
    if (authState !== "authenticated") {
      disconnectEventStream();
      return;
    }
    connectEventStream(streamKeys ? streamKeys.split("\n") : []);
  }, [authState, streamKeys]);
  // The end of work the user watches is no news. On a phone the drawer and the
  // tools cover the conversation.
  const covered = !isDesktop && (mobileNavOpen || mobileToolsOpen);
  useEffect(() => conversationsShown(covered || !streamKeys ? [] : streamKeys.split("\n")), [covered, streamKeys]);

  // Terminal-aware global keyboard shortcuts (Cmd/Ctrl + K, B, J, \, `, and ? cheat sheet)
  // Never hijack Ctrl+B (tmux), Ctrl+K, Ctrl+J, Ctrl+\ when typing inside xterm!
  useEffect(() => {
    const onKeyDown = (e: KeyboardEvent) => {
      const active = document.activeElement as HTMLElement | null;
      const inTerminal = Boolean(active?.closest(".xterm"));
      if (
        e.key === "?" &&
        !e.metaKey &&
        !e.ctrlKey &&
        !e.altKey &&
        !inTerminal &&
        !(
          active &&
          (active.tagName === "INPUT" ||
            active.tagName === "TEXTAREA" ||
            active.tagName === "SELECT" ||
            active.isContentEditable)
        )
      ) {
        e.preventDefault();
        setShortcutsOpen(!useUI.getState().shortcutsOpen);
        return;
      }
      if (!(e.metaKey || e.ctrlKey)) return;
      const key = e.key.toLowerCase();
      if (key === "`") {
        e.preventDefault();
        toggleTerminalDockedBottom();
        return;
      }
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
        // Mobile never shows two panes, so it does not split.
        if (!isDesktop) return;
        e.preventDefault();
        toggleSplitMode();
      }
    };
    window.addEventListener("keydown", onKeyDown);
    return () => window.removeEventListener("keydown", onKeyDown);
  }, [isDesktop, setCommandPaletteOpen, setShortcutsOpen, toggleLeftSidebar, toggleRightSidebar, toggleSplitMode, toggleTerminalDockedBottom]);

  // The bottom-docked terminal works in the workspace the tools sidebar shows.
  const rawToolsScope = useUI((s) => s.toolsScope);
  const clearToolsScope = useUI((s) => s.clearToolsScope);
  // The scope belongs to the session that was focused when a menu set it, and to
  // a workspace that must still exist. Anything else drops it for good, so it
  // cannot come back when that session is focused again.
  const scopeValid =
    rawToolsScope !== null &&
    rawToolsScope.forKey === focusedKey &&
    projects.some((p) => p.id === rawToolsScope.projectId && p.workspaces.some((w) => w.id === rawToolsScope.workspaceId));
  useEffect(() => {
    if (rawToolsScope && !scopeValid) clearToolsScope();
  }, [rawToolsScope, scopeValid, clearToolsScope]);
  const { project: toolsProject, workspace: toolsWorkspace } = useToolsWorkspace();
  const focusedWorkspaceId = toolsWorkspace?.id ?? "";
  const toolsProjectId = toolsProject?.id ?? "";
  const toolsWere = useUI((s) => s.toolsWere);
  useEffect(() => {
    if (toolsProjectId && focusedWorkspaceId) toolsWere(toolsProjectId, focusedWorkspaceId);
  }, [toolsProjectId, focusedWorkspaceId, toolsWere]);
  const quoteSessionKey = useAppStore((s) => (s.sessionsByKey[focusedKey]?.workspace === focusedWorkspaceId ? focusedKey : undefined));

  // Preserve mobile RightSidebar state once opened instead of unmounting terminals/files on close
  const [mobileToolsVisited, setMobileToolsVisited] = useState(false);
  useEffect(() => {
    if (mobileToolsOpen) setMobileToolsVisited(true);
  }, [mobileToolsOpen]);

  // The phone's drawer and tools sheet are dialogs: focus goes in when one
  // opens and back to the control that opened it when it closes. Going back
  // closes them before it leaves the screen.
  const drawerRef = useRef<HTMLDivElement>(null);
  const sheetRef = useRef<HTMLDivElement>(null);
  useOverlayFocus(!isDesktop && mobileNavOpen, drawerRef);
  useOverlayFocus(!isDesktop && mobileToolsOpen, sheetRef);
  useCover(!isDesktop && mobileNavOpen, () => setMobileNavOpen(false));
  useCover(!isDesktop && mobileToolsOpen, () => setMobileToolsOpen(false));

  // These two are about the app itself, not about a Project.
  const showRightSidebarAvailable = mainView !== "providers" && mainView !== "settings" && projects.length > 0;
  const showDesktopRightSidebar = rightSidebarOpen && showRightSidebarAvailable;

  if (authState === "checking") {
    return (
      <div className="h-dvh flex flex-col items-center justify-center gap-3 bg-bg text-dim text-13 px-4 text-center">
        {bootstrapError ? (
          <>
            <p className="text-danger">{bootstrapError}</p>
            <Button variant="primary" onClick={() => void bootstrap()}>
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

  // Each view has its own boundary, keyed by the view, so a crash stays in
  // the centre pane (the header and the sidebar keep working) and does not
  // follow the user to the next view.
  const centerContent =
    mainView === "providers" ? (
      <ErrorBoundary key="providers" scope="Provider 관리 화면" compact>
        <Suspense fallback={<LazyFallback />}>
          <ProviderManagerView />
        </Suspense>
      </ErrorBoundary>
    ) : mainView === "usage" ? (
      <ErrorBoundary key="usage" scope="사용량 화면" compact>
        <Suspense fallback={<LazyFallback />}>
          <UsageView />
        </Suspense>
      </ErrorBoundary>
    ) : mainView === "diagnostics" ? (
      <ErrorBoundary key="diagnostics" scope="진단 화면" compact>
        <Suspense fallback={<LazyFallback />}>
          <DiagnosticsView />
        </Suspense>
      </ErrorBoundary>
    ) : mainView === "schedules" ? (
      <ErrorBoundary key="schedules" scope="예약 화면" compact>
        <Suspense fallback={<LazyFallback />}>
          <SchedulesView />
        </Suspense>
      </ErrorBoundary>
    ) : mainView === "work" ? (
      <ErrorBoundary key="work" scope="작업과 메모 화면" compact>
        <Suspense fallback={<LazyFallback />}>
          <WorkView />
        </Suspense>
      </ErrorBoundary>
    ) : mainView === "settings" ? (
      <ErrorBoundary key="settings" scope="설정 화면" compact>
        <Suspense fallback={<LazyFallback />}>
          <AppSettings />
        </Suspense>
      </ErrorBoundary>
    ) : mainView === "project" ? (
      <ErrorBoundary key="project" scope="프로젝트 설정 화면" compact>
        <Suspense fallback={<LazyFallback />}>
          <ProjectSettings />
        </Suspense>
      </ErrorBoundary>
    ) : mainView === "draft" ? (
      <ErrorBoundary key="draft" scope="새 세션 화면" compact>
        <DraftSessionPane />
      </ErrorBoundary>
    ) : mainView === "session" ? (
      <ErrorBoundary key="session" scope="세션 화면" compact>
        <SessionView />
      </ErrorBoundary>
    ) : (
      // The overview and its collections (실행 중, 확인할 결과) are one component:
      // a crash in one is cleared when the user moves to another.
      <ErrorBoundary key="overview" resetKey={`${mainView}:${collection}`} scope="전체 프로젝트 화면" compact>
        <DashboardView />
      </ErrorBoundary>
    );

  return (
    <div className="flex flex-col h-dvh w-screen overflow-hidden bg-bg text-text">
      {/* Slim Paseo Top Header (40px). On a phone it is 44px: the 44px touch areas of its icon buttons fill it
          and do not reach into the tab row below. */}
      <header className="h-10 touch:h-[44px] px-2.5 border-b border-border bg-panel flex items-center justify-between gap-2 shrink-0">
        <div className="flex items-center gap-1.5 min-w-0">
          {isDesktop && (
            <IconButton
              size="bar"
              aria-label={t("nav.leftSidebar.aria")}
              aria-pressed={leftSidebarOpen}
              title={t("nav.leftSidebar.title", { shortcut: shortcutLabel("B") })}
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
            aria-label={t("nav.overview.aria")}
            title={t("nav.overview")}
            className="inline-flex items-center gap-2 touch-hit px-1.5 h-24px touch:h-32px rounded-md hover:bg-panel2 transition-colors cursor-pointer shrink-0"
          >
            <EzMark size={20} />
            <span className="font-mono font-bold text-14 tracking-tight text-text">ez-code</span>
          </button>

          {/* Subtle Daemon live indicator dot */}
          <StreamIndicator />

          {reducedMotion && (
            <span
              title={t("nav.cpuSaver.title")}
              className="hidden lg:inline-flex items-center gap-1 px-2 h-6 rounded-full bg-panel2 border border-border text-12 text-accent"
            >
              <Cpu size={11} /> {t("nav.cpuSaver")}
            </span>
          )}
        </div>

        {/* Center Quick Command Palette Trigger */}
        <button
          type="button"
          onClick={() => setCommandPaletteOpen(true)}
          className="touch-hit hidden md:flex items-center gap-2 h-24px pointer-coarse:h-32px w-64 lg:w-80 px-2.5 rounded-md bg-bg border border-border hover:border-border2 text-12 text-faint cursor-pointer transition-colors"
        >
          <Search size={12} />
          <span className="flex-1 text-left truncate">{t("nav.searchPlaceholder")}</span>
          <Kbd>{shortcutLabel("K")}</Kbd>
        </button>

        {/* Right Controls: far enough apart on a phone that the 44px touch areas of the icon buttons do not overlap */}
        <div className="flex items-center gap-1 touch:gap-4 shrink-0">
          {!isDesktop && (
            <IconButton
              size="bar"
              aria-label={t("nav.search")}
              onClick={() => setCommandPaletteOpen(true)}
            >
              <Search size={15} />
            </IconButton>
          )}

          <Button
            size="24"
            variant="primary"
            className="max-sm:w-32px"
            onClick={startHere}
            aria-label={t("nav.newSession")}
          >
            <Plus size={13} />
            <span className="hidden sm:inline">{t("nav.newSession")}</span>
          </Button>

          {isDesktop && (
          <button
            type="button"
            onClick={() => setAttentionOpen(true)}
            aria-label={t("nav.attention.aria", { count: waiting })}
            title={t("nav.attention.title")}
            className={cn(
              "touch-hit inline-flex items-center gap-1.5 h-24px pointer-coarse:h-32px px-2 rounded-md border text-12 font-medium cursor-pointer transition-colors",
              waiting > 0
                ? "border-status-input/45 text-text hover:bg-panel2"
                : "border-transparent text-dim hover:text-text hover:bg-panel2",
            )}
          >
            <Bell size={14} className={waiting > 0 ? "text-status-input" : undefined} />
            <span className="hidden sm:inline">{t("nav.attention")}</span>
            <CountBadge count={waiting} tone="input" />
          </button>
          )}

          {isDesktop && showRightSidebarAvailable && (
            <IconButton
              size="bar"
              aria-label={t("nav.rightTools")}
              aria-pressed={rightSidebarOpen}
              title={`${PANE_TERMS.toggleRightTools} (${shortcutLabel("J")})`}
              active={rightSidebarOpen}
              onClick={toggleRightSidebar}
            >
              <PanelRight size={15} />
            </IconButton>
          )}

          <IconButton
            size="bar"
            aria-label={t("nav.settings")}
            title={t("nav.settings")}
            aria-current={mainView === "settings" ? "page" : undefined}
            active={mainView === "settings"}
            onClick={() => useUI.getState().openSettings()}
          >
            <Settings size={15} />
          </IconButton>
        </div>
      </header>

      {/* Mobile & Desktop Offline / Reconnecting Banner */}
      <StreamBanner />
      <UpdateBanner />

      {/* Keep the centre mounted across viewport changes so a pending edit
          or a recording isn't discarded when only the sidebars change. */}
      <div className="relative flex-1 min-h-0 flex">
        <Group orientation="horizontal" className="h-full w-full">
          {isDesktop && leftSidebarOpen && (
            <>
              {/* A mere share of a tablet's width would leave only the beginnings of names. */}
              <Panel id="left-sidebar" role="complementary" aria-label="프로젝트와 세션" defaultSize="20%" minSize="216px" maxSize="32%" className="min-w-0 h-full">
                <ErrorBoundary scope="사이드바" compact>
                  <LeftSidebar />
                </ErrorBoundary>
              </Panel>
              <Separator className="w-1 bg-border hover:bg-accent/60 transition-colors cursor-col-resize" />
            </>
          )}

          {/* Center Pane (+ optional Bottom Docked Terminal) */}
          <Panel id="center-main" role="main" minSize="32%" className="min-w-0 h-full">
            {terminalDockedBottom ? (
              <Group orientation="vertical" className="h-full">
                <Panel id="center-top" defaultSize="66%" minSize="35%" className="min-h-0">
                  {centerContent}
                </Panel>
                {isDesktop && (
                  <>
                    <Separator className="h-1 bg-border hover:bg-accent/60 transition-colors cursor-row-resize" />
                    <Panel id="bottom-terminal" defaultSize="34%" minSize="18%" className="min-h-0">
                      <ErrorBoundary resetKey={focusedWorkspaceId} scope="하단 터미널" compact>
                        <Suspense fallback={<LazyFallback label="터미널 불러오는 중…" />}>
                          <TerminalPanel
                            workspaceId={focusedWorkspaceId}
                            dockedBottom
                            quoteSessionKey={quoteSessionKey}
                          />
                        </Suspense>
                      </ErrorBoundary>
                    </Panel>
                  </>
                )}
              </Group>
            ) : (
              centerContent
            )}
          </Panel>

          {isDesktop && showDesktopRightSidebar && (
            <>
              <Separator className="w-1 bg-border hover:bg-accent/60 transition-colors cursor-col-resize" />
              <Panel id="right-sidebar" role="complementary" aria-label="도구" defaultSize="28%" minSize="20%" maxSize="45%" className="min-w-0 h-full">
                <ErrorBoundary resetKey={focusedWorkspaceId} scope="도구" compact>
                  <Suspense fallback={<LazyFallback />}>
                    <RightSidebar />
                  </Suspense>
                </ErrorBoundary>
              </Panel>
            </>
          )}
        </Group>
      </div>
      {!isDesktop && (
        <>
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
                showConversation();
              }}
            />
            <ChangesNavTab active={mobileToolsOpen && rightTab === "git"} disabled={projects.length === 0} onClick={() => openMobileTool("git")} />
            <MobileNavTab
              icon={<Terminal size={18} />}
              label="터미널"
              active={mobileToolsOpen && rightTab === "terminal"}
              disabled={projects.length === 0}
              onClick={() => openMobileTool("terminal")}
            />
            <MobileNavTab
              icon={<Bell size={18} />}
              label="응답 필요"
              badge={waiting}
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
              <div
                ref={drawerRef}
                role="dialog"
                aria-modal="true"
                aria-labelledby="mobile-drawer-title"
                tabIndex={-1}
                onKeyDown={(e) => {
                  if (closesOverlay({ key: e.key, defaultPrevented: e.nativeEvent.defaultPrevented, isComposing: e.nativeEvent.isComposing, target: e.target })) {
                    e.preventDefault();
                    setMobileNavOpen(false);
                  } else {
                    keepTabInside(e, e.currentTarget);
                  }
                }}
                className="relative z-10 w-[84vw] max-w-[320px] h-full bg-panel border-r border-border2 shadow-2xl flex flex-col outline-none"
              >
                <div className="h-10 px-3 border-b border-border flex items-center justify-between shrink-0">
                  <span id="mobile-drawer-title" className="font-semibold text-14 text-text">프로젝트와 세션</span>
                  <IconButton aria-label="사이드바 닫기" onClick={() => setMobileNavOpen(false)}>
                    <X size={16} />
                  </IconButton>
                </div>
                <div className="flex-1 min-h-0">
                  <ErrorBoundary scope="사이드바" compact>
                    <LeftSidebar mobile />
                  </ErrorBoundary>
                </div>
              </div>
            </div>
          )}

          {/* Mobile Full-Screen Context Tools Sheet (kept mounted via CSS hidden once visited so scroll/terminal state persists!) */}
          {/* A dialog while open; hidden and inert (out of the tab order and the accessibility tree) while closed. */}
          {(mobileToolsVisited || mobileToolsOpen) && (
            <div
              ref={sheetRef}
              role="dialog"
              aria-modal="true"
              aria-label="작업 경로 도구"
              tabIndex={-1}
              inert={!mobileToolsOpen}
              onKeyDown={(e) => {
                if (closesOverlay({ key: e.key, defaultPrevented: e.nativeEvent.defaultPrevented, isComposing: e.nativeEvent.isComposing, target: e.target })) {
                  e.preventDefault();
                  setMobileToolsOpen(false);
                } else {
                  keepTabInside(e, e.currentTarget);
                }
              }}
              className={cn("fixed inset-0 z-40 bg-panel flex-col outline-none", mobileToolsOpen ? "flex" : "hidden")}
            >
              <ErrorBoundary resetKey={focusedWorkspaceId} scope="도구" compact>
                <Suspense fallback={<LazyFallback />}>
                  <RightSidebar mobile onClose={() => setMobileToolsOpen(false)} />
                </Suspense>
              </ErrorBoundary>
            </div>
          )}
        </>
      )}

      {/* Lazy-loaded Modals (mounted only when open) & Toasts */}
      <Suspense fallback={null}>
        {/* One boundary per dialog, inside its condition: a crash shows over the page, and closing the dialog resets it. */}
        {commandPaletteOpen && (
          <ErrorBoundary scope="명령 팔레트" onClose={() => setCommandPaletteOpen(false)}>
            <CommandPalette />
          </ErrorBoundary>
        )}
        {attentionOpen && (
          <ErrorBoundary scope="응답 필요" onClose={() => setAttentionOpen(false)}>
            <AttentionModal />
          </ErrorBoundary>
        )}
        {addProjectOpen && (
          <ErrorBoundary scope="프로젝트 추가" onClose={() => setAddProjectOpen(false)}>
            <AddProjectModal />
          </ErrorBoundary>
        )}
        {collaborateSessionKey !== null && (
          <ErrorBoundary scope="협업" onClose={() => setCollaborateSessionKey(null)}>
            <CollaborateModal />
          </ErrorBoundary>
        )}
        {sessionDialog !== null && (
          <ErrorBoundary scope="세션 관리" onClose={() => useUI.getState().setSessionDialog(null)}>
            <SessionDialogs dialog={sessionDialog} />
          </ErrorBoundary>
        )}
        {workDialogOpen && (
          <ErrorBoundary scope="작업" onClose={() => setWorkDialog(null)}>
            <WorkDialogs />
          </ErrorBoundary>
        )}
        {flowDialogOpen && (
          <ErrorBoundary scope="흐름" onClose={() => setFlowDialog(null)}>
            <FlowDialogs />
          </ErrorBoundary>
        )}
        {/* After the dialogs they are opened from: they lie over them. */}
        {presetsDialogOpen && (
          <ErrorBoundary scope="역할 프리셋" onClose={() => setPresetsDialog(null)}>
            <PresetsDialog />
          </ErrorBoundary>
        )}
        {askingAuto && (
          <ErrorBoundary scope="묻지 않고 진행" onClose={() => useUI.getState().askAuto(null)}>
            <ProjectAutoDialog />
          </ErrorBoundary>
        )}
        {askingHooks && (
          <ErrorBoundary scope="Git Hook" onClose={() => useUI.getState().askHooks(null)}>
            <ProjectHooksDialog />
          </ErrorBoundary>
        )}
        {snippetsOpen && (
          <ErrorBoundary scope="프롬프트 스니펫" onClose={() => setSnippetsOpen(false)}>
            <SnippetManagerModal />
          </ErrorBoundary>
        )}
        {shortcutsOpen && (
          <ErrorBoundary scope="키보드 단축키" onClose={() => setShortcutsOpen(false)}>
            <ShortcutsModal />
          </ErrorBoundary>
        )}
      </Suspense>
      <TabNotifications />
      <ToastHost />
      <CopyDialogs />
      <CompactionConfirm />
    </div>
  );
}

/** The tool for the changes, with how many files have any. */
function ChangesNavTab(props: { active: boolean; disabled: boolean; onClick: () => void }) {
  const { workspace } = useToolsWorkspace();
  const changes = useChangeCount(workspace?.id ?? "");
  return <MobileNavTab icon={<GitCompareArrows size={18} />} label="변경" count={changes?.count} says={changes && `커밋하지 않은 파일 ${changes.says}`} {...props} />;
}

function MobileNavTab({
  icon,
  label,
  active,
  badge,
  count,
  says,
  disabled,
  onClick,
}: {
  icon: React.ReactNode;
  label: string;
  active?: boolean;
  badge?: number;
  /** A number after the name, for something that does not wait for the user. */
  count?: string;
  /** What that number says, for who cannot see it. */
  says?: string;
  disabled?: boolean;
  onClick: () => void;
}) {
  return (
    <button
      type="button"
      disabled={disabled}
      onClick={(e) => {
        // Safari does not focus a tapped button; the drawer and the tools
        // sheet give focus back to the tab that opened them.
        e.currentTarget.focus({ preventScroll: true });
        onClick();
      }}
      className={cn(
        "relative flex flex-col items-center justify-center gap-0.5 flex-1 h-[44px] rounded-lg transition-colors cursor-pointer disabled:opacity-35 disabled:cursor-not-allowed",
        active ? "text-accent" : "text-dim hover:text-text",
      )}
    >
      <span className="relative">
        {icon}
        {badge !== undefined && badge > 0 && (
          <span className="absolute -top-1.5 -right-2.5 min-w-[16px] h-4 px-1 rounded-full bg-status-input text-accent-fg text-12 font-mono tabular-nums font-bold inline-flex items-center justify-center">
            {badge}
          </span>
        )}
      </span>
      <span className="text-12 font-medium leading-none whitespace-nowrap">
        {label}
        {count && <span aria-hidden className="tabular-nums"> {count}</span>}
      </span>
      {says && <span className="sr-only">{says}</span>}
    </button>
  );
}
