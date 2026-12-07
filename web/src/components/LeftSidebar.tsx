import { useMemo, useRef, useState } from "react";
import { useVirtualizer } from "@tanstack/react-virtual";
import {
  Activity,
  Archive,
  Bell,
  ChevronDown,
  ChevronRight,
  Folder,
  FolderPlus,
  GitBranch,
  GitFork,
  LayoutGrid,
  MoreHorizontal,
  Pencil,
  Pin,
  Plus,
  Search,
  Settings2,
  Trash2,
  X,
} from "lucide-react";
import { api, ApiError } from "../lib/api";
import type { Project, Session } from "../lib/types";
import { cn, formatRelativeTime, isRunningStatus, statusMeta, workspaceLabel } from "../lib/utils";
import { useAppStore } from "../store/app-store";
import { toast } from "../store/toast-store";
import { getFocusedSessionKey, useUI } from "../store/ui-store";
import { ActionMenu } from "../ui/action-menu";
import { ConfirmDialog } from "../ui/confirm-dialog";
import { Modal } from "../ui/dialog";
import { Button, Input } from "../ui/primitives";

export function LeftSidebar({ mobile }: { mobile?: boolean }) {
  const projects = useAppStore((s) => s.projects);
  const providers = useAppStore((s) => s.providers);
  const sessions = useAppStore((s) => s.sessions);
  const attention = useAppStore((s) => s.attention);
  const generation = useAppStore((s) => s.generation);

  const mainView = useUI((s) => s.mainView);
  const collection = useUI((s) => s.collection);
  const focusedKey = useUI(getFocusedSessionKey);
  const sidebarQuery = useUI((s) => s.sidebarQuery);
  const sidebarFilter = useUI((s) => s.sidebarFilter);
  const collapsedProjects = useUI((s) => s.collapsedProjects);
  const pinnedSessions = useUI((s) => s.pinnedSessions);

  const openOverview = useUI((s) => s.openOverview);
  const openCollection = useUI((s) => s.openCollection);
  const openSession = useUI((s) => s.openSession);
  const closeTab = useUI((s) => s.closeTab);
  const setSidebarQuery = useUI((s) => s.setSidebarQuery);
  const setSidebarFilter = useUI((s) => s.setSidebarFilter);
  const toggleProjectCollapsed = useUI((s) => s.toggleProjectCollapsed);
  const togglePinSession = useUI((s) => s.togglePinSession);
  const openDraftSession = useUI((s) => s.openDraftSession);
  const setAddProjectOpen = useUI((s) => s.setAddProjectOpen);
  const setProjectSettingsId = useUI((s) => s.setProjectSettingsId);

  const [renameTarget, setRenameTarget] = useState<Session | null>(null);
  const [renameText, setRenameText] = useState("");
  const [deleteTarget, setDeleteTarget] = useState<Session | null>(null);

  const providerMap = useMemo(() => new Map(providers.map((p) => [p.id, p])), [providers]);
  const projectMap = useMemo(() => new Map(projects.map((p) => [p.id, p])), [projects]);
  const treeScrollRef = useRef<HTMLDivElement>(null);

  const counts = useMemo(() => {
    let running = 0;
    let pinned = 0;
    for (const s of sessions) {
      if (s.archived) continue;
      if (isRunningStatus(s.status)) running++;
      if (pinnedSessions[s.key]) pinned++;
    }
    return { running, attention: attention.length, pinned };
  }, [sessions, attention.length, pinnedSessions]);

  const sortedProjects = useMemo(() => {
    return [...projects].sort((a, b) => {
      if (Boolean(a.favorite) !== Boolean(b.favorite)) return a.favorite ? -1 : 1;
      if ((a.order ?? 0) !== (b.order ?? 0)) return (a.order ?? 0) - (b.order ?? 0);
      return a.name.localeCompare(b.name);
    });
  }, [projects]);

  const query = sidebarQuery.trim().toLowerCase();

  const showArchived = sidebarFilter === "archived";

  const filteredSessionsByProject = useMemo(() => {
    const map = new Map<string, Session[]>();
    for (const s of sessions) {
      if (showArchived) {
        if (!s.archived) continue;
      } else {
        if (s.archived) continue;
      }
      if (query) {
        const proj = projectMap.get(s.project);
        const hay = `${s.title} ${proj?.name ?? ""} ${s.model ?? ""} ${s.provider}`.toLowerCase();
        if (!hay.includes(query)) continue;
      }
      const list = map.get(s.project) ?? [];
      list.push(s);
      map.set(s.project, list);
    }
    return map;
  }, [sessions, showArchived, query, projectMap]);

  const visibleProjects = useMemo(() => {
    if (!query) return sortedProjects;
    return sortedProjects.filter((p) => {
      if (p.name.toLowerCase().includes(query)) return true;
      return (filteredSessionsByProject.get(p.id)?.length ?? 0) > 0;
    });
  }, [sortedProjects, query, filteredSessionsByProject]);

  type SidebarRow =
    | { kind: "project"; key: string; project: Project; sessions: Session[]; collapsed: boolean }
    | { kind: "workspace"; key: string; project: Project; workspaceId: string; label: string; directory: string }
    | { kind: "session"; key: string; session: Session }
    | { kind: "empty"; key: string };

  const flatRows = useMemo<SidebarRow[]>(() => {
    const out: SidebarRow[] = [];
    for (const project of visibleProjects) {
      const projSessions = filteredSessionsByProject.get(project.id) ?? [];
      const collapsed = Boolean(collapsedProjects[project.id]);
      out.push({ kind: "project", key: `p:${project.id}`, project, sessions: projSessions, collapsed });
      if (collapsed) continue;
      if (projSessions.length === 0) {
        out.push({ kind: "empty", key: `e:${project.id}` });
        continue;
      }
      const multiWS = project.workspaces.length > 1;
      for (const ws of project.workspaces) {
        if (multiWS) {
          out.push({
            kind: "workspace",
            key: `w:${ws.id}`,
            project,
            workspaceId: ws.id,
            label: workspaceLabel(ws, project.name),
            directory: ws.directory,
          });
        }
        for (const s of projSessions) {
          if (s.workspace === ws.id) {
            out.push({ kind: "session", key: `s:${s.key}`, session: s });
          }
        }
      }
    }
    return out;
  }, [visibleProjects, filteredSessionsByProject, collapsedProjects]);

  const useVirtual = flatRows.length > 40;
  const sidebarVirtualizer = useVirtualizer({
    count: useVirtual ? flatRows.length : 0,
    getScrollElement: () => treeScrollRef.current,
    estimateSize: (i) => (flatRows[i]?.kind === "session" ? 46 : flatRows[i]?.kind === "project" ? 34 : 26),
    overscan: 8,
  });

  async function sessionAction(s: Session, action: "fork" | "archive" | "restore") {
    const prov = providerMap.get(s.provider);
    try {
      const res = await api<Session & { key?: string }>(`/api/sessions/${encodeURIComponent(s.key)}/manage`, {
        method: "POST",
        body: { project: s.project, workspace: s.workspace, epoch: prov?.epoch ?? "", generation, action },
      });
      if (action === "fork" && res?.key) {
        useAppStore.getState().upsertSession({
          ...s,
          ...res,
          key: res.key,
          updated: Date.now(),
        });
        openSession(res.key);
        toast("세션을 분기했습니다", "success");
      } else if (action === "archive") {
        closeTab(s.key);
        toast("세션을 보관함으로 이동했습니다", "info");
      } else if (action === "restore") {
        toast("세션을 복원했습니다", "success");
      }
    } catch (err) {
      toast("세션 작업 실패", "error", err instanceof ApiError ? err.message : undefined);
    }
  }

  async function submitRename(e: React.FormEvent) {
    e.preventDefault();
    if (!renameTarget || !renameText.trim()) return;
    const prov = providerMap.get(renameTarget.provider);
    try {
      await api(`/api/sessions/${encodeURIComponent(renameTarget.key)}/manage`, {
        method: "POST",
        body: {
          action: "rename",
          title: renameText.trim(),
          project: renameTarget.project,
          workspace: renameTarget.workspace,
          epoch: prov?.epoch ?? "",
          generation,
        },
      });
      toast("세션 이름을 변경했습니다", "success");
      setRenameTarget(null);
    } catch (err) {
      toast("이름 변경 실패", "error", err instanceof ApiError ? err.message : undefined);
    }
  }

  async function confirmDeleteSession() {
    if (!deleteTarget) return;
    const prov = providerMap.get(deleteTarget.provider);
    try {
      await api(`/api/sessions/${encodeURIComponent(deleteTarget.key)}/manage`, {
        method: "POST",
        body: {
          action: "delete",
          project: deleteTarget.project,
          workspace: deleteTarget.workspace,
          epoch: prov?.epoch ?? "",
          generation,
          title: deleteTarget.title,
        },
      });
      closeTab(deleteTarget.key);
      toast("세션을 영구 삭제했습니다", "info");
    } catch (err) {
      toast("세션 삭제 실패", "error", err instanceof ApiError ? err.message : undefined);
    }
  }

  return (
    <div className={cn("flex flex-col h-full bg-panel select-none", !mobile && "border-r border-border")}>
      {/* Quick top views */}
      <nav aria-label="핵심 보기" className="px-2 pt-2 pb-2 space-y-0.5 border-b border-border shrink-0">
        <NavButton
          active={mainView === "overview"}
          icon={<LayoutGrid size={14} />}
          label="전체 개요"
          onClick={openOverview}
        />
        <NavButton
          active={mainView === "collection" && collection === "running"}
          icon={<Activity size={14} />}
          label="실행 중"
          count={counts.running}
          countAccent="bg-status-running/20 text-status-running"
          onClick={() => openCollection("running")}
        />
        <NavButton
          active={mainView === "collection" && collection === "attention"}
          icon={<Bell size={14} />}
          label="응답 필요"
          count={counts.attention}
          countAccent="bg-status-input/20 text-status-input"
          onClick={() => openCollection("attention")}
        />
        <NavButton
          active={mainView === "collection" && collection === "pinned"}
          icon={<Pin size={14} />}
          label="고정됨"
          count={counts.pinned}
          onClick={() => openCollection("pinned")}
        />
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

      {/* Multi-Project Tree (virtualized via @tanstack/react-virtual when >40 rows) */}
      <div ref={treeScrollRef} className="flex-1 overflow-y-auto px-1.5 py-2 space-y-1">
        {visibleProjects.length === 0 ? (
          <div className="px-3 py-8 text-center text-[12px] text-faint">
            {projects.length === 0 ? "등록된 프로젝트가 없습니다." : "일치하는 항목이 없습니다."}
          </div>
        ) : useVirtual ? (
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
                    <ProjectHeaderRow
                      project={item.project}
                      sessions={item.sessions}
                      collapsed={item.collapsed}
                      onToggleCollapse={() => toggleProjectCollapsed(item.project.id)}
                      onNewSession={() => openDraftSession(item.project.id)}
                      onProjectSettings={() => setProjectSettingsId(item.project.id)}
                    />
                  ) : item.kind === "workspace" ? (
                    <div
                      title={item.directory}
                      className="flex items-center gap-1.5 pl-5 pr-2 py-0.5 text-[11px] font-mono text-faint truncate"
                    >
                      <GitBranch size={11} className="shrink-0 text-dim" />
                      <span className="truncate">{item.label}</span>
                    </div>
                  ) : item.kind === "empty" ? (
                    <div className="pl-5 pr-2 py-1 text-[11.5px] text-faint">세션 없음</div>
                  ) : (
                    <div className="pl-3">
                      <SessionItemRow
                        s={item.session}
                        active={focusedKey === item.session.key}
                        pinned={Boolean(pinnedSessions[item.session.key])}
                        providerName={providerMap.get(item.session.provider)?.name ?? item.session.provider}
                        onSelect={() => openSession(item.session.key)}
                        onPin={() => togglePinSession(item.session.key)}
                        onRename={() => { setRenameTarget(item.session); setRenameText(item.session.title); }}
                        onFork={() => void sessionAction(item.session, "fork")}
                        onArchive={() => void sessionAction(item.session, item.session.archived ? "restore" : "archive")}
                        onDelete={() => setDeleteTarget(item.session)}
                      />
                    </div>
                  )}
                </div>
              );
            })}
          </div>
        ) : (
          visibleProjects.map((project) => (
            <ProjectBranch
              key={project.id}
              project={project}
              sessions={filteredSessionsByProject.get(project.id) ?? []}
              collapsed={Boolean(collapsedProjects[project.id])}
              focusedKey={focusedKey}
              pinnedSessions={pinnedSessions}
              providerMap={providerMap}
              onToggleCollapse={() => toggleProjectCollapsed(project.id)}
              onNewSession={() => openDraftSession(project.id)}
              onProjectSettings={() => setProjectSettingsId(project.id)}
              onSelectSession={(key) => openSession(key)}
              onPin={(key) => togglePinSession(key)}
              onRename={(s) => { setRenameTarget(s); setRenameText(s.title); }}
              onFork={(s) => void sessionAction(s, "fork")}
              onArchive={(s) => void sessionAction(s, s.archived ? "restore" : "archive")}
              onDelete={(s) => setDeleteTarget(s)}
            />
          ))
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
            placeholder="새 세션 이름"
            autoFocus
          />
          <div className="flex justify-end gap-2">
            <Button variant="ghost" onClick={() => setRenameTarget(null)}>취소</Button>
            <Button type="submit" variant="primary" disabled={!renameText.trim()}>저장</Button>
          </div>
        </form>
      </Modal>

      {/* Permanent Delete Confirm */}
      <ConfirmDialog
        open={Boolean(deleteTarget)}
        onOpenChange={(open) => { if (!open) setDeleteTarget(null); }}
        title="세션 영구 삭제"
        description={`"${deleteTarget?.title ?? ""}" 세션을 OpenCode에서 영구 삭제합니다. 삭제 후에는 복구할 수 없습니다.`}
        confirmLabel="영구 삭제"
        danger
        requireText={deleteTarget?.title}
        onConfirm={confirmDeleteSession}
      />
    </div>
  );
}

function NavButton({
  active,
  icon,
  label,
  count,
  countAccent,
  onClick,
}: {
  active: boolean;
  icon: React.ReactNode;
  label: string;
  count?: number;
  countAccent?: string;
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
      {count !== undefined && count > 0 && (
        <span className={cn("px-1.5 py-0.5 rounded-full text-[10.5px] font-mono tabular-nums leading-none", countAccent ?? "bg-panel3 text-dim")}>
          {count}
        </span>
      )}
    </button>
  );
}

function ProjectHeaderRow({
  project,
  sessions,
  collapsed,
  onToggleCollapse,
  onNewSession,
  onProjectSettings,
}: {
  project: Project;
  sessions: Session[];
  collapsed: boolean;
  onToggleCollapse: () => void;
  onNewSession: () => void;
  onProjectSettings: () => void;
}) {
  const pendingCount = sessions.reduce((acc, s) => acc + s.attention.permissions + s.attention.questions, 0);
  const runningCount = sessions.filter((s) => isRunningStatus(s.status)).length;
  return (
    <div className="group flex items-center gap-1 px-1.5 h-8 rounded-md hover:bg-panel2/70">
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
      </button>

      {collapsed && pendingCount > 0 && (
        <span
          title={`응답 대기 ${pendingCount}건`}
          className="px-1.5 py-0.5 rounded-full text-[10px] font-mono bg-status-input/20 text-status-input"
        >
          {pendingCount}
        </span>
      )}
      {collapsed && runningCount > 0 && (
        <span className="h-2 w-2 rounded-full bg-status-running ez-living-dot shrink-0" title={`실행 중 ${runningCount}건`} />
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
      </div>
    </div>
  );
}

function SessionItemRow({
  s,
  active,
  pinned,
  providerName,
  onSelect,
  onPin,
  onRename,
  onFork,
  onArchive,
  onDelete,
}: {
  s: Session;
  active: boolean;
  pinned: boolean;
  providerName: string;
  onSelect: () => void;
  onPin: () => void;
  onRename: () => void;
  onFork: () => void;
  onArchive: () => void;
  onDelete: () => void;
}) {
  const meta = statusMeta(s.status, s.offline);
  const pending = s.attention.permissions + s.attention.questions;
  return (
    <div
      className={cn(
        "group/row flex items-center gap-1.5 px-2 py-1.5 rounded-md transition-colors",
        active
          ? "bg-accent/14 text-text border border-accent/35"
          : "text-dim hover:text-text hover:bg-panel2/80 border border-transparent",
      )}
    >
      <button
        type="button"
        onClick={onSelect}
        className="flex items-start gap-2 flex-1 min-w-0 text-left cursor-pointer"
      >
        <span
          className={cn(
            "h-2 w-2 rounded-full mt-1.5 shrink-0",
            meta.dotClass,
            isRunningStatus(s.status) && !s.offline && "ez-living-dot",
          )}
          title={meta.label}
        />
        <span className="min-w-0 flex-1">
          <span className="flex items-center gap-1">
            {pinned && <Pin size={10} className="text-accent shrink-0" />}
            <span className={cn("text-[12.5px] truncate", active ? "font-semibold text-text" : "font-medium")}>
              {s.title || "제목 없는 세션"}
            </span>
          </span>
          <span className="flex items-center gap-1.5 text-[10.5px] text-faint mt-0.5 truncate">
            <span className="font-mono truncate">{providerName}</span>
            {s.updated > 0 && <span>· {formatRelativeTime(s.updated)}</span>}
          </span>
        </span>
      </button>

      {pending > 0 && (
        <span className="px-1.5 py-0.5 rounded-full text-[10px] font-mono bg-status-input/20 text-status-input shrink-0">
          {pending}
        </span>
      )}

      <ActionMenu
        trigger={
          <button
            type="button"
            aria-label={`${s.title} 메뉴`}
            className="h-7 w-7 sm:h-6 sm:w-6 inline-flex items-center justify-center rounded text-faint hover:text-text hover:bg-panel3 sm:opacity-0 sm:group-hover/row:opacity-100 focus:opacity-100 cursor-pointer shrink-0"
          >
            <MoreHorizontal size={13} />
          </button>
        }
        items={[
          {
            label: pinned ? "고정 해제" : "상단 고정",
            icon: <Pin size={13} />,
            onSelect: onPin,
          },
          {
            label: "이름 변경",
            icon: <Pencil size={13} />,
            onSelect: onRename,
          },
          {
            label: "세션 분기",
            icon: <GitFork size={13} />,
            onSelect: onFork,
          },
          {
            label: s.archived ? "보관 해제" : "보관함으로 이동",
            icon: <Archive size={13} />,
            onSelect: onArchive,
          },
          "separator",
          {
            label: "세션 영구 삭제",
            icon: <Trash2 size={13} />,
            danger: true,
            onSelect: onDelete,
          },
        ]}
      />
    </div>
  );
}

function ProjectBranch({
  project,
  sessions,
  collapsed,
  focusedKey,
  pinnedSessions,
  providerMap,
  onToggleCollapse,
  onNewSession,
  onProjectSettings,
  onSelectSession,
  onPin,
  onRename,
  onFork,
  onArchive,
  onDelete,
}: {
  project: Project;
  sessions: Session[];
  collapsed: boolean;
  focusedKey: string;
  pinnedSessions: Record<string, boolean>;
  providerMap: Map<string, { name: string; version: string }>;
  onToggleCollapse: () => void;
  onNewSession: () => void;
  onProjectSettings: () => void;
  onSelectSession: (key: string) => void;
  onPin: (key: string) => void;
  onRename: (s: Session) => void;
  onFork: (s: Session) => void;
  onArchive: (s: Session) => void;
  onDelete: (s: Session) => void;
}) {
  const multiWorkspace = project.workspaces.length > 1;

  const groupedByWorkspace = useMemo(() => {
    const groups = new Map<string, Session[]>();
    for (const ws of project.workspaces) {
      groups.set(ws.id, []);
    }
    for (const s of sessions) {
      const list = groups.get(s.workspace) ?? [];
      list.push(s);
      groups.set(s.workspace, list);
    }
    return groups;
  }, [project.workspaces, sessions]);

  return (
    <div className="space-y-0.5">
      <ProjectHeaderRow
        project={project}
        sessions={sessions}
        collapsed={collapsed}
        onToggleCollapse={onToggleCollapse}
        onNewSession={onNewSession}
        onProjectSettings={onProjectSettings}
      />

      {!collapsed && (
        <div className="pl-3 space-y-1">
          {project.workspaces.map((ws) => {
            const wsSessions = groupedByWorkspace.get(ws.id) ?? [];
            return (
              <div key={ws.id} className="space-y-0.5">
                {multiWorkspace && (
                  <div
                    title={ws.directory}
                    className="flex items-center gap-1.5 px-2 py-0.5 text-[11px] font-mono text-faint truncate"
                  >
                    <GitBranch size={11} className="shrink-0 text-dim" />
                    <span className="truncate">{workspaceLabel(ws, project.name)}</span>
                  </div>
                )}
                {wsSessions.map((s) => (
                  <SessionItemRow
                    key={s.key}
                    s={s}
                    active={focusedKey === s.key}
                    pinned={Boolean(pinnedSessions[s.key])}
                    providerName={providerMap.get(s.provider)?.name ?? s.provider}
                    onSelect={() => onSelectSession(s.key)}
                    onPin={() => onPin(s.key)}
                    onRename={() => onRename(s)}
                    onFork={() => onFork(s)}
                    onArchive={() => onArchive(s)}
                    onDelete={() => onDelete(s)}
                  />
                ))}
              </div>
            );
          })}
          {sessions.length === 0 && (
            <div className="px-2 py-1 text-[11.5px] text-faint">세션 없음</div>
          )}
        </div>
      )}
    </div>
  );
}
