import { memo, useMemo } from "react";
import {
  Activity,
  Bell,
  Gauge,
  LayoutPanelTop,
  MoreHorizontal,
  Folder,
  FolderPlus,
  GitBranch,
  MessageSquarePlus,
  Pin,
  Plus,
  Server,
  Settings2,
  Workflow,
} from "lucide-react";
import { primaryWorkspace } from "../lib/menus/project-menus";
import { buildDashboardSessionMenu, pendingFormCount, placementOf } from "../lib/menus/session-menus";
import { conversationExportActions, conversationExportState } from "../lib/conversation-actions";
import { targetFromPointer, type OpenTarget } from "../lib/pane-layout";
import { getSessionForest, isLiveRunning, pendingOf, runningRoots, type SessionForest } from "../lib/session-forest";
import { hasScopedSurfaces, statusView, type StatusSurface } from "../lib/scoped-surfaces";
import type { Session } from "../lib/types";
import { cn, formatRelativeTime, shortPath, statusMeta, workspaceLabel } from "../lib/utils";
import { useAppStore } from "../store/app-store";
import { useStatusSurface } from "../store/scoped-surfaces";
import { setSessionArchived } from "../store/session-actions";
import { useUI } from "../store/ui-store";
import { sameNameHints } from "../lib/project-names";
import { ActionMenu, ContextMenuArea, type MenuSource } from "../ui/action-menu";
import { useIsDesktop } from "../ui/use-is-desktop";
import { Badge, Button, EmptyState } from "../ui/primitives";
import { AttentionCard } from "./AttentionCard";
import { ScheduleNoticeCard } from "./schedules/ScheduleNoticeCard";
import { PANE_TERMS } from "../lib/pane-terms";
import { clickShortcutLabel } from "../lib/shortcuts";

export const DashboardView = memo(function DashboardView() {
  const projects = useAppStore((s) => s.projects);
  const providers = useAppStore((s) => s.providers);
  const sessions = useAppStore((s) => s.sessions);
  const attention = useAppStore((s) => s.attention);
  // Schedules whose target is gone wait for the user too.
  const notices = useAppStore((s) => s.scheduleNotices);
  const waiting = attention.length + notices.length;
  const scopedSurfaces = useAppStore((s) => hasScopedSurfaces(s.features));

  const mainView = useUI((s) => s.mainView);
  const collection = useUI((s) => s.collection);
  const pinnedSessions = useUI((s) => s.pinnedSessions);
  const openSession = useUI((s) => s.openSession);
  const openDraftSession = useUI((s) => s.openDraftSession);
  const setAddProjectOpen = useUI((s) => s.setAddProjectOpen);
  const setProjectSettingsId = useUI((s) => s.setProjectSettingsId);
  const openProviders = useUI((s) => s.openProviders);
  const openCollection = useUI((s) => s.openCollection);
  const attentionOpen = useUI((s) => s.attentionOpen);
  const layout = useUI((s) => s.layout);
  const moveTabToOtherPane = useUI((s) => s.moveTabToOtherPane);
  const togglePinSession = useUI((s) => s.togglePinSession);
  const editSchedule = useUI((s) => s.editSchedule);
  const isDesktop = useIsDesktop();

  const projectMap = useMemo(() => new Map(projects.map((p) => [p.id, p])), [projects]);
  const providerMap = useMemo(() => new Map(providers.map((p) => [p.id, p])), [providers]);
  const nameHints = useMemo(() => sameNameHints(projects), [projects]);

  // Counts and lists are about root sessions; a root runs when it or one of
  // its sub-agents runs. Request counts stay the real number of requests.
  const forest = useMemo(() => getSessionForest(sessions), [sessions]);
  const activeSessions = useMemo(() => sessions.filter((s) => !s.archived), [sessions]);
  const activeRoots = useMemo(() => forest.roots.filter((s) => !s.archived), [forest]);
  const runningSessions = useMemo(() => runningRoots(forest).filter((s) => !s.archived), [forest]);
  const attentionSessions = useMemo(
    () => activeSessions.filter((s) => s.attention.permissions + s.attention.questions > 0),
    [activeSessions],
  );
  const pinnedList = useMemo(() => activeSessions.filter((s) => pinnedSessions[s.key]), [activeSessions, pinnedSessions]);
  const onlineProviders = useMemo(() => providers.filter((p) => p.lifecycle === "running"), [providers]);

  // The same short menu for a session card and an "응답 필요" row.
  const sessionMenu = (s: Session): MenuSource => () => {
    const parentKey = forest.parentOf.get(s.key);
    return buildDashboardSessionMenu(
      {
        session: s,
        provider: providerMap.get(s.provider),
        providers,
        isChild: Boolean(parentKey),
        parent: parentKey ? forest.byKey.get(parentKey) : undefined,
        pinned: Boolean(pinnedSessions[s.key]),
        childCount: 0,
        childrenExpanded: false,
        subtreeRunning: forest.stats(s.key).running > 0,
        placement: placementOf(layout, forest.rootOf(s.key)),
        splitAvailable: isDesktop,
        forms: pendingFormCount(useAppStore.getState().attention, s.key),
        conversation: conversationExportState(s.key),
      },
      {
        open: () => openSession(s.key),
        openBeside: () => openSession(s.key, "other"),
        moveToOtherPane: () => moveTabToOtherPane(forest.rootOf(s.key)),
        openParent: () => parentKey && openSession(parentKey),
        togglePin: () => togglePinSession(s.key),
        setArchived: (archived) => void setSessionArchived(s, archived),
        conversation: conversationExportActions(s.key, s.storageScope ?? ""),
      },
    );
  };
  const sessionOf = (key: string) => forest.byKey.get(key);

  // Collection mode (Running / Attention / Pinned)
  if (mainView === "collection") {
    const title =
      collection === "running" ? "실행 중인 세션" : collection === "attention" ? "응답 필요" : "고정된 세션";
    const items =
      collection === "running" ? runningSessions : collection === "attention" ? attentionSessions : pinnedList;
    const firstPermissionId = attention.find((a) => a.kind === "permission")?.id ?? "";

    return (
      <div className="h-full overflow-y-auto px-5 py-6 max-w-4xl mx-auto space-y-5">
        <div className="flex items-center justify-between gap-3">
          <div>
            <h1 className="text-[20px] font-bold text-text">{title}</h1>
            <p className="text-[12.5px] text-dim mt-0.5 tabular-nums">
              {collection === "attention" ? `${waiting}건 대기 중` : `${items.length}개 세션`}
            </p>
          </div>
        </div>
        {collection === "attention" ? (
          waiting === 0 ? (
            <EmptyState
              icon={<Bell size={18} />}
              title="응답이 필요한 요청이 없습니다"
              description="에이전트가 권한 승인이나 질문을 보내면 여기에서 바로 승인·거절할 수 있습니다."
              action={
                <Button variant="primary" onClick={() => openDraftSession()}>
                  <Plus size={14} /> 새 세션 시작
                </Button>
              }
            />
          ) : (
            <div className="space-y-3">
              {attention.map((item) => (
                <AttentionRow key={`${item.session}:${item.kind}:${item.id}`} session={sessionOf(item.session)} menu={sessionMenu}>
                  <AttentionCard
                    item={item}
                    hotkeyEnabled={!attentionOpen && item.kind === "permission" && item.id === firstPermissionId}
                    onOpenSession={() => openSession(item.session)}
                  />
                </AttentionRow>
              ))}
              {notices.map((item) => (
                <ScheduleNoticeCard key={item.id} item={item} projects={projects} onEdit={() => editSchedule(item.id)} />
              ))}
            </div>
          )
        ) : items.length === 0 ? (
          <EmptyState
            icon={collection === "running" ? <Activity size={18} /> : <Pin size={18} />}
            title={`${title}이 없습니다`}
            description="새 세션을 시작하거나 사이드바에서 프로젝트를 탐색해 보세요."
            action={
              <Button variant="primary" onClick={() => openDraftSession()}>
                <Plus size={14} /> 새 세션 시작
              </Button>
            }
          />
        ) : (
          <div className="space-y-2">
            {items.map((s) => (
              <SessionRowCard
                key={s.key}
                session={s}
                projectName={projectMap.get(s.project)?.name ?? s.project}
                providerName={providerMap.get(s.provider)?.name ?? s.provider}
                forest={forest}
                menu={sessionMenu(s)}
                onOpen={(target) => openSession(s.key, target)}
              />
            ))}
          </div>
        )}
      </div>
    );
  }

  return (
    <div className="h-full overflow-y-auto px-5 py-6">
      <div className="max-w-4xl mx-auto space-y-6">
        {/* Hero Header */}
        <div className="flex flex-wrap items-center justify-between gap-3">
          <div>
            <h1 className="text-[22px] font-bold text-text tracking-tight">전체 프로젝트</h1>
            <div className="flex flex-wrap items-center gap-2 mt-1 text-[12px] text-dim tabular-nums">
              <span>프로젝트 {projects.length}</span>
              <span>·</span>
              <span>세션 {activeRoots.length}</span>
              <span>·</span>
              <button
                type="button"
                onClick={openProviders}
                className="inline-flex items-center gap-1 hover:text-text cursor-pointer"
              >
                <span className={cn("h-2 w-2 rounded-full", onlineProviders.length > 0 ? "bg-success" : "bg-danger")} />
                <span>Provider {onlineProviders.length}/{providers.length} 실행 중</span>
              </button>
            </div>
          </div>
          <div className="flex items-center gap-2">
            <Button variant="secondary" onClick={() => setAddProjectOpen(true)}>
              <FolderPlus size={14} /> 프로젝트 등록
            </Button>
          </div>
        </div>

        {/* Provider Offline Warning */}
        {onlineProviders.length === 0 && (
          <div className="flex items-center justify-between gap-3 px-4 py-3 rounded-lg bg-warning/10 border border-warning/35 text-[12.5px]">
            <div className="flex items-center gap-2 text-warning">
              <Server size={15} />
              <span>실행 중인 Provider가 없습니다. Provider를 시작하거나 새로 등록하세요.</span>
            </div>
            <Button size="xs" variant="secondary" onClick={openProviders}>
              Provider 관리
            </Button>
          </div>
        )}

        {/* What waits for the user in every Project: the Daemon's status surface. */}
        {scopedSurfaces && <OverviewStatus />}

        {/* Priority Section: Needs Attention (Inline Actionable Cards!) */}
        {waiting > 0 && (
          <section className="space-y-2.5">
            <div className="flex items-center justify-between">
              <h2 className="text-[12.5px] font-semibold uppercase tracking-wider text-status-input flex items-center gap-1.5 tabular-nums">
                <Bell size={13} /> 응답 필요 ({waiting})
              </h2>
              <Button size="xs" variant="ghost" onClick={() => openCollection("attention")}>
                모두 보기
              </Button>
            </div>
            <div className="space-y-2">
              {/* Three in all: the requests first, then the schedules. */}
              {attention.slice(0, 3).map((item) => (
                <AttentionRow key={`${item.session}:${item.kind}:${item.id}`} session={sessionOf(item.session)} menu={sessionMenu}>
                  <AttentionCard item={item} onOpenSession={() => openSession(item.session)} />
                </AttentionRow>
              ))}
              {notices.slice(0, Math.max(0, 3 - attention.length)).map((item) => (
                <ScheduleNoticeCard key={item.id} item={item} projects={projects} onEdit={() => editSchedule(item.id)} />
              ))}
              {waiting > 3 && (
                <button
                  type="button"
                  onClick={() => openCollection("attention")}
                  className="w-full py-2 rounded-lg border border-border bg-panel/60 hover:bg-panel2 text-[12px] text-dim hover:text-text cursor-pointer transition-colors"
                >
                  + {waiting - 3}건 더 보기
                </button>
              )}
            </div>
          </section>
        )}

        {/* Priority Section: Running Now */}
        {runningSessions.length > 0 && (
          <section className="space-y-2.5">
            <h2 className="text-[12.5px] font-semibold uppercase tracking-wider text-status-running flex items-center gap-1.5">
              <Activity size={13} /> 실행 중 ({runningSessions.length})
            </h2>
            <div className="space-y-1.5">
              {runningSessions.map((s) => (
                <SessionRowCard
                  key={s.key}
                  session={s}
                  projectName={projectMap.get(s.project)?.name ?? s.project}
                  providerName={providerMap.get(s.provider)?.name ?? s.provider}
                  forest={forest}
                  menu={sessionMenu(s)}
                  onOpen={(target) => openSession(s.key, target)}
                />
              ))}
            </div>
          </section>
        )}

        {/* Projects Grid */}
        <section className="space-y-2.5">
          <h2 className="text-[12px] font-semibold uppercase tracking-wider text-faint">프로젝트</h2>
          {projects.length === 0 ? (
            <EmptyState
              icon={<Folder size={18} />}
              title="첫 프로젝트를 등록해 보세요"
              description="로컬 Git 저장소나 폴더를 등록하면 여러 에이전트를 동시에 실행할 수 있습니다."
              action={
                <Button variant="primary" onClick={() => setAddProjectOpen(true)}>
                  <FolderPlus size={14} /> 프로젝트 등록
                </Button>
              }
            />
          ) : (
            <div className="grid grid-cols-1 md:grid-cols-2 gap-3">
              {projects.map((p) => {
                const pSessions = activeRoots.filter((s) => s.project === p.id);
                const pRunning = runningSessions.filter((s) => s.project === p.id).length;
                const pPending = activeSessions
                  .filter((s) => s.project === p.id)
                  .reduce((a, s) => a + s.attention.permissions + s.attention.questions, 0);
                const pErrors = pSessions.filter((s) => s.status === "failed").length;
                const lastUpdated = pSessions[0]?.updated;
                const pToolsWorkspace = primaryWorkspace(p);

                return (
                  <div
                    key={p.id}
                    className="rounded-lg bg-panel border border-border hover:border-border2 p-3.5 flex flex-col justify-between gap-3 transition-colors"
                  >
                    <div className="flex items-start justify-between gap-2">
                      <div className="min-w-0">
                        <div className="flex items-center gap-2">
                          <Folder size={15} className="text-folder shrink-0" />
                          <span className="font-semibold text-[14px] text-text truncate">{p.name}</span>
                          {nameHints.has(p.id) && (
                            <span data-name-hint className="text-[12px] font-mono text-dim truncate shrink-[2]" title={p.directory}>
                              {nameHints.get(p.id)}
                            </span>
                          )}
                        </div>
                        <div className="text-[12px] font-mono text-faint mt-1 truncate" title={p.directory}>
                          {shortPath(p.directory)}
                        </div>
                      </div>
                      <div className="flex items-center gap-1 shrink-0">
                        <Button
                          size="xs"
                          variant="ghost"
                          title="프로젝트 설정"
                          onClick={() => setProjectSettingsId(p.id)}
                        >
                          <Settings2 size={13} />
                        </Button>
                        <Button
                          size="xs"
                          variant="secondary"
                          onClick={() => openDraftSession(p.id)}
                          disabled={onlineProviders.length === 0}
                        >
                          <Plus size={12} /> 세션
                        </Button>
                      </div>
                    </div>

                    {/* Worktrees & Active Badges (only non-zero status badges shown!) */}
                    <div className="flex flex-wrap items-center gap-1.5">
                      {p.workspaces.map((ws) => (
                        // A long branch name shortens inside the card; the whole name is the tooltip.
                        <Badge key={ws.id} className="font-mono text-[12px] min-w-0 max-w-full shrink" title={workspaceLabel(ws)}>
                          <GitBranch size={10} className="shrink-0" />
                          <span data-workspace-label className="truncate">{workspaceLabel(ws)}</span>
                        </Badge>
                      ))}
                      {pRunning > 0 && (
                        <Badge className="text-status-running bg-status-running/12 border-status-running/30">
                          실행 {pRunning}
                        </Badge>
                      )}
                      {pPending > 0 && (
                        <Badge className="text-status-input bg-status-input/12 border-status-input/30">
                          응답 대기 {pPending}
                        </Badge>
                      )}
                      {pErrors > 0 && (
                        <Badge className="text-danger bg-danger/12 border-danger/30">
                          오류 {pErrors}
                        </Badge>
                      )}
                      {scopedSurfaces && <ProjectPanelStatus project={p.id} workspace={pToolsWorkspace?.id} />}
                      <span className="ml-auto text-[12px] text-faint tabular-nums">
                        세션 {pSessions.length}{lastUpdated ? ` · ${formatRelativeTime(lastUpdated)}` : ""}
                      </span>
                    </div>
                  </div>
                );
              })}
            </div>
          )}
        </section>

        {/* Recent Sessions (hidden when 0 projects to avoid double EmptyState stack) */}
        {projects.length > 0 && (
          <section className="space-y-2.5">
            <h2 className="text-[12px] font-semibold uppercase tracking-wider text-faint">최근 세션</h2>
            {activeRoots.length === 0 ? (
              <EmptyState
                icon={<MessageSquarePlus size={18} />}
                title="첫 세션을 시작해 보세요"
                description="프롬프트를 바로 입력해 코드 분석, 수정, 리뷰 세션을 즉시 시작할 수 있습니다."
                action={
                  <Button variant="primary" onClick={() => openDraftSession()} disabled={onlineProviders.length === 0}>
                    <Plus size={14} /> 새 세션 시작
                  </Button>
                }
              />
            ) : (
              <div className="space-y-1.5">
                {activeRoots.slice(0, 10).map((s) => (
                  <SessionRowCard
                    key={s.key}
                    session={s}
                    projectName={projectMap.get(s.project)?.name ?? s.project}
                    providerName={providerMap.get(s.provider)?.name ?? s.provider}
                    forest={forest}
                    menu={sessionMenu(s)}
                    onOpen={(target) => openSession(s.key, target)}
                  />
                ))}
              </div>
            )}
          </section>
        )}
      </div>
    </div>
  );
});

// Both subscribe to the same keyed query. A status refresh should only
// render its card and counts, without rebuilding all the session menus.
function OverviewStatus() {
  const status = useStatusSurface(true);
  const openSession = useUI((s) => s.openSession);
  if (!status.data) return null;
  return <StatusCard status={status.data} stale={status.error !== undefined} onOpen={(key) => openSession(key)} />;
}

function ProjectPanelStatus({ project, workspace }: { project: string; workspace?: string }) {
  const panels = useStatusSurface(true).data?.projects[project];
  const openToolFor = useUI((s) => s.openToolFor);
  if (!panels) return null;
  return (
    <>
      {panels.surfaces > 0 && workspace && (
        <button
          type="button"
          data-project-surfaces={panels.surfaces}
          onClick={() => openToolFor(project, workspace, "surfaces")}
          title="프로젝트·작업 경로 Surface 보기"
          className="cursor-pointer"
        >
          <Badge className="hover:border-border2">
            <LayoutPanelTop size={10} /> Surface {panels.surfaces}
          </Badge>
        </button>
      )}
      {panels.pending > 0 && (
        <span data-project-forms={panels.pending}>
          <Badge className="text-status-input bg-status-input/12 border-status-input/30">
            입력 대기 {panels.pending}
          </Badge>
        </span>
      )}
    </>
  );
}

/**
 * The app's status surface: what waits for an answer in every Project
 * (permission requests, questions, generated forms) and the sessions whose
 * requests could not be confirmed. A row opens its session.
 */
export function StatusCard({ status, stale, onOpen }: { status: StatusSurface; stale: boolean; onOpen: (session: string) => void }) {
  const { counts, rows } = statusView(status);
  return (
    <section data-status-surface className="space-y-2.5">
      <h2 className="text-[12.5px] font-semibold uppercase tracking-wider text-faint flex items-center gap-1.5">
        <Gauge size={13} /> {status.document.title}
      </h2>
      <div className="grid grid-cols-2 sm:grid-cols-4 gap-2">
        {counts.map((count) => (
          <div key={count.label} data-status-count={count.label} className="rounded-lg bg-panel border border-border px-3 py-2">
            <div className="text-[12px] text-dim">{count.label}</div>
            <div className={cn("text-[18px] font-bold font-mono tabular-nums", count.text === "0" ? "text-faint" : "text-text")}>{count.text}</div>
          </div>
        ))}
      </div>
      {rows.length > 0 && (
        <div className="rounded-lg border border-border bg-panel divide-y divide-border overflow-hidden">
          {rows.map(({ block, session }, index) =>
            session ? (
              <button
                key={session}
                type="button"
                data-status-row={session}
                onClick={() => onOpen(session)}
                className="w-full flex items-center justify-between gap-3 px-3 py-2 text-left hover:bg-panel2 cursor-pointer"
              >
                <span className="text-[12.5px] text-text truncate">{block.label}</span>
                <span className="text-[12px] text-dim truncate shrink-0 max-w-[55%]">{block.text}</span>
              </button>
            ) : (
              <div key={`rest-${index}`} className="px-3 py-2 text-[12px] text-dim">
                {block.label} · {block.text}
              </div>
            ),
          )}
        </div>
      )}
      {stale && <p className="text-[12px] text-warning">상태를 새로 읽지 못했습니다. 표시된 수가 오래되었을 수 있습니다.</p>}
    </section>
  );
}

function SessionRowCard({
  session,
  projectName,
  providerName,
  forest,
  menu,
  onOpen,
}: {
  session: Session;
  projectName: string;
  providerName: string;
  forest: SessionForest;
  menu: MenuSource;
  onOpen: (target?: OpenTarget) => void;
}) {
  const meta = statusMeta(session.status);
  const sub = forest.stats(session.key);
  const pending = pendingOf(session) + sub.pending;
  const parentKey = forest.parentOf.get(session.key);
  const parent = parentKey ? forest.byKey.get(parentKey) : undefined;
  const running = isLiveRunning(session) || sub.running > 0;
  // A root listed as running because of its sub-agents says so instead of
  // showing its own idle/done state.
  const badge = !isLiveRunning(session) && sub.running > 0
    ? { label: "서브에이전트 실행 중", badgeClass: statusMeta("running").badgeClass }
    : meta;

  return (
    <ContextMenuArea items={menu} header={session.title || "제목 없는 세션"}>
    <div className="group/card w-full flex items-center rounded-lg bg-panel border border-border hover:border-border2 hover:bg-panel2/60 data-[state=open]:border-accent/55 data-[state=open]:bg-panel2 has-[[data-state=open]]:border-accent/55 transition-colors">
    <button
      type="button"
      onClick={(e) => onOpen(targetFromPointer(e))}
      onAuxClick={(e) => {
        if (e.button === 1) onOpen("other");
      }}
      title={`${clickShortcutLabel()}: ${PANE_TERMS.openBeside}`}
      className="flex-1 min-w-0 flex items-center gap-3 pl-3.5 pr-2 py-2.5 text-left cursor-pointer rounded-lg"
    >
      <span className={cn("h-2 w-2 rounded-full shrink-0", running ? "bg-status-running ez-living-dot" : meta.dotClass)} />
      <div className="min-w-0 flex-1">
        <div className="text-[13px] font-medium text-text truncate">
          {parent && <span className="text-dim font-normal">{parent.title || "제목 없는 세션"} › 서브에이전트 · </span>}
          {session.title || "제목 없는 세션"}
        </div>
        <div className="flex flex-wrap items-center gap-1.5 text-[12px] text-faint mt-0.5">
          <span className="text-dim">{projectName}</span>
          <span>·</span>
          <span className="font-mono">{providerName}</span>
          {session.model && (
            <>
              <span>·</span>
              <span className="font-mono truncate max-w-[200px]">{session.model}</span>
            </>
          )}
          {sub.count > 0 && (
            <>
              <span>·</span>
              <span className={cn("inline-flex items-center gap-1", sub.running > 0 && "text-status-running")}>
                <Workflow size={11} />
                {sub.running > 0 ? `서브에이전트 ${sub.count}개 중 ${sub.running}개 실행` : `서브에이전트 ${sub.count}`}
              </span>
            </>
          )}
        </div>
      </div>
      <div className="flex items-center gap-2 shrink-0">
        {pending > 0 && (
          <Badge className="text-status-input bg-status-input/12 border-status-input/30">
            응답 {pending}
          </Badge>
        )}
        <Badge className={badge.badgeClass}>{badge.label}</Badge>
        {session.updated > 0 && (
          <span className="text-[12px] text-faint hidden sm:inline">{formatRelativeTime(session.updated)}</span>
        )}
      </div>
    </button>
    <ActionMenu
      items={menu}
      header={session.title || "제목 없는 세션"}
      trigger={
        <button
          type="button"
          aria-label={`${session.title || "제목 없는 세션"} 메뉴`}
          className="mr-1.5 h-7 w-7 pointer-coarse:h-9 pointer-coarse:w-9 inline-flex items-center justify-center rounded text-faint hover:text-text hover:bg-panel3 cursor-pointer shrink-0 pointer-fine:opacity-0 pointer-fine:group-hover/card:opacity-100 focus-visible:opacity-100 data-[state=open]:opacity-100"
        >
          <MoreHorizontal size={14} />
        </button>
      }
    />
    </div>
    </ContextMenuArea>
  );
}

/**
 * Wraps an "응답 필요" card so the session it belongs to has its menu. The
 * wrapper is always rendered: swapping it in later would remount the card and
 * drop an answer being typed. Touch gets a visible "…" beside the card.
 */
function AttentionRow({ session, menu, children }: { session?: Session; menu: (s: Session) => MenuSource; children: React.ReactNode }) {
  const title = session?.title || "제목 없는 세션";
  const items = session ? menu(session) : [];
  return (
    <ContextMenuArea items={items} header={title} disabled={!session}>
      <div className="flex items-start gap-1 rounded-lg data-[state=open]:ring-1 data-[state=open]:ring-accent/55">
        <div className="flex-1 min-w-0">{children}</div>
        {session && (
          <span className="pointer-fine:hidden shrink-0 pt-1">
            <ActionMenu
              items={items}
              header={title}
              trigger={
                <button type="button" aria-label={`${title} 메뉴`} className="h-9 w-9 inline-flex items-center justify-center rounded text-faint hover:text-text hover:bg-panel3 cursor-pointer">
                  <MoreHorizontal size={14} />
                </button>
              }
            />
          </span>
        )}
      </div>
    </ContextMenuArea>
  );
}
