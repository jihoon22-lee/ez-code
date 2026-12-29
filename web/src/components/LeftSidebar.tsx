import { useRemovalImpact } from "../store/removal-impact";
import { memo, useCallback, useEffect, useMemo, useRef, useState } from "react";
import { useVirtualizer } from "@tanstack/react-virtual";
import { BarChart3, CalendarClock, FolderPlus, LayoutGrid, Pin, Search, Stethoscope, X } from "lucide-react";
import { copyText } from "../lib/clipboard";
import { buildProjectMenu, buildWorkspaceMenu, primaryWorkspace, unregisterBlock } from "../lib/menus/project-menus";
import { focusedView, visibleKeys } from "../lib/pane-layout";
import { buildSessionForest, matchWithAncestors } from "../lib/session-forest";
import type { ListedSession } from "../lib/session-list";
import { isImeEnter } from "../lib/shortcuts";
import type { Project, Provider, Session, Workspace } from "../lib/types";
import { cn, workspaceLabel } from "../lib/utils";
import { useAppStore } from "../store/app-store";
import { unsavedLossNotice, useDirtyEditors } from "../store/editor-buffers";
import { setProjectFavorite, unregisterProject } from "../store/project-actions";
import { deleteSession, renameSession } from "../store/session-actions";
import { toast } from "../store/toast-store";
import { useUI } from "../store/ui-store";
import type { MenuNode, MenuSource } from "../ui/action-menu";
import { ConfirmDialog } from "../ui/confirm-dialog";
import { Modal } from "../ui/dialog";
import { Button, Input } from "../ui/primitives";
import { NavButton, ProjectHeaderRow, SessionItemRow, StatusStrip, WorkNav, WorkspaceRow, type SessionRowDialogs } from "./SidebarRows";

type SidebarRow =
  | { kind: "project"; key: string; project: Project; rootCount: number; roots: string; collapsed: boolean }
  | { kind: "workspace"; key: string; label: string; directory: string; projectId: string; workspace: Workspace }
  | { kind: "session"; key: string; session: string; provider: string; depth: number; childCount: number; below: number; expanded: boolean }
  | { kind: "empty"; key: string };

/** The Enter that commits an IME syllable must not submit half a name. */
export function renameKeyDown(e: { key: string; isComposing?: boolean; keyCode?: number; nativeEvent?: { isComposing?: boolean }; preventDefault: () => void }) {
  if (e.key === "Enter" && isImeEnter(e)) e.preventDefault();
}

/** Some Provider runs and can start a session. */
const canStart = (providers: Provider[]) => providers.some((p) => p.lifecycle === "running" && p.health?.api);

export const LeftSidebar = memo(function LeftSidebar({ mobile }: { mobile?: boolean }) {
  const projects = useAppStore((s) => s.projects);
  const providers = useAppStore((s) => s.providers);
  // Which sessions there are and in which order; what each is at is up to its row.
  const listed = useAppStore((s) => s.listed);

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
  const setSidebarQuery = useUI((s) => s.setSidebarQuery);
  const setSidebarFilter = useUI((s) => s.setSidebarFilter);
  const setAddProjectOpen = useUI((s) => s.setAddProjectOpen);
  const sidebarReveal = useUI((s) => s.sidebarReveal);

  const [renameTarget, setRenameTarget] = useState<Session | null>(null);
  const [renameText, setRenameText] = useState("");
  const [renaming, setRenaming] = useState(false);
  const [deleteTarget, setDeleteTarget] = useState<Session | null>(null);
  const [unregisterTarget, setUnregisterTarget] = useState<Project | null>(null);
  const unregisterImpact = useRemovalImpact(unregisterTarget ? { project: unregisterTarget.id } : null);
  // Unregistering drops the unsaved editor buffers of the project's workspaces.
  const unsaved = useDirtyEditors();
  const unregisterLoss = unregisterTarget
    ? unsavedLossNotice(
        unsaved,
        unregisterTarget.workspaces.map((w) => w.id),
        unregisterTarget.workspaces.length > 1
          ? (id) => {
              const w = unregisterTarget.workspaces.find((x) => x.id === id);
              return w ? workspaceLabel(w) : id;
            }
          : undefined,
      )
    : "";
  /** Row shown by "사이드바에서 보기", flashed for a moment. */
  const [flashKey, setFlashKey] = useState("");

  const providerNames = useMemo(() => new Map(providers.map((p) => [p.id, p.name])), [providers]);
  const treeScrollRef = useRef<HTMLDivElement>(null);

  // Sessions on screen: the focused pane's is highlighted strongly, the other
  // pane's subtly.
  const focusedKey = mainView === "session" ? focusedView(layout) : "";
  const otherVisible = useMemo(
    () => new Set(mainView === "session" ? visibleKeys(layout).filter((k) => k !== focusedKey) : []),
    [mainView, layout, focusedKey],
  );

  const pinnedCount = useMemo(() => listed.filter((s) => !s.archived && pinnedSessions[s.key]).length, [listed, pinnedSessions]);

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
  const forest = useMemo(() => buildSessionForest(listed.filter((s) => Boolean(s.archived) === showArchived)), [listed, showArchived]);
  // Titles change while a session works; the list only when that changes who matches.
  const matching = useAppStore((s) => {
    if (!query) return "";
    const names = new Map(s.projects.map((p) => [p.id, p.name]));
    return s.sessions
      .filter((x) => `${x.title} ${names.get(x.project) ?? ""} ${x.model ?? ""} ${x.provider}`.toLowerCase().includes(query))
      .map((x) => x.key)
      .join("\n");
  });
  const filter = useMemo(() => {
    if (!query) return null;
    const keys = new Set(matching.split("\n"));
    return matchWithAncestors(forest, (s) => keys.has(s.key));
  }, [forest, query, matching]);

  const rootsByProject = useMemo(() => {
    const map = new Map<string, ListedSession[]>();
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
    const pushSession = (s: ListedSession, depth: number) => {
      const kids = (forest.children.get(s.key) ?? []).filter((c) => !filter || filter.visible.has(c.key));
      const expanded = kids.length > 0 && (Boolean(expandedSessions[s.key]) || Boolean(filter?.expand.has(s.key)));
      const below = kids.length > 0 ? forest.descendants(s.key).length : 0;
      out.push({ kind: "session", key: `s:${s.key}`, session: s.key, provider: s.provider, depth, childCount: kids.length, below, expanded });
      if (expanded) for (const c of kids) pushSession(c, depth + 1);
    };
    for (const project of visibleProjects) {
      const roots = rootsByProject.get(project.id) ?? [];
      const collapsed = Boolean(collapsedProjects[project.id]);
      out.push({
        kind: "project",
        key: `p:${project.id}`,
        project,
        rootCount: roots.length,
        roots: collapsed ? roots.map((r) => r.key).join("\n") : "",
        collapsed,
      });
      if (collapsed) continue;
      if (roots.length === 0) {
        out.push({ kind: "empty", key: `e:${project.id}` });
        continue;
      }
      const multiWS = project.workspaces.length > 1;
      for (const ws of project.workspaces) {
        if (multiWS) {
          out.push({ kind: "workspace", key: `w:${ws.id}`, label: workspaceLabel(ws), directory: ws.directory, projectId: project.id, workspace: ws });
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
    for (const r of flatRows) if (r.kind === "session") shown.add(r.session);
    const resolve = (key: string) => {
      if (!key || shown.has(key)) return key;
      return forest.ancestors(key).find((a) => shown.has(a)) ?? key;
    };
    return { focused: resolve(focusedKey), others: new Set([...otherVisible].map(resolve)) };
  }, [flatRows, forest, focusedKey, otherVisible]);

  const rowKey = useCallback((i: number) => flatRows[i]?.key ?? i, [flatRows]);
  const sidebarVirtualizer = useVirtualizer({
    count: flatRows.length,
    getScrollElement: () => treeScrollRef.current,
    estimateSize: (i) => {
      const row = flatRows[i];
      if (row?.kind === "session") return row.depth > 0 ? 30 : 48;
      return row?.kind === "project" ? 36 : 26;
    },
    getItemKey: rowKey,
    overscan: 4,
  });

  async function submitRename(e: React.FormEvent) {
    e.preventDefault();
    if (!renameTarget || !renameText.trim() || renaming) return;
    setRenaming(true);
    try {
      if (await renameSession(renameTarget, renameText)) setRenameTarget(null);
    } finally {
      setRenaming(false);
    }
  }

  const dialogs = useMemo<SessionRowDialogs>(() => {
    const row = (key: string) => useAppStore.getState().sessionsByKey[key] ?? null;
    return {
      rename: (key) => {
        setRenameTarget(row(key));
        setRenameText(row(key)?.title ?? "");
      },
      remove: (key) => setDeleteTarget(row(key)),
    };
  }, []);

  const projectMenu = useCallback((project: Project): MenuNode[] => {
    const { projects, providers, sessions } = useAppStore.getState();
    const ui = useUI.getState();
    const ids = projects.map((p) => p.id);
    const ws = primaryWorkspace(project);
    const tool = (tab: "terminal" | "files" | "git") => () => ws && ui.openToolFor(project.id, ws.id, tab);
    return buildProjectMenu(
      {
        project,
        canStartSession: canStart(providers),
        projectCount: projects.length,
        collapsedCount: ids.filter((id) => ui.collapsedProjects[id]).length,
        unregisterBlock: unregisterBlock(project, sessions, providers),
      },
      {
        newSession: () => ui.openDraftSession(project.id),
        openTerminal: tool("terminal"),
        openFiles: tool("files"),
        openGit: tool("git"),
        showWorktrees: () => ui.setFlowDialog({ kind: "worktrees", project: project.id }),
        toggleFavorite: () => void setProjectFavorite(project, !project.favorite),
        collapseAll: () => ui.setProjectsCollapsed(ids, true),
        expandAll: () => ui.setProjectsCollapsed(ids, false),
        copyPath: () => void copyText(project.directory, "경로를"),
        settings: () => ui.setProjectSettingsId(project.id),
        unregister: () => setUnregisterTarget(project),
      },
    );
  }, []);

  function workspaceMenu(project: string, workspace: Workspace): MenuSource {
    return () => {
      const ui = useUI.getState();
      return buildWorkspaceMenu(
        { workspace, canStartSession: canStart(useAppStore.getState().providers) },
        {
          newSession: () => ui.openDraftSession(project, workspace.id),
          openTerminal: () => ui.openToolFor(project, workspace.id, "terminal"),
          openFiles: () => ui.openToolFor(project, workspace.id, "files"),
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
    const index = flatRows.findIndex((r) => r.kind === "session" && r.session === sidebarReveal.key);
    if (index < 0) {
      // The user's own search or archive filter hides the row. Say so and let
      // them decide; their filter is never reset for them.
      handledReveal.current = sidebarReveal.seq;
      const revealed = useAppStore.getState().sessionsByKey[sidebarReveal.key];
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
  }, [sidebarReveal, flatRows, sidebarVirtualizer, showArchived]);

  return (
    <div className={cn("flex flex-col h-full bg-panel select-none", !mobile && "border-r border-border")}>
      {/* Quick top views */}
      <nav aria-label="핵심 보기" className="px-2 pt-2 pb-2 space-y-0.5 border-b border-border shrink-0">
        <StatusStrip />
        <NavButton active={mainView === "overview"} icon={<LayoutGrid size={14} />} label="전체 개요" onClick={openOverview} />
        <WorkNav active={mainView === "work"} />
        <NavButton
          active={mainView === "collection" && collection === "pinned"}
          icon={<Pin size={14} />}
          label="고정됨"
          count={pinnedCount}
          onClick={() => openCollection("pinned")}
        />
        <NavButton active={mainView === "usage"} icon={<BarChart3 size={14} />} label="사용량" onClick={openUsage} />
        <NavButton active={mainView === "schedules"} icon={<CalendarClock size={14} />} label="예약" onClick={() => openSchedules()} />
        <NavButton active={mainView === "diagnostics"} icon={<Stethoscope size={14} />} label="진단" onClick={openDiagnostics} />
      </nav>

      {/* Compact Project Header + Search + Active/Archived Toggle */}
      <div className="px-2.5 pt-2.5 pb-2 space-y-2 border-b border-border shrink-0">
        <div className="flex items-center justify-between gap-1">
          <span className="text-[12px] font-semibold uppercase tracking-wider text-faint">
            프로젝트 <span className="font-mono text-dim tabular-nums">{projects.length}</span>
          </span>
          <div className="flex items-center gap-1">
            <div className="inline-flex rounded-md bg-bg border border-border p-0.5 text-[12px]">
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
                      <ProjectHeaderRow project={item.project} rootCount={item.rootCount} roots={item.roots} collapsed={item.collapsed} menu={projectMenu} />
                    </div>
                  ) : item.kind === "workspace" ? (
                    <WorkspaceRow label={item.label} directory={item.directory} menu={workspaceMenu(item.projectId, item.workspace)} />
                  ) : item.kind === "empty" ? (
                    <div className="pl-5 pr-2 py-1 text-[12px] text-faint">세션 없음</div>
                  ) : (
                    <div className="pl-2 pb-0.5">
                      <SessionItemRow
                        sessionKey={item.session}
                        depth={item.depth}
                        childCount={item.childCount}
                        below={item.below}
                        expanded={item.expanded}
                        active={highlight.focused === item.session}
                        visibleElsewhere={!mobile && highlight.others.has(item.session)}
                        pinned={Boolean(pinnedSessions[item.session])}
                        flash={flashKey === item.session}
                        filtering={Boolean(filter)}
                        provider={providerNames.get(item.provider) ?? item.provider}
                        splitAvailable={!mobile}
                        dialogs={dialogs}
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
        onOpenChange={(open) => { if (!open && !renaming) setRenameTarget(null); }}
        title="세션 이름 변경"
      >
        <form onSubmit={submitRename} className="space-y-3">
          <Input
            aria-label="새 세션 이름"
            disabled={renaming}
            value={renameText}
            onChange={(e) => setRenameText(e.target.value)}
            onKeyDown={renameKeyDown}
            placeholder="새 세션 이름"
            autoFocus
          />
          <div className="flex justify-end gap-2">
            <Button variant="ghost" disabled={renaming} onClick={() => setRenameTarget(null)}>취소</Button>
            <Button type="submit" variant="primary" disabled={renaming || !renameText.trim()}>저장</Button>
          </div>
        </form>
      </Modal>

      <ConfirmDialog
        open={Boolean(unregisterTarget)}
        onOpenChange={(open) => { if (!open) setUnregisterTarget(null); }}
        title="프로젝트 등록 해제"
        description={`"${unregisterTarget?.name ?? ""}" 프로젝트를 ez-code 목록에서 해제합니다. 로컬 폴더, Git 저장소, 대화 기록은 보존됩니다. 작업과 메모는 같은 폴더를 다시 등록하면 다시 보입니다.\n실행 중인 작업이나 응답이 필요한 요청, 열린 터미널이 있으면 안전하게 차단됩니다.${unregisterLoss ? `\n\n${unregisterLoss}` : ""}${unregisterImpact.note}`}
        disabled={unregisterImpact.loading}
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
        description={`"${deleteTarget?.title ?? ""}" 세션과 대화 기록을 영구 삭제합니다. 삭제 후에는 복구할 수 없습니다.`}
        confirmLabel="영구 삭제"
        danger
        requireText={deleteTarget?.title}
        onConfirm={async () => {
          if (deleteTarget) await deleteSession(deleteTarget);
        }}
      />
    </div>
  );
});
