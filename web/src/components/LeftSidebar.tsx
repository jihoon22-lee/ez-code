import { useEffect, useMemo, useRef, useState } from "react";
import { useVirtualizer } from "@tanstack/react-virtual";
import {
  Activity,
  BarChart3,
  Bell,
  CalendarClock,
  ChevronDown,
  ChevronRight,
  Folder,
  FolderPlus,
  GitBranch,
  LayoutGrid,
  MoreHorizontal,
  Pin,
  Plus,
  Search,
  Settings2,
  Stethoscope,
  X,
} from "lucide-react";
import { copyText } from "../lib/clipboard";
import { hasDiagnostics } from "../lib/diagnostics-features";
import { hasSchedules } from "../lib/schedule-features";
import { buildProjectMenu, buildWorkspaceMenu, primaryWorkspace, unregisterBlock } from "../lib/menus/project-menus";
import { buildSessionMenu, pendingFormCount, placementOf } from "../lib/menus/session-menus";
import { conversationExportActions, conversationExportState } from "../lib/conversation-actions";
import { askCompaction, compactionMenuState } from "../lib/session-controls";
import { focusedView, targetFromPointer, visibleKeys, type OpenTarget } from "../lib/pane-layout";
import {
  buildSessionForest,
  getSessionForest,
  isLiveRunning,
  matchWithAncestors,
  pendingOf,
  runningRoots,
  type SubtreeStats,
} from "../lib/session-forest";
import { isImeEnter } from "../lib/shortcuts";
import type { Project, Session, Workspace } from "../lib/types";
import { cn, formatRelativeTime, statusMeta, workspaceLabel } from "../lib/utils";
import { attentionCount, useAppStore } from "../store/app-store";
import { unsavedLossNotice, useDirtyEditors } from "../store/editor-buffers";
import { setProjectFavorite, unregisterProject } from "../store/project-actions";
import { deleteSession, forkSession, renameSession, setSessionArchived } from "../store/session-actions";
import { toast } from "../store/toast-store";
import { useUI } from "../store/ui-store";
import { ActionMenu, ContextMenuArea, type MenuSource } from "../ui/action-menu";
import { ConfirmDialog } from "../ui/confirm-dialog";
import { Modal } from "../ui/dialog";
import { Button, CountBadge, Input } from "../ui/primitives";

/** Deeper sub-agent levels stop indenting after this many steps. */
const MAX_INDENT_DEPTH = 3;
/** One indent step puts a child's guide line under its parent's chevron. */
const INDENT_STEP = 16;

type SidebarRow =
  | { kind: "project"; key: string; project: Project; rootCount: number; running: number; pending: number; collapsed: boolean }
  | { kind: "workspace"; key: string; label: string; directory: string; projectId: string; workspace: Workspace }
  | {
      kind: "session";
      key: string;
      session: Session;
      depth: number;
      childCount: number;
      expanded: boolean;
      stats: SubtreeStats;
    }
  | { kind: "empty"; key: string };

/** The Enter that commits an IME syllable must not submit half a name. */
export function renameKeyDown(e: { key: string; isComposing?: boolean; keyCode?: number; nativeEvent?: { isComposing?: boolean }; preventDefault: () => void }) {
  if (e.key === "Enter" && isImeEnter(e)) e.preventDefault();
}

export function LeftSidebar({ mobile }: { mobile?: boolean }) {
  const projects = useAppStore((s) => s.projects);
  const providers = useAppStore((s) => s.providers);
  const sessions = useAppStore((s) => s.sessions);
  // Requests to answer and schedules whose target is gone.
  const waiting = useAppStore(attentionCount);
  const diagnostics = useAppStore((s) => hasDiagnostics(s.features));
  const schedules = useAppStore((s) => hasSchedules(s.features));

  const mainView = useUI((s) => s.mainView);
  const collection = useUI((s) => s.collection);
  const layout = useUI((s) => s.layout);
  const sidebarQuery = useUI((s) => s.sidebarQuery);
  const sidebarFilter = useUI((s) => s.sidebarFilter);
  const collapsedProjects = useUI((s) => s.collapsedProjects);
  const pinnedSessions = useUI((s) => s.pinnedSessions);
  const expandedSessions = useUI((s) => s.expandedSessions);

  const openOverview = useUI((s) => s.openOverview);
  const openCollection = useUI((s) => s.openCollection);
  const openUsage = useUI((s) => s.openUsage);
  const openDiagnostics = useUI((s) => s.openDiagnostics);
  const openSchedules = useUI((s) => s.openSchedules);
  const openSession = useUI((s) => s.openSession);
  const setSidebarQuery = useUI((s) => s.setSidebarQuery);
  const setSidebarFilter = useUI((s) => s.setSidebarFilter);
  const toggleProjectCollapsed = useUI((s) => s.toggleProjectCollapsed);
  const togglePinSession = useUI((s) => s.togglePinSession);
  const toggleSessionExpanded = useUI((s) => s.toggleSessionExpanded);
  const openDraftSession = useUI((s) => s.openDraftSession);
  const setAddProjectOpen = useUI((s) => s.setAddProjectOpen);
  const setProjectSettingsId = useUI((s) => s.setProjectSettingsId);
  const moveTabToOtherPane = useUI((s) => s.moveTabToOtherPane);
  const openToolFor = useUI((s) => s.openToolFor);
  const setProjectsCollapsed = useUI((s) => s.setProjectsCollapsed);
  const setCollaborateSessionKey = useUI((s) => s.setCollaborateSessionKey);
  const sidebarReveal = useUI((s) => s.sidebarReveal);

  const [renameTarget, setRenameTarget] = useState<Session | null>(null);
  const [renameText, setRenameText] = useState("");
  const [deleteTarget, setDeleteTarget] = useState<Session | null>(null);
  const [unregisterTarget, setUnregisterTarget] = useState<Project | null>(null);
  // Unregistering drops the unsaved editor buffers of the project's workspaces.
  const unsaved = useDirtyEditors();
  const unregisterLoss = unregisterTarget
    ? unsavedLossNotice(
        unsaved,
        unregisterTarget.workspaces.map((w) => w.id),
        unregisterTarget.workspaces.length > 1
          ? (id) => {
              const w = unregisterTarget.workspaces.find((x) => x.id === id);
              return w ? workspaceLabel(w, unregisterTarget.name) : id;
            }
          : undefined,
      )
    : "";
  /** Row shown by "사이드바에서 보기", flashed for a moment. */
  const [flashKey, setFlashKey] = useState("");

  const providerMap = useMemo(() => new Map(providers.map((p) => [p.id, p])), [providers]);
  const projectMap = useMemo(() => new Map(projects.map((p) => [p.id, p])), [projects]);
  const treeScrollRef = useRef<HTMLDivElement>(null);

  // Sessions on screen: the focused pane's is highlighted strongly, the other
  // pane's subtly.
  const focusedKey = mainView === "session" ? focusedView(layout) : "";
  const otherVisible = useMemo(
    () => new Set(mainView === "session" ? visibleKeys(layout).filter((k) => k !== focusedKey) : []),
    [mainView, layout, focusedKey],
  );

  const fullForest = useMemo(() => getSessionForest(sessions), [sessions]);
  const counts = useMemo(() => {
    let pinned = 0;
    for (const s of sessions) if (!s.archived && pinnedSessions[s.key]) pinned++;
    return {
      running: runningRoots(fullForest).filter((s) => !s.archived).length,
      attention: waiting,
      pinned,
    };
  }, [sessions, fullForest, waiting, pinnedSessions]);

  const sortedProjects = useMemo(() => {
    return [...projects].sort((a, b) => {
      if (Boolean(a.favorite) !== Boolean(b.favorite)) return a.favorite ? -1 : 1;
      if ((a.order ?? 0) !== (b.order ?? 0)) return (a.order ?? 0) - (b.order ?? 0);
      return a.name.localeCompare(b.name);
    });
  }, [projects]);

  const query = sidebarQuery.trim().toLowerCase();
  const showArchived = sidebarFilter === "archived";

  // The tree is built from the active or archived partition first, then the
  // query keeps matches together with their ancestors.
  const forest = useMemo(
    () => buildSessionForest(sessions.filter((s) => Boolean(s.archived) === showArchived)),
    [sessions, showArchived],
  );
  const filter = useMemo(() => {
    if (!query) return null;
    return matchWithAncestors(forest, (s) => {
      const proj = projectMap.get(s.project);
      return `${s.title} ${proj?.name ?? ""} ${s.model ?? ""} ${s.provider}`.toLowerCase().includes(query);
    });
  }, [forest, query, projectMap]);

  const rootsByProject = useMemo(() => {
    const map = new Map<string, Session[]>();
    for (const r of forest.roots) {
      if (filter && !filter.visible.has(r.key)) continue;
      const list = map.get(r.project) ?? [];
      list.push(r);
      map.set(r.project, list);
    }
    return map;
  }, [forest, filter]);

  const visibleProjects = useMemo(() => {
    if (!query) return sortedProjects;
    return sortedProjects.filter((p) => p.name.toLowerCase().includes(query) || (rootsByProject.get(p.id)?.length ?? 0) > 0);
  }, [sortedProjects, query, rootsByProject]);

  const flatRows = useMemo<SidebarRow[]>(() => {
    const out: SidebarRow[] = [];
    const pushSession = (s: Session, depth: number) => {
      const kids = (forest.children.get(s.key) ?? []).filter((c) => !filter || filter.visible.has(c.key));
      const expanded = kids.length > 0 && (Boolean(expandedSessions[s.key]) || Boolean(filter?.expand.has(s.key)));
      out.push({
        kind: "session",
        key: `s:${s.key}`,
        session: s,
        depth,
        childCount: kids.length,
        expanded,
        stats: forest.stats(s.key),
      });
      if (expanded) for (const c of kids) pushSession(c, depth + 1);
    };
    for (const project of visibleProjects) {
      const roots = rootsByProject.get(project.id) ?? [];
      const collapsed = Boolean(collapsedProjects[project.id]);
      let running = 0;
      let pending = 0;
      for (const r of roots) {
        const st = forest.stats(r.key);
        if (isLiveRunning(r) || st.running > 0) running++;
        pending += pendingOf(r) + st.pending;
      }
      out.push({ kind: "project", key: `p:${project.id}`, project, rootCount: roots.length, running, pending, collapsed });
      if (collapsed) continue;
      if (roots.length === 0) {
        out.push({ kind: "empty", key: `e:${project.id}` });
        continue;
      }
      const multiWS = project.workspaces.length > 1;
      for (const ws of project.workspaces) {
        if (multiWS) {
          out.push({ kind: "workspace", key: `w:${ws.id}`, label: workspaceLabel(ws, project.name), directory: ws.directory, projectId: project.id, workspace: ws });
        }
        for (const r of roots) if (r.workspace === ws.id) pushSession(r, 0);
      }
    }
    return out;
  }, [visibleProjects, rootsByProject, collapsedProjects, forest, filter, expandedSessions]);

  // A shown sub-agent hidden in a collapsed parent highlights the nearest
  // visible ancestor instead.
  const highlight = useMemo(() => {
    const shown = new Set<string>();
    for (const r of flatRows) if (r.kind === "session") shown.add(r.session.key);
    const resolve = (key: string) => {
      if (!key || shown.has(key)) return key;
      return forest.ancestors(key).find((a) => shown.has(a)) ?? key;
    };
    return { focused: resolve(focusedKey), others: new Set([...otherVisible].map(resolve)) };
  }, [flatRows, forest, focusedKey, otherVisible]);

  const sidebarVirtualizer = useVirtualizer({
    count: flatRows.length,
    getScrollElement: () => treeScrollRef.current,
    estimateSize: (i) => {
      const row = flatRows[i];
      if (row?.kind === "session") return row.depth > 0 ? 30 : 48;
      return row?.kind === "project" ? 36 : 26;
    },
    getItemKey: (i) => flatRows[i]?.key ?? i,
    overscan: 8,
  });

  async function submitRename(e: React.FormEvent) {
    e.preventDefault();
    if (!renameTarget || !renameText.trim()) return;
    if (await renameSession(renameTarget, renameText)) setRenameTarget(null);
  }

  const providersOnline = useMemo(() => providers.some((p) => p.lifecycle === "running" && p.health?.api), [providers]);

  function sessionMenu(s: Session, isChild: boolean): MenuSource {
    return () => {
      const parentKey = forest.parentOf.get(s.key);
      const parent = parentKey ? forest.byKey.get(parentKey) : undefined;
      const stats = forest.stats(s.key);
      return buildSessionMenu(
        {
          session: s,
          provider: providerMap.get(s.provider),
          providers,
          isChild,
          parent,
          pinned: Boolean(pinnedSessions[s.key]),
          childCount: (forest.children.get(s.key) ?? []).length,
          childrenExpanded: Boolean(expandedSessions[s.key]),
          subtreeRunning: stats.running > 0,
          placement: placementOf(layout, forest.rootOf(s.key)),
          splitAvailable: !mobile,
          forms: pendingFormCount(useAppStore.getState().attention, s.key),
          conversation: conversationExportState(s.key),
          compaction: compactionMenuState(s.key),
        },
        {
          open: () => openSession(s.key),
          openBeside: () => openSession(s.key, "other"),
          moveToOtherPane: () => moveTabToOtherPane(forest.rootOf(s.key)),
          openParent: () => parentKey && openSession(parentKey),
          togglePin: () => togglePinSession(s.key),
          rename: () => {
            setRenameTarget(s);
            setRenameText(s.title);
          },
          fork: () => void forkSession(s),
          collaborate: (action) => setCollaborateSessionKey(s.key, action),
          toggleChildren: () => toggleSessionExpanded(s.key),
          copyId: () => void copyText(s.native, "세션 ID를"),
          setArchived: (archived) => void setSessionArchived(s, archived),
          remove: () => setDeleteTarget(s),
          conversation: conversationExportActions(s.key),
          compact: () => askCompaction(s.key),
          schedule: schedules ? () => openSchedules(s.key) : undefined,
        },
      );
    };
  }

  function projectMenu(project: Project): MenuSource {
    return () => {
      const ws = primaryWorkspace(project);
      const tool = (tab: "terminal" | "files" | "git") => () => ws && openToolFor(project.id, ws.id, tab);
      return buildProjectMenu(
        {
          project,
          canStartSession: providersOnline,
          projectCount: projects.length,
          collapsedCount: projects.filter((p) => collapsedProjects[p.id]).length,
          unregisterBlock: unregisterBlock(project, sessions, providers),
        },
        {
          newSession: () => openDraftSession(project.id),
          openTerminal: tool("terminal"),
          openFiles: tool("files"),
          openGit: tool("git"),
          toggleFavorite: () => void setProjectFavorite(project, !project.favorite),
          collapseAll: () => setProjectsCollapsed(projects.map((p) => p.id), true),
          expandAll: () => setProjectsCollapsed(projects.map((p) => p.id), false),
          copyPath: () => void copyText(project.directory, "경로를"),
          settings: () => setProjectSettingsId(project.id),
          unregister: () => setUnregisterTarget(project),
        },
      );
    };
  }

  function workspaceMenu(project: Project | undefined, workspace: Workspace | undefined): MenuSource {
    return () => {
      if (!project || !workspace) return [];
      return buildWorkspaceMenu(
        { workspace, canStartSession: providersOnline },
        {
          newSession: () => openDraftSession(project.id, workspace.id),
          openTerminal: () => openToolFor(project.id, workspace.id, "terminal"),
          openFiles: () => openToolFor(project.id, workspace.id, "files"),
          copyPath: () => void copyText(workspace.directory, "경로를"),
          copyBranch: () => void copyText(workspace.branch ?? "", "브랜치 이름을"),
        },
      );
    };
  }

  // "사이드바에서 보기": scroll to the row and flash it.
  const handledReveal = useRef(0);
  const flashTimer = useRef<number | undefined>(undefined);
  useEffect(() => () => window.clearTimeout(flashTimer.current), []);
  useEffect(() => {
    if (!sidebarReveal || sidebarReveal.seq === handledReveal.current) return;
    const index = flatRows.findIndex((r) => r.kind === "session" && r.session.key === sidebarReveal.key);
    if (index < 0) {
      // The user's own search or archive filter hides the row. Say so and let
      // them decide; their filter is never reset for them.
      handledReveal.current = sidebarReveal.seq;
      const revealed = sessions.find((x) => x.key === sidebarReveal.key);
      if (!revealed) return;
      const byArchive = Boolean(revealed.archived) !== showArchived;
      toast(
        "목록 필터 때문에 사이드바에서 보이지 않습니다",
        "info",
        byArchive ? "보관함 보기와 활성 보기 중 다른 쪽에 있는 세션입니다." : "검색어와 일치하지 않는 세션입니다.",
        {
          label: "필터 해제하고 보기",
          run: () => {
            useUI.getState().setSidebarQuery("");
            useUI.getState().setSidebarFilter(revealed.archived ? "archived" : "all");
            useUI.getState().revealInSidebar(revealed.key);
          },
        },
      );
      return;
    }
    handledReveal.current = sidebarReveal.seq;
    sidebarVirtualizer.scrollToIndex(index, { align: "center" });
    setFlashKey(sidebarReveal.key);
    window.clearTimeout(flashTimer.current);
    flashTimer.current = window.setTimeout(() => setFlashKey(""), 1800);
  }, [sidebarReveal, flatRows, sidebarVirtualizer, sessions, showArchived]);

  return (
    <div className={cn("flex flex-col h-full bg-panel select-none", !mobile && "border-r border-border")}>
      {/* Quick top views */}
      <nav aria-label="핵심 보기" className="px-2 pt-2 pb-2 space-y-0.5 border-b border-border shrink-0">
        <NavButton active={mainView === "overview"} icon={<LayoutGrid size={14} />} label="전체 개요" onClick={openOverview} />
        <NavButton
          active={mainView === "collection" && collection === "running"}
          icon={<Activity size={14} />}
          label="실행 중"
          count={counts.running}
          tone="running"
          onClick={() => openCollection("running")}
        />
        <NavButton
          active={mainView === "collection" && collection === "attention"}
          icon={<Bell size={14} />}
          label="응답 필요"
          count={counts.attention}
          tone="input"
          onClick={() => openCollection("attention")}
        />
        <NavButton
          active={mainView === "collection" && collection === "pinned"}
          icon={<Pin size={14} />}
          label="고정됨"
          count={counts.pinned}
          onClick={() => openCollection("pinned")}
        />
        <NavButton active={mainView === "usage"} icon={<BarChart3 size={14} />} label="사용량" onClick={openUsage} />
        {/* A Daemon from before scheduled prompts has no screen to open. */}
        {schedules && (
          <NavButton active={mainView === "schedules"} icon={<CalendarClock size={14} />} label="예약" onClick={() => openSchedules()} />
        )}
        {/* A Daemon from before diagnostics has no screen to open. */}
        {diagnostics && (
          <NavButton active={mainView === "diagnostics"} icon={<Stethoscope size={14} />} label="진단" onClick={openDiagnostics} />
        )}
      </nav>

      {/* Compact Project Header + Search + Active/Archived Toggle */}
      <div className="px-2.5 pt-2.5 pb-2 space-y-2 border-b border-border shrink-0">
        <div className="flex items-center justify-between gap-1">
          <span className="text-[11px] font-semibold uppercase tracking-wider text-faint">
            프로젝트 <span className="font-mono text-dim tabular-nums">{projects.length}</span>
          </span>
          <div className="flex items-center gap-1">
            <div className="inline-flex rounded-md bg-bg border border-border p-0.5 text-[10.5px]">
              <button
                type="button"
                onClick={() => setSidebarFilter("all")}
                className={cn(
                  "px-1.5 py-0.5 rounded-[4px] font-medium cursor-pointer transition-colors",
                  !showArchived ? "bg-panel2 text-text" : "text-faint hover:text-text",
                )}
              >
                활성
              </button>
              <button
                type="button"
                onClick={() => setSidebarFilter("archived")}
                className={cn(
                  "px-1.5 py-0.5 rounded-[4px] font-medium cursor-pointer transition-colors",
                  showArchived ? "bg-panel2 text-text" : "text-faint hover:text-text",
                )}
              >
                보관
              </button>
            </div>
            <button
              type="button"
              onClick={() => setAddProjectOpen(true)}
              title="프로젝트 등록"
              aria-label="프로젝트 등록"
              className="h-6 w-6 inline-flex items-center justify-center rounded text-dim hover:text-text hover:bg-panel2 cursor-pointer"
            >
              <FolderPlus size={13} />
            </button>
          </div>
        </div>

        <div className="relative">
          <Search size={13} className="absolute left-2.5 top-1/2 -translate-y-1/2 text-faint pointer-events-none" />
          <input
            value={sidebarQuery}
            onChange={(e) => setSidebarQuery(e.target.value)}
            placeholder="프로젝트·세션 필터"
            aria-label="프로젝트 및 세션 필터"
            className="w-full h-7 pl-7 pr-6 rounded-md bg-bg border border-border text-[12px] text-text placeholder:text-faint focus:border-accent outline-none"
          />
          {sidebarQuery && (
            <button
              type="button"
              aria-label="검색어 지우기"
              onClick={() => setSidebarQuery("")}
              className="absolute right-1.5 top-1/2 -translate-y-1/2 text-faint hover:text-text cursor-pointer"
            >
              <X size={12} />
            </button>
          )}
        </div>
      </div>

      {/* Multi-project session tree (virtualized) */}
      <div ref={treeScrollRef} className="flex-1 overflow-y-auto px-1.5 py-1.5">
        {visibleProjects.length === 0 ? (
          <div className="px-3 py-8 text-center text-[12px] text-faint">
            {projects.length === 0 ? "등록된 프로젝트가 없습니다." : "일치하는 항목이 없습니다."}
          </div>
        ) : (
          <div style={{ height: `${sidebarVirtualizer.getTotalSize()}px`, position: "relative", width: "100%" }}>
            {sidebarVirtualizer.getVirtualItems().map((vRow) => {
              const item = flatRows[vRow.index];
              if (!item) return null;
              return (
                <div
                  key={item.key}
                  data-index={vRow.index}
                  ref={sidebarVirtualizer.measureElement}
                  style={{ position: "absolute", top: 0, left: 0, width: "100%", transform: `translateY(${vRow.start}px)` }}
                >
                  {item.kind === "project" ? (
                    <div className={cn(vRow.index > 0 && "pt-1.5")}>
                      <ProjectHeaderRow
                        project={item.project}
                        rootCount={item.rootCount}
                        running={item.running}
                        pending={item.pending}
                        collapsed={item.collapsed}
                        onToggleCollapse={() => toggleProjectCollapsed(item.project.id)}
                        onNewSession={() => openDraftSession(item.project.id)}
                        onProjectSettings={() => setProjectSettingsId(item.project.id)}
                        menu={projectMenu(item.project)}
                      />
                    </div>
                  ) : item.kind === "workspace" ? (
                    <WorkspaceRow
                      label={item.label}
                      directory={item.directory}
                      menu={workspaceMenu(projectMap.get(item.projectId), item.workspace)}
                    />
                  ) : item.kind === "empty" ? (
                    <div className="pl-5 pr-2 py-1 text-[11.5px] text-faint">세션 없음</div>
                  ) : (
                    <div className="pl-2 pb-0.5">
                      <SessionItemRow
                        row={item}
                        active={highlight.focused === item.session.key}
                        visibleElsewhere={!mobile && highlight.others.has(item.session.key)}
                        pinned={Boolean(pinnedSessions[item.session.key])}
                        flash={flashKey === item.session.key}
                        providerName={providerMap.get(item.session.provider)?.name ?? item.session.provider}
                        menu={sessionMenu(item.session, item.depth > 0)}
                        onSelect={(target) => openSession(item.session.key, target)}
                        onToggleChildren={() => toggleSessionExpanded(item.session.key)}
                        filtering={Boolean(filter)}
                      />
                    </div>
                  )}
                </div>
              );
            })}
          </div>
        )}
      </div>

      {/* Rename Modal */}
      <Modal
        open={Boolean(renameTarget)}
        onOpenChange={(open) => { if (!open) setRenameTarget(null); }}
        title="세션 이름 변경"
      >
        <form onSubmit={submitRename} className="space-y-3">
          <Input
            value={renameText}
            onChange={(e) => setRenameText(e.target.value)}
            onKeyDown={renameKeyDown}
            placeholder="새 세션 이름"
            autoFocus
          />
          <div className="flex justify-end gap-2">
            <Button variant="ghost" onClick={() => setRenameTarget(null)}>취소</Button>
            <Button type="submit" variant="primary" disabled={!renameText.trim()}>저장</Button>
          </div>
        </form>
      </Modal>

      <ConfirmDialog
        open={Boolean(unregisterTarget)}
        onOpenChange={(open) => { if (!open) setUnregisterTarget(null); }}
        title="프로젝트 등록 해제"
        description={`"${unregisterTarget?.name ?? ""}" 프로젝트를 ez-code 목록에서 해제합니다. 로컬 폴더, Git 저장소, 대화 기록은 보존됩니다.\n실행 중인 작업이나 응답 대기 요청, 열린 터미널이 있으면 안전하게 차단됩니다.${unregisterLoss ? `\n\n${unregisterLoss}` : ""}`}
        confirmLabel="등록 해제"
        danger
        onConfirm={async () => {
          if (unregisterTarget) await unregisterProject(unregisterTarget);
        }}
      />

      {/* Permanent Delete Confirm */}
      <ConfirmDialog
        open={Boolean(deleteTarget)}
        onOpenChange={(open) => { if (!open) setDeleteTarget(null); }}
        title="세션 영구 삭제"
        description={`"${deleteTarget?.title ?? ""}" 세션을 OpenCode에서 영구 삭제합니다. 삭제 후에는 복구할 수 없습니다.`}
        confirmLabel="영구 삭제"
        danger
        requireText={deleteTarget?.title}
        onConfirm={async () => {
          if (deleteTarget) await deleteSession(deleteTarget);
        }}
      />
    </div>
  );
}

function NavButton({
  active,
  icon,
  label,
  count,
  tone,
  onClick,
}: {
  active: boolean;
  icon: React.ReactNode;
  label: string;
  count?: number;
  tone?: "input" | "running" | "neutral";
  onClick: () => void;
}) {
  return (
    <button
      type="button"
      onClick={onClick}
      className={cn(
        "w-full flex items-center gap-2 px-2.5 h-8 rounded-md text-[12.5px] font-medium transition-colors cursor-pointer touch-target",
        active ? "bg-panel2 text-text border border-border" : "text-dim hover:text-text hover:bg-panel2/60 border border-transparent",
      )}
    >
      <span className={cn("shrink-0", active ? "text-accent" : "text-faint")}>{icon}</span>
      <span className="flex-1 text-left truncate">{label}</span>
      {count !== undefined && <CountBadge count={count} tone={tone} />}
    </button>
  );
}

function ProjectHeaderRow({
  project,
  rootCount,
  running,
  pending,
  collapsed,
  onToggleCollapse,
  onNewSession,
  onProjectSettings,
  menu,
}: {
  project: Project;
  rootCount: number;
  running: number;
  pending: number;
  collapsed: boolean;
  onToggleCollapse: () => void;
  onNewSession: () => void;
  onProjectSettings: () => void;
  menu: MenuSource;
}) {
  return (
    <ContextMenuArea items={menu} header={project.name}>
    <div className="group flex items-center gap-1 px-1.5 h-8 rounded-md hover:bg-panel2/70 data-[state=open]:bg-panel2 has-[[data-state=open]]:bg-panel2">
      <button
        type="button"
        onClick={onToggleCollapse}
        aria-expanded={!collapsed}
        className="flex items-center gap-1.5 flex-1 min-w-0 text-left cursor-pointer"
      >
        <span className="text-faint shrink-0">
          {collapsed ? <ChevronRight size={13} /> : <ChevronDown size={13} />}
        </span>
        <Folder size={13} className="text-folder shrink-0" />
        <span className="text-[12.5px] font-semibold text-text truncate">{project.name}</span>
        {collapsed && rootCount > 0 && <span className="text-[10.5px] font-mono text-faint tabular-nums">{rootCount}</span>}
      </button>

      {collapsed && <CountBadge count={pending} tone="input" title={`응답 대기 ${pending}건`} />}
      {collapsed && running > 0 && (
        <span className="h-2 w-2 rounded-full bg-status-running ez-living-dot shrink-0" title={`실행 중 ${running}건`} />
      )}

      <div className="flex items-center gap-0.5 opacity-80 group-hover:opacity-100">
        <button
          type="button"
          onClick={onNewSession}
          title={`${project.name}에 새 세션`}
          aria-label={`${project.name} 새 세션`}
          className="h-6 w-6 inline-flex items-center justify-center rounded text-dim hover:text-text hover:bg-panel3 cursor-pointer"
        >
          <Plus size={13} />
        </button>
        <button
          type="button"
          onClick={onProjectSettings}
          title={`${project.name} 프로젝트 설정`}
          aria-label={`${project.name} 설정`}
          className="h-6 w-6 inline-flex items-center justify-center rounded text-dim hover:text-text hover:bg-panel3 cursor-pointer"
        >
          <Settings2 size={12} />
        </button>
        <ActionMenu
          items={menu}
          header={project.name}
          trigger={
            <button
              type="button"
              aria-label={`${project.name} 메뉴`}
              className="h-6 w-6 pointer-coarse:h-8 pointer-coarse:w-8 inline-flex items-center justify-center rounded text-dim hover:text-text hover:bg-panel3 cursor-pointer pointer-fine:opacity-0 pointer-fine:group-hover:opacity-100 focus-visible:opacity-100 data-[state=open]:opacity-100"
            >
              <MoreHorizontal size={13} />
            </button>
          }
        />
      </div>
    </div>
    </ContextMenuArea>
  );
}

function WorkspaceRow({ label, directory, menu }: { label: string; directory: string; menu: MenuSource }) {
  return (
    <ContextMenuArea items={menu} header={directory}>
      <div
        tabIndex={0}
        title={directory}
        className="group/ws flex items-center gap-1.5 pl-5 pr-1 py-0.5 rounded-md text-[11px] font-mono text-faint hover:bg-panel2/60 data-[state=open]:bg-panel2 has-[[data-state=open]]:bg-panel2 focus-visible:outline-2 focus-visible:outline-solid focus-visible:outline-accent -outline-offset-2"
      >
        <GitBranch size={11} className="shrink-0 text-dim" />
        <span className="truncate flex-1">{label}</span>
        <ActionMenu
          items={menu}
          header={directory}
          trigger={
            <button
              type="button"
              aria-label={`${label} 메뉴`}
              className="h-5 w-5 pointer-coarse:h-8 pointer-coarse:w-8 inline-flex items-center justify-center rounded text-faint hover:text-text hover:bg-panel3 cursor-pointer shrink-0 pointer-fine:opacity-0 pointer-fine:group-hover/ws:opacity-100 focus-visible:opacity-100 data-[state=open]:opacity-100"
            >
              <MoreHorizontal size={12} />
            </button>
          }
        />
      </div>
    </ContextMenuArea>
  );
}

function SessionItemRow({
  row,
  active,
  visibleElsewhere,
  pinned,
  flash,
  providerName,
  menu,
  filtering,
  onSelect,
  onToggleChildren,
}: {
  row: Extract<SidebarRow, { kind: "session" }>;
  active: boolean;
  visibleElsewhere: boolean;
  pinned: boolean;
  /** Just revealed by "사이드바에서 보기". */
  flash: boolean;
  providerName: string;
  menu: MenuSource;
  filtering: boolean;
  onSelect: (target?: OpenTarget) => void;
  onToggleChildren: () => void;
}) {
  const { session: s, depth, childCount, expanded, stats } = row;
  const meta = statusMeta(s.status);
  const child = depth > 0;
  // A collapsed parent still surfaces its subtree's requests and runs.
  const pending = pendingOf(s) + (expanded ? 0 : stats.pending);
  const hiddenRunning = expanded ? 0 : stats.running;
  const indent = Math.min(depth, MAX_INDENT_DEPTH) * INDENT_STEP;

  return (
    <ContextMenuArea items={menu} header={s.title || (child ? "서브에이전트" : "제목 없는 세션")}>
    <div
      data-sidebar-session={s.key}
      style={indent ? { marginLeft: indent } : undefined}
      className={cn(
        "group/row relative flex items-center gap-1 pr-1.5 rounded-md transition-colors data-[state=open]:ring-1 data-[state=open]:ring-accent/55 data-[state=open]:bg-panel2 has-[[data-state=open]]:ring-1 has-[[data-state=open]]:ring-accent/55",
        flash && "ring-2 ring-accent",
        child ? "py-1 pl-1" : "py-1.5 pl-1",
        active
          ? "bg-accent/14 text-text border border-accent/35"
          : visibleElsewhere
            ? "bg-panel2/70 text-text border border-border2"
            : "text-dim hover:text-text hover:bg-panel2/80 border border-transparent",
      )}
    >
      {child && <span aria-hidden className="absolute -left-[2px] -top-0.5 bottom-0 w-px bg-border2" />}
      {childCount > 0 ? (
        <button
          type="button"
          onClick={onToggleChildren}
          disabled={filtering}
          aria-expanded={expanded}
          aria-label={`서브에이전트 ${childCount}개 ${expanded ? "접기" : "펼치기"}`}
          title={filtering ? "검색 중에는 일치하는 서브에이전트가 자동으로 펼쳐집니다" : `서브에이전트 ${childCount}개 ${expanded ? "접기" : "펼치기"}`}
          className={cn(
            "h-5 w-5 pointer-coarse:h-8 pointer-coarse:w-8 inline-flex items-center justify-center rounded text-dim hover:text-text hover:bg-panel3 cursor-pointer shrink-0 disabled:cursor-default disabled:hover:bg-transparent",
            !child && "self-start mt-0.5",
          )}
        >
          {expanded ? <ChevronDown size={12} /> : <ChevronRight size={12} />}
        </button>
      ) : (
        <span aria-hidden className="w-5 shrink-0" />
      )}
      <button
        type="button"
        onClick={(e) => onSelect(targetFromPointer(e))}
        onAuxClick={(e) => {
          if (e.button === 1) onSelect("other");
        }}
        className="flex items-start gap-2 flex-1 min-w-0 text-left cursor-pointer"
      >
        <span
          className={cn(
            "h-2 w-2 rounded-full shrink-0",
            child ? "mt-[5px]" : "mt-1.5",
            meta.dotClass,
            isLiveRunning(s) && "ez-living-dot",
          )}
          title={meta.label}
        />
        <span className="min-w-0 flex-1">
          <span className="flex items-center gap-1">
            {pinned && <Pin size={10} className="text-accent shrink-0" />}
            <span
              className={cn(
                "truncate",
                child ? "text-[12px]" : "text-[12.5px]",
                active ? "font-semibold text-text" : "font-medium",
              )}
            >
              {s.title || (child ? "서브에이전트" : "제목 없는 세션")}
            </span>
            {childCount > 0 && !expanded && (
              <span className="text-[10.5px] font-mono text-faint tabular-nums shrink-0" title={`서브에이전트 ${stats.count}개`}>
                +{stats.count}
              </span>
            )}
          </span>
          {!child && (
            <span className="flex items-center gap-1.5 text-[10.5px] text-faint mt-0.5 truncate">
              <span className="font-mono truncate">{providerName}</span>
              {s.updated > 0 && <span>· {formatRelativeTime(s.updated)}</span>}
            </span>
          )}
        </span>
      </button>

      {hiddenRunning > 0 && (
        <span
          title={`서브에이전트 ${hiddenRunning}개 실행 중`}
          className="inline-flex items-center gap-1 h-[17px] px-1.5 rounded-full bg-status-running/15 text-status-running text-[10.5px] font-mono tabular-nums shrink-0"
        >
          <span className="h-1.5 w-1.5 rounded-full bg-status-running ez-living-dot" />
          {hiddenRunning}
        </span>
      )}
      <CountBadge count={pending} tone="input" title={`응답 대기 ${pending}건`} />

      <ActionMenu
        trigger={
          <button
            type="button"
            aria-label={`${s.title || (child ? "서브에이전트" : "제목 없는 세션")} 메뉴`}
            className="h-6 w-6 pointer-coarse:h-8 pointer-coarse:w-8 inline-flex items-center justify-center rounded text-faint hover:text-text hover:bg-panel3 pointer-fine:opacity-0 pointer-fine:group-hover/row:opacity-100 focus-visible:opacity-100 data-[state=open]:opacity-100 cursor-pointer shrink-0"
          >
            <MoreHorizontal size={13} />
          </button>
        }
        items={menu}
        header={s.title || (child ? "서브에이전트" : "제목 없는 세션")}
      />
    </div>
    </ContextMenuArea>
  );
}
