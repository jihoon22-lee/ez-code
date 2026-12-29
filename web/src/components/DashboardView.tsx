import { lazy, memo, Suspense, useEffect, useMemo, useState } from "react";
import { Activity, Bell, CircleCheck, Folder, FolderPlus, GitBranch, LayoutPanelTop, MessageSquarePlus, Pin, Plus, Server, Settings2, Sparkles } from "lucide-react";
import { primaryWorkspace } from "../lib/menus/project-menus";
import { GROUP_LABEL, type ProgressGroup } from "../lib/progress";
import { sameNameHints } from "../lib/project-names";
import { hasScopedSurfaces } from "../lib/scoped-surfaces";
import type { ListedSession } from "../lib/session-list";
import type { AttentionItem, Project } from "../lib/types";
import { cn, shortPath, workspaceLabel } from "../lib/utils";
import { useT } from "../lib/use-t";
import { useAppStore } from "../store/app-store";
import { isNews, useProgressGroups, useProgressStore } from "../store/progress";
import { seeEnds } from "../store/progress-seen";
import { useActiveRoots, useRequests } from "../store/session-lists";
import { useStatusSurface } from "../store/scoped-surfaces";
import { useUI } from "../store/ui-store";
import { Ago } from "../ui/elapsed";
import { Badge, Button, EmptyState } from "../ui/primitives";
import { AttentionCard } from "./AttentionCard";
import { Heading, MoreRows } from "./overview-parts";
import { GroupCount } from "./SessionProgress";
import { TransferRow } from "./TransferRow";
import { FormRows, RequestRow, RowBox, SessionRow, UNTITLED, usePlaceOf } from "./SessionRow";
import { ScheduleNoticeCard } from "./schedules/ScheduleNoticeCard";
import { OverviewTasks } from "./work/OverviewTasks";

const OnboardingWizard = lazy(() =>
  import("./modals/OnboardingWizard").then((m) => ({ default: m.OnboardingWizard })),
);

/** Rows of a group the overview shows before "모두 보기". Work in progress is shown whole. */
const GROUP_ROWS = 5;
const RECENT_ROWS = 8;
/** Requests answerable right on the overview. */
const REQUEST_CARDS = 3;

export const DashboardView = memo(function DashboardView() {
  const collection = useUI((s) => (s.mainView === "collection" ? s.collection : null));
  return (
    <div className="h-full overflow-y-auto px-5 py-6">
      <div className="max-w-4xl mx-auto space-y-6">{collection ? <Collection kind={collection} /> : <Overview />}</div>
    </div>
  );
});

function Overview() {
  const projects = useAppStore((s) => s.projects);
  const online = useAppStore((s) => s.providers.filter((p) => p.lifecycle === "running").length);
  const registered = useAppStore((s) => s.providers.length);
  const setAddProjectOpen = useUI((s) => s.setAddProjectOpen);
  const openProviders = useUI((s) => s.openProviders);
  const openDraftSession = useUI((s) => s.openDraftSession);
  const roots = useActiveRoots();
  const groups = useProgressGroups(roots);
  const placeOf = usePlaceOf();
  const { t } = useT();

  const [onboardingOpen, setOnboardingOpen] = useState(false);

  // What is in a group is not told again below.
  const told = useMemo(() => new Set(groups.flatMap((g) => g.sessions.map((s) => s.key))), [groups]);
  const resting = useMemo(() => roots.filter((s) => !told.has(s.key)).slice(0, RECENT_ROWS), [roots, told]);

  return (
    <>
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div>
          <h1 className="text-[22px] font-bold text-text tracking-tight">{t("overview.title")}</h1>
          <div className="flex flex-wrap items-center gap-x-3 gap-y-1 mt-1 text-[12.5px] text-dim tabular-nums">
            <span>{t("overview.projectsCount", { count: projects.length })}</span>
            <span>{t("overview.sessionsCount", { count: roots.length })}</span>
            <button type="button" onClick={openProviders} className="inline-flex items-center gap-1.5 hover:text-text cursor-pointer">
              <span className={cn("h-2 w-2 rounded-full", online > 0 ? "bg-success" : "bg-danger")} />
              <span>
                {t("overview.providersRunning", { online, registered })}
              </span>
            </button>
          </div>
        </div>
        <Button variant="secondary" onClick={() => setAddProjectOpen(true)}>
          <FolderPlus size={14} /> {t("overview.addProject")}
        </Button>
      </div>

      {(projects.length === 0 || online === 0) && (
        <div className="flex flex-wrap items-center justify-between gap-3 px-4 py-3 rounded-lg bg-accent/10 border border-accent/30 text-[12.5px]">
          <div className="flex items-center gap-2 text-text">
            <Sparkles size={15} className="text-accent shrink-0" />
            <span>{t("overview.onboardingBanner")}</span>
          </div>
          <Button size="xs" variant="primary" onClick={() => setOnboardingOpen(true)}>
            {t("overview.onboardingStart")}
          </Button>
        </div>
      )}
      {onboardingOpen && (
        <Suspense fallback={null}>
          <OnboardingWizard open={onboardingOpen} onOpenChange={setOnboardingOpen} />
        </Suspense>
      )}

      {online === 0 && (
        <div className="flex items-center justify-between gap-3 px-4 py-3 rounded-lg bg-warning/10 border border-warning/35 text-[12.5px]">
          <div className="flex items-center gap-2 text-warning">
            <Server size={15} />
            <span>{t("overview.noProviders")}</span>
          </div>
          <Button size="xs" variant="secondary" onClick={openProviders}>
            {t("overview.manageProviders")}
          </Button>
        </div>
      )}

      <Unconfirmed />
      <RequestGroup placeOf={placeOf} />
      {groups.map((group) =>
        group.id === "reply" ? null : <SessionGroup key={group.id} id={group.id} sessions={group.sessions} placeOf={placeOf} limit={group.id === "working" ? Infinity : GROUP_ROWS} />,
      )}

      <OverviewTasks told={told} />

      <section className="space-y-2">
        <Heading label={t("overview.projectsHeading")} />
        {projects.length === 0 ? (
          <EmptyState
            icon={<Folder size={18} />}
            title={t("overview.emptyProjectsTitle")}
            description={t("overview.emptyProjectsDesc")}
            action={
              <Button variant="primary" onClick={() => setAddProjectOpen(true)}>
                <FolderPlus size={14} /> {t("overview.addProject")}
              </Button>
            }
          />
        ) : (
          <ProjectCards roots={roots} canStart={online > 0} />
        )}
      </section>

      {/* Without a Project one empty state is enough. */}
      {projects.length > 0 && (roots.length === 0 || resting.length > 0) && (
        <section className="space-y-2">
          <Heading label={t("overview.recentSessions")} />
          {roots.length === 0 ? (
            <EmptyState
              icon={<MessageSquarePlus size={18} />}
              title={t("overview.emptySessionsTitle")}
              description={t("overview.emptySessionsDesc")}
              action={
                <Button variant="primary" onClick={() => openDraftSession()} disabled={online === 0}>
                  <Plus size={14} /> {t("overview.startSession")}
                </Button>
              }
            />
          ) : (
            <RowBox>
              {resting.map((s) => (
                <SessionRow key={s.key} sessionKey={s.key} place={placeOf(s)} />
              ))}
            </RowBox>
          )}
        </section>
      )}
    </>
  );
}

/** One state's sessions. */
function SessionGroup({
  id,
  sessions,
  placeOf,
  limit = Infinity,
}: {
  id: ProgressGroup;
  sessions: ListedSession[];
  placeOf: (s: ListedSession) => string;
  limit?: number;
}) {
  const openCollection = useUI((s) => s.openCollection);
  const ended = id === "failed" || id === "done";
  // A preparation that failed is not over by a look at it.
  const unseen = useProgressStore((s) => ended && sessions.some(({ key }) => s.summaries[key] && isNews(s.summaries[key])));
  const rest = sessions.length - limit;
  return (
    <section data-progress-group={id} className="space-y-2">
      <Heading
        label={GROUP_LABEL[id]}
        count={sessions.length}
        action={
          unseen && (
            <Button size="xs" variant="ghost" onClick={() => seeEnds(sessions.map((s) => s.key))}>
              모두 확인
            </Button>
          )
        }
      />
      <RowBox>
        {sessions.slice(0, limit).map((s) => (
          <SessionRow key={s.key} sessionKey={s.key} place={placeOf(s)} />
        ))}
        {rest > 0 && <MoreRows rest={rest} onClick={() => openCollection(ended ? "review" : "running")} />}
      </RowBox>
    </section>
  );
}

const requestKey = (item: AttentionItem) => `${item.session}:${item.kind}:${item.id}`;

function RequestGroup({ placeOf }: { placeOf: (s: ListedSession) => string }) {
  const { attention, notices, transfers, forms, count } = useRequests();
  const projects = useAppStore((s) => s.projects);
  const openSession = useUI((s) => s.openSession);
  const openCollection = useUI((s) => s.openCollection);
  const editSchedule = useUI((s) => s.editSchedule);
  if (count === 0) return null;
  // The requests first, then the schedules; the forms are one line each.
  const cards = attention.slice(0, REQUEST_CARDS);
  const shownTransfers = transfers.slice(0, REQUEST_CARDS - cards.length);
  const shownNotices = notices.slice(0, REQUEST_CARDS - cards.length - shownTransfers.length);
  const rest = attention.length + notices.length + transfers.length - cards.length - shownNotices.length - shownTransfers.length;
  return (
    <section data-progress-group="reply" className="space-y-2">
      <Heading
        label={GROUP_LABEL.reply}
        count={count}
        action={
          <Button size="xs" variant="ghost" onClick={() => openCollection("attention")}>
            모두 보기
          </Button>
        }
      />
      {cards.map((item) => (
        <RequestRow key={requestKey(item)} sessionKey={item.session}>
          <AttentionCard item={item} onOpenSession={() => openSession(item.session)} />
        </RequestRow>
      ))}
      {shownTransfers.map((item) => <TransferRow key={item.id} item={item} />)}
      {shownNotices.map((item) => (
        <ScheduleNoticeCard key={item.id} item={item} projects={projects} onEdit={() => editSchedule(item.id)} />
      ))}
      {rest > 0 && (
        <button
          type="button"
          onClick={() => openCollection("attention")}
          className="w-full py-2 rounded-lg border border-border bg-panel/60 hover:bg-panel2 text-[12.5px] text-dim hover:text-text cursor-pointer transition-colors"
        >
          {rest}건 더 보기
        </button>
      )}
      <FormRows keys={forms} placeOf={placeOf} />
    </section>
  );
}

/** How long requests may stay unread before the page says so: a Provider that just started takes a moment. */
const UNCONFIRMED_AFTER_MS = 5000;

/** Sessions whose requests could not be read. One of them may wait for the user without showing above. */
function Unconfirmed() {
  const keys = useAppStore((s) => s.sessions.filter((x) => !x.archived && !x.attention.known).map((x) => x.key).join("\n"));
  const names = useAppStore((s) =>
    keys.split("\n").slice(0, 3).map((key) => s.sessionsByKey[key]?.title || UNTITLED).join(", "),
  );
  const any = keys !== "";
  const [late, setLate] = useState(false);
  useEffect(() => {
    setLate(false);
    if (!any) return;
    const timer = window.setTimeout(() => setLate(true), UNCONFIRMED_AFTER_MS);
    return () => window.clearTimeout(timer);
  }, [any]);
  if (!any || !late) return null;
  const count = keys.split("\n").length;
  return (
    <p data-unconfirmed-sessions={count} className="text-[12.5px] text-dim">
      <span className="text-text">세션 {count}개의 요청 상태를 확인하지 못했습니다.</span> 승인이나 질문이 있어도 보이지 않을 수 있습니다: {names}
      {count > 3 && ` 외 ${count - 3}개`}
    </p>
  );
}

function Collection({ kind }: { kind: "running" | "attention" | "review" | "pinned" }) {
  const roots = useActiveRoots();
  const groups = useProgressGroups(roots);
  const placeOf = usePlaceOf();
  if (kind === "attention") return <Requests placeOf={placeOf} />;
  if (kind === "pinned") return <PinnedSessions placeOf={placeOf} />;
  const wanted: ProgressGroup[] = kind === "running" ? ["working", "waiting"] : ["failed", "done"];
  const shown = groups.filter((g) => wanted.includes(g.id));
  const count = shown.reduce((n, g) => n + g.sessions.length, 0);
  return (
    <>
      <CollectionTitle title={kind === "running" ? GROUP_LABEL.working : "확인할 세션"} detail={`${count}개 세션`} />
      {shown.map((group) => (
        <SessionGroup key={group.id} id={group.id} sessions={group.sessions} placeOf={placeOf} />
      ))}
      {count === 0 &&
        (kind === "running" ? (
          <EmptyState icon={<Activity size={18} />} title="작업 중인 세션이 없습니다" description="새 세션을 시작하거나 사이드바에서 프로젝트를 탐색해 보세요." action={<NewSession />} />
        ) : (
          <EmptyState icon={<CircleCheck size={18} />} title="확인할 세션이 없습니다" description="작업이 끝나거나 실패한 세션이 여기에 남고, 대화를 열어 보면 사라집니다." />
        ))}
    </>
  );
}

function CollectionTitle({ title, detail }: { title: string; detail: string }) {
  return (
    <div>
      <h1 className="text-[20px] font-bold text-text">{title}</h1>
      <p className="text-[12.5px] text-dim mt-0.5 tabular-nums">{detail}</p>
    </div>
  );
}

function NewSession() {
  const openDraftSession = useUI((s) => s.openDraftSession);
  return (
    <Button variant="primary" onClick={() => openDraftSession()}>
      <Plus size={14} /> 새 세션 시작
    </Button>
  );
}

function Requests({ placeOf }: { placeOf: (s: ListedSession) => string }) {
  const { attention, notices, transfers, forms, count } = useRequests();
  const projects = useAppStore((s) => s.projects);
  const openSession = useUI((s) => s.openSession);
  const editSchedule = useUI((s) => s.editSchedule);
  const attentionOpen = useUI((s) => s.attentionOpen);
  const firstPermission = attention.find((a) => a.kind === "permission")?.id;
  return (
    <>
      <CollectionTitle title={GROUP_LABEL.reply} detail={`${count}건 대기 중`} />
      {count === 0 ? (
        <EmptyState
          icon={<Bell size={18} />}
          title="응답이 필요한 요청이 없습니다"
          description="에이전트가 권한 승인이나 질문을 보내면 여기에서 바로 승인·거절할 수 있습니다."
          action={<NewSession />}
        />
      ) : (
        <div className="space-y-3">
          {attention.map((item) => (
            <RequestRow key={requestKey(item)} sessionKey={item.session}>
              <AttentionCard
                item={item}
                hotkeyEnabled={!attentionOpen && item.kind === "permission" && item.id === firstPermission}
                onOpenSession={() => openSession(item.session)}
              />
            </RequestRow>
          ))}
          {transfers.map((item) => <TransferRow key={item.id} item={item} />)}
          {notices.map((item) => (
            <ScheduleNoticeCard key={item.id} item={item} projects={projects} onEdit={() => editSchedule(item.id)} />
          ))}
          <FormRows keys={forms} placeOf={placeOf} />
        </div>
      )}
    </>
  );
}

function PinnedSessions({ placeOf }: { placeOf: (s: ListedSession) => string }) {
  const listed = useAppStore((s) => s.listed);
  const pinnedSessions = useUI((s) => s.pinnedSessions);
  const pinned = useMemo(() => listed.filter((s) => !s.archived && pinnedSessions[s.key]), [listed, pinnedSessions]);
  return (
    <>
      <CollectionTitle title="고정된 세션" detail={`${pinned.length}개 세션`} />
      {pinned.length === 0 ? (
        <EmptyState icon={<Pin size={18} />} title="고정된 세션이 없습니다" description="세션 메뉴의 ‘상단 고정’으로 자주 여는 세션을 모아 두세요." action={<NewSession />} />
      ) : (
        <RowBox>
          {pinned.map((s) => (
            <SessionRow key={s.key} sessionKey={s.key} place={placeOf(s)} />
          ))}
        </RowBox>
      )}
    </>
  );
}

/** The groups a Project's card counts, in the order of the overview. */
const COUNTED = ["reply", "failed", "working", "done"] as const;

function ProjectCards({ roots, canStart }: { roots: ListedSession[]; canStart: boolean }) {
  const projects = useAppStore((s) => s.projects);
  const places = useProgressStore((s) => s.places);
  const hints = useMemo(() => sameNameHints(projects), [projects]);
  const byProject = useMemo(() => {
    const map = new Map<string, { sessions: number; updated: number; counts: Record<string, number> }>();
    for (const s of roots) {
      let at = map.get(s.project);
      if (!at) map.set(s.project, (at = { sessions: 0, updated: 0, counts: {} }));
      at.sessions++;
      at.updated = Math.max(at.updated, s.updated);
      const group = places[s.key]?.group;
      if (group) at.counts[group] = (at.counts[group] ?? 0) + 1;
    }
    return map;
  }, [roots, places]);
  return (
    <div className="grid grid-cols-1 md:grid-cols-2 gap-3">
      {projects.map((project) => {
        const of = byProject.get(project.id);
        return (
          <ProjectCard
            key={project.id}
            project={project}
            hint={hints.get(project.id)}
            canStart={canStart}
            sessions={of?.sessions ?? 0}
            updated={of?.updated ?? 0}
            counts={COUNTED.map((group) => of?.counts[group] ?? 0).join(",")}
          />
        );
      })}
    </div>
  );
}

const ProjectCard = memo(function ProjectCard({
  project: p,
  hint,
  canStart,
  sessions,
  updated,
  counts,
}: {
  project: Project;
  hint?: string;
  canStart: boolean;
  sessions: number;
  updated: number;
  /** Sessions per group of COUNTED, comma-separated: a value that compares as equal. */
  counts: string;
}) {
  const scopedSurfaces = useAppStore((s) => hasScopedSurfaces(s.features));
  const setProjectSettingsId = useUI((s) => s.setProjectSettingsId);
  const openDraftSession = useUI((s) => s.openDraftSession);
  const toolsWorkspace = primaryWorkspace(p);
  const perGroup = counts.split(",").map(Number);
  return (
    <div className="rounded-lg bg-panel border border-border hover:border-border2 p-3.5 flex flex-col justify-between gap-3 transition-colors">
      <div className="flex items-start justify-between gap-2">
        <div className="min-w-0">
          <div className="flex items-center gap-2">
            <Folder size={15} className="text-folder shrink-0" />
            <span className="font-semibold text-[14px] text-text truncate">{p.name}</span>
            {hint !== undefined && (
              <span data-name-hint className="text-[12px] font-mono text-dim truncate shrink-[2]" title={p.directory}>
                {hint}
              </span>
            )}
          </div>
          <div className="text-[12px] font-mono text-faint mt-1 truncate" title={p.directory}>
            {shortPath(p.directory)}
          </div>
        </div>
        <div className="flex items-center gap-1 shrink-0">
          <Button size="xs" variant="ghost" title="프로젝트 설정" onClick={() => setProjectSettingsId(p.id)}>
            <Settings2 size={13} />
          </Button>
          <Button size="xs" variant="secondary" onClick={() => openDraftSession(p.id)} disabled={!canStart}>
            <Plus size={12} /> 세션
          </Button>
        </div>
      </div>

      <div className="flex flex-wrap items-center gap-1.5">
        {p.workspaces.map((ws) => (
          // A long branch name shortens inside the card; the whole name is the tooltip.
          <Badge key={ws.id} className="font-mono text-[12px] min-w-0 max-w-full shrink" title={workspaceLabel(ws)}>
            <GitBranch size={10} className="shrink-0" />
            <span data-workspace-label className="truncate">{workspaceLabel(ws)}</span>
          </Badge>
        ))}
        {scopedSurfaces && <ProjectPanelStatus project={p.id} workspace={toolsWorkspace?.id} />}
      </div>
      <div className="flex flex-wrap items-center gap-x-3 gap-y-1 text-[12.5px] text-dim tabular-nums">
        {COUNTED.map((group, i) => perGroup[i] > 0 && <GroupCount key={group} group={group} count={perGroup[i]} />)}
        <span className="ml-auto text-[12px] text-faint">
          세션 {sessions}
          {updated > 0 && <>, <Ago at={updated} /></>}
        </span>
      </div>
    </div>
  );
});

/** A Project's panels and its forms that wait, as the Daemon counts them. */
function ProjectPanelStatus({ project, workspace }: { project: string; workspace?: string }) {
  const panels = useStatusSurface().data?.projects[project];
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
          <Badge className="text-status-input bg-status-input/12 border-status-input/30">입력 대기 {panels.pending}</Badge>
        </span>
      )}
    </>
  );
}
