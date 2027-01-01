import { AlertTriangle, ChevronRight, RefreshCw, Stethoscope } from "lucide-react";
import { lazy, Suspense, useState, type ReactNode } from "react";
import {
  catalogLabel,
  crashKindLabel,
  daemonNow,
  filterEvents,
  levelLabel,
  lifecycleLabel,
  queueCounts,
  roleLabel,
  sessionCounts,
  supervisorNote,
  supervisorReason,
  timeAgo,
  type CountPart,
  type CrashRecord,
  type Diagnostics,
  type DiagnosticsEvent,
  type DiagnosticsHealth,
  type DiagnosticsProvider,
  type LevelFilter,
} from "../../lib/diagnostics";
import { hasNativeEventCounts, hasStoreStatus } from "../../lib/diagnostics-features";
import { distributionNotice, noticeToneClass } from "../../lib/provider-distribution";
import type { Provider } from "../../lib/types";
import { cn } from "../../lib/utils";
import { useAppStore } from "../../store/app-store";
import { useUI } from "../../store/ui-store";
import { Badge, Button, EmptyState, IconButton } from "../../ui/primitives";
import { useElementWidth } from "../../ui/charts/use-width";
import { useIsDesktop } from "../../ui/use-is-desktop";
import { useKeptScroll } from "../use-kept-scroll";
import { Segmented } from "../usage/controls";
import { Field, Section, toneOfLevel, toneOfLifecycle, Until, When } from "./parts";
import { NativeEventsSection } from "./NativeEventsSection";
import { StoreSection } from "./StoreSection";
import { TelemetrySection } from "./TelemetrySection";
import { diagnosticsLoader, useDiagnostics, useNow } from "./use-diagnostics";

const ProviderCompatibilityModal = lazy(() => import("../modals/ProviderCompatibilityModal"));

/** A supervisor that wrote nothing for this long has probably stopped (it writes every 5 s). */
const SUPERVISOR_STALE_MS = 60_000;

const LEVEL_FILTERS: { id: LevelFilter; label: string }[] = [
  { id: "all", label: "전체" },
  { id: "warn", label: "경고 이상" },
  { id: "error", label: "오류" },
];

function partsText(parts: CountPart[]): string {
  return parts.map((p) => `${p.label} ${p.count.toLocaleString("ko-KR")}`).join(" · ");
}

function count(n: number | undefined): string {
  return (n ?? 0).toLocaleString("ko-KR");
}

export function DiagnosticsView() {
  const features = useAppStore((s) => s.features);
  const openOverview = useUI((s) => s.openOverview);
  const { data, receivedAt, loading, error, unsupported } = useDiagnostics();
  const now = useNow();
  const isDesktop = useIsDesktop();
  const seen = Math.max(now, receivedAt);
  // Every time in the answer is the Daemon's; compare them with its clock.
  const daemonClock = daemonNow(seen, data?.generatedAt, receivedAt);
  const retry = () => void diagnosticsLoader.reload();

  let body: ReactNode;
  if (unsupported) {
    body = (
      <div className="rounded-xl border border-border bg-panel">
        <EmptyState
          icon={<Stethoscope size={18} />}
          title="이 Daemon은 진단 화면을 지원하지 않습니다"
          description="실행 중인 작업이 끝난 뒤 Daemon을 업데이트하면 진단 정보를 볼 수 있습니다."
          action={
            <Button variant="primary" onClick={openOverview}>
              전체 프로젝트로 이동
            </Button>
          }
        />
      </div>
    );
  } else if (!data) {
    body = error ? (
      <div className="rounded-xl border border-border bg-panel">
        <EmptyState
          icon={<AlertTriangle size={18} />}
          title="진단 정보를 불러오지 못했습니다"
          description={error}
          action={
            <Button variant="primary" onClick={retry} disabled={loading}>
              <RefreshCw size={13} /> 다시 시도
            </Button>
          }
        />
      </div>
    ) : (
      <div className="flex h-[320px] items-center justify-center rounded-xl border border-border bg-panel text-[12.5px] text-faint" role="status">
        진단 정보를 불러오는 중…
      </div>
    );
  } else {
    body = (
      <div className="space-y-4">
        {error && (
          <div
            className="flex flex-wrap items-center justify-between gap-2 rounded-lg border border-warning/35 bg-warning/10 px-3 py-2 text-[12px] text-warning"
            role="alert"
          >
            <span className="min-w-0 break-words">
              새로 읽지 못해 {timeAgo(receivedAt, seen)} 받은 결과를 표시합니다. {error}
            </span>
            <Button size="xs" variant="secondary" onClick={retry} disabled={loading}>
              다시 시도
            </Button>
          </div>
        )}
        <SummarySection data={data} now={daemonClock} />
        <ProvidersSection providers={data.providers ?? []} now={daemonClock} desktop={isDesktop} />
        {/* Side by side only where the pane itself is wide: the sidebars change the room. */}
        <div className="@container">
          <div className="grid gap-4 @min-[900px]:grid-cols-3">
            <EventsSection events={data.events ?? []} now={daemonClock} className="@min-[900px]:col-span-2" />
            <CrashesSection crashes={data.crashes ?? []} now={daemonClock} />
          </div>
        </div>
        {hasNativeEventCounts(features) && data.nativeEvents && (
          <NativeEventsSection events={data.nativeEvents} now={daemonClock} desktop={isDesktop} />
        )}
        {hasStoreStatus(features) && data.store && <StoreSection store={data.store} now={daemonClock} onMade={retry} />}
        <TelemetrySection status={data.telemetry} now={daemonClock} onSaved={retry} />
      </div>
    );
  }

  return (
    <div ref={useKeptScroll("diagnostics")} className="h-full overflow-y-auto">
      <div className="mx-auto max-w-[1280px] space-y-4 px-4 py-5 sm:px-6 lg:px-8 lg:py-7">
        <div className="flex items-start justify-between gap-3">
          <div className="min-w-0">
            <h1 className="text-[22px] font-bold tracking-tight text-text">진단</h1>
            <p className="mt-1 text-[12.5px] text-dim">Daemon과 Provider의 상태와 최근 문제를 5초마다 새로 읽습니다.</p>
          </div>
          <div className="flex shrink-0 items-center gap-1.5">
            {receivedAt > 0 && !unsupported && (
              <span className="text-[12px] text-faint tabular-nums">{timeAgo(receivedAt, seen)} 갱신</span>
            )}
            <IconButton aria-label="새로고침" title="새로고침" onClick={retry}>
              <RefreshCw size={14} className={loading ? "animate-spin" : ""} />
            </IconButton>
          </div>
        </div>
        {body}
      </div>
    </div>
  );
}

function Tile({
  label,
  value,
  title,
  mono,
  warning,
  badge,
  sub,
  extra,
  className,
}: {
  label: string;
  value: string;
  title?: string;
  mono?: boolean;
  warning?: boolean;
  badge?: ReactNode;
  sub?: ReactNode;
  extra?: ReactNode;
  className?: string;
}) {
  return (
    <div className={cn("min-w-0 rounded-lg border border-border bg-panel2/40 px-3 py-2.5", className)}>
      <div className="flex items-center justify-between gap-2">
        <span className="text-[12px] text-dim">{label}</span>
        {badge}
      </div>
      <div
        className={cn(
          "mt-1 truncate font-semibold leading-tight tracking-tight tabular-nums",
          mono ? "font-mono text-[15px]" : "text-[19px]",
          warning ? "text-warning" : "text-text",
        )}
        title={title ?? value}
      >
        {value}
      </div>
      {sub && <div className="mt-1 text-[12px] text-faint break-words">{sub}</div>}
      {extra}
    </div>
  );
}

function SummarySection({ data, now }: { data: Diagnostics; now: number }) {
  const daemon = data.daemon;
  const activity = data.activity ?? {};
  const sessions = sessionCounts(activity.sessions);
  const queue = queueCounts(activity.queue);
  const permissions = activity.attention?.permissions ?? 0;
  const questions = activity.attention?.questions ?? 0;
  const unreadable = data.usage?.unreadableSessions ?? 0;
  const facts = [daemon?.pid ? `PID ${daemon.pid}` : "", daemon?.goVersion ?? ""].filter(Boolean).join(" · ");
  return (
    <Section title="상태 요약">
      {/* Columns follow the card's own width: the sidebars change the room. */}
      <div className="@container">
        <div className="grid grid-cols-2 gap-2 sm:gap-3 @min-[640px]:grid-cols-4 @min-[1000px]:grid-cols-7">
          <Tile
            label="Daemon"
            className="col-span-2"
            value={daemon?.version || "알 수 없음"}
            mono
            badge={
              daemon?.isolated ? (
                <span title="기본 운영 경로가 아닌 별도 인스턴스 루트에서 실행 중입니다.">
                  <Badge className="text-cyan border-cyan/35 bg-cyan/10">격리 인스턴스</Badge>
                </span>
              ) : undefined
            }
            sub={facts || undefined}
            extra={
              daemon?.startedAt ? (
                <div className="mt-0.5 text-[12px] text-faint">
                  <When at={daemon.startedAt} now={now} /> 시작
                </div>
              ) : undefined
            }
          />
          <Tile label="세션" value={count(sessions.total)} sub={partsText(sessions.parts) || "없음"} />
          <Tile
            label="응답 필요"
            value={count(permissions + questions)}
            sub={`권한 ${count(permissions)} · 질문 ${count(questions)}${activity.surfaceInput ? " · 화면 입력 대기" : ""}`}
          />
          <Tile label="작업" value={count(activity.jobs)} sub="실행 중인 백그라운드 작업" />
          <Tile
            label="대기열"
            value={queue.unreadable ? "읽지 못함" : count(queue.total)}
            warning={queue.unreadable}
            sub={queue.unreadable ? "대기열을 읽지 못했습니다." : partsText(queue.parts) || "보낼 프롬프트 없음"}
          />
          <Tile
            label="터미널"
            value={activity.terminals === undefined ? "—" : count(activity.terminals)}
            sub="열려 있는 터미널"
          />
        </div>
      </div>
      {data.supervisor && <SupervisorLine report={data.supervisor} now={now} />}
      {unreadable > 0 && (
        <p className="mt-3 rounded-md border border-warning/35 bg-warning/10 px-2.5 py-2 text-[12px] text-warning">
          사용량 기록을 읽지 못한 세션이 {count(unreadable)}개 있습니다. 간격을 늘려 계속 다시 읽습니다.
        </p>
      )}
    </Section>
  );
}

function SupervisorLine({ report, now }: { report: NonNullable<Diagnostics["supervisor"]>; now: number }) {
  const stale = report.updated ? now - report.updated > SUPERVISOR_STALE_MS : false;
  const roles = report.roles ?? {};
  return (
    <div className="mt-3 flex flex-wrap items-baseline gap-x-3 gap-y-1 rounded-lg border border-border bg-panel2/40 px-3 py-2 text-[12px]">
      <span className="font-medium text-dim">감독자</span>
      <span className="text-text">Daemon {supervisorNote(roles.daemon, report.roleCodes?.daemon)}</span>
      <span className="text-text">Gateway {supervisorNote(roles.gateway, report.roleCodes?.gateway)}</span>
      {report.daemonAnswers !== undefined && (
        <span className={report.daemonAnswers ? "text-success" : "text-danger"}>
          Daemon 응답 {report.daemonAnswers ? "정상" : "없음"}
        </span>
      )}
      {report.standingBy && <span className="text-faint break-words">대기 중: {supervisorReason(report.standingBy, report.standingByCode)}</span>}
      {report.updated ? (
        <span
          className={cn("ml-auto", stale ? "text-warning" : "text-faint")}
          title={stale ? "감독자가 1분 넘게 상태를 기록하지 않았습니다. 감독자가 멈췄을 수 있습니다." : undefined}
        >
          <When at={report.updated} now={now} /> 확인
        </span>
      ) : null}
    </div>
  );
}

const HEALTH: { key: keyof DiagnosticsHealth; label: string }[] = [
  { key: "process", label: "프로세스" },
  { key: "api", label: "API" },
  { key: "stream", label: "이벤트" },
];

function HealthDots({ health, stopped }: { health?: DiagnosticsHealth; stopped: boolean }) {
  return (
    <span className="inline-flex flex-wrap items-center gap-x-2.5 gap-y-1 text-[12px] text-dim">
      {HEALTH.map(({ key, label }) => {
        const ok = Boolean(health?.[key]);
        return (
          <span key={key} className="inline-flex items-center gap-1" title={`${label} ${ok ? "정상" : "끊김"}`}>
            <span aria-hidden className={cn("h-2 w-2 rounded-full", ok ? "bg-success" : stopped ? "bg-faint/60" : "bg-danger")} />
            {label}
            <span className="sr-only">{ok ? "정상" : "끊김"}</span>
          </span>
        );
      })}
    </span>
  );
}

/** What the Provider manager says about version support and binary verification, from the diagnostics answer. */
function Distribution({
  provider,
  className,
  onInspect,
}: {
  provider: DiagnosticsProvider;
  className?: string;
  onInspect?: (provider: DiagnosticsProvider) => void;
}) {
  const notice = distributionNotice({
    version: provider.version ?? "",
    // Only "running" changes the wording; anything else reads as not running.
    lifecycle: (provider.lifecycle ?? "stopped") as Provider["lifecycle"],
    distribution: provider.distribution,
    compatibility: provider.compatibility,
  });
  if (!notice) return null;
  if (!provider.compatibility) {
    return (
      <span className={cn(notice.tone === "warn" ? "text-warning" : "text-dim", className)} title={notice.detail}>
        {notice.label}
      </span>
    );
  }
  return (
    <div className={cn("inline-flex flex-wrap items-center gap-1.5", className)}>
      <Badge className={cn("text-[12px]", noticeToneClass(notice.tone))} title={notice.detail}>
        {notice.label}
      </Badge>
      {onInspect ? (
        <button
          type="button"
          onClick={() => onInspect(provider)}
          aria-label={`${provider.id} 호환성 상세 보기`}
          className="inline-flex items-center gap-0.5 text-[12px] text-accent hover:underline cursor-pointer tabular-nums"
        >
          <span>{notice.summary || "상세"}</span>
          <ChevronRight size={11} />
        </button>
      ) : (
        notice.summary && <span className="text-[12px] text-dim tabular-nums">{notice.summary}</span>
      )}
    </div>
  );
}

/** An ID that leads to what it stands for, while that is there. */
function Id({ id, what, onOpen, className }: { id: string; what: string; onOpen?: () => void; className?: string }) {
  if (!onOpen) return <span className={cn("font-mono break-all", className)} title={what}>{id}</span>;
  return (
    <button type="button" title={`${what} 열기`} onClick={onOpen} className="min-h-24px cursor-pointer text-left font-mono text-accent break-all hover:underline">
      {id}
    </button>
  );
}

function ProviderId({ id, className }: { id: string; className?: string }) {
  const registered = useAppStore((s) => s.providers.some((p) => p.id === id));
  return <Id id={id} what="Provider" className={className} onOpen={registered ? () => useUI.getState().openProviders(id) : undefined} />;
}

function SessionId({ id, className }: { id: string; className?: string }) {
  const listed = useAppStore((s) => id in s.sessionsByKey);
  return <Id id={id} what="세션" className={className} onOpen={listed ? () => useUI.getState().openSession(id) : undefined} />;
}

/** The table's least width (its min-w class); narrower content shows cards instead of scrolling sideways. */
const PROVIDER_TABLE_MIN = 760;

function ProvidersSection({ providers, now, desktop }: { providers: DiagnosticsProvider[]; now: number; desktop: boolean }) {
  const [ref, width] = useElementWidth<HTMLDivElement>();
  const [inspectTarget, setInspectTarget] = useState<DiagnosticsProvider | null>(null);
  // Until the section is measured: the table on a desktop screen, cards on a phone.
  const table = width > 0 ? width >= PROVIDER_TABLE_MIN : desktop;
  let content: ReactNode;
  if (providers.length === 0) content = <p className="text-[12.5px] text-faint">등록된 Provider가 없습니다.</p>;
  else if (table) content = <ProviderTable providers={providers} now={now} onInspect={setInspectTarget} />;
  else content = <ProviderCards providers={providers} now={now} onInspect={setInspectTarget} />;
  const currentTarget = inspectTarget ? providers.find((item) => item.id === inspectTarget.id) ?? inspectTarget : null;
  return (
    <Section title="Provider" sub="자동 재시작 횟수는 최근 10분 동안의 횟수입니다.">
      <div ref={ref}>{content}</div>
      {currentTarget && (
        <Suspense fallback={null}>
          <ProviderCompatibilityModal
            open={Boolean(currentTarget)}
            provider={{
              id: currentTarget.id,
              name: currentTarget.id,
              protocol: currentTarget.protocol ?? currentTarget.compatibility?.protocol ?? "v2",
              version: currentTarget.version ?? "",
              lifecycle: (currentTarget.lifecycle ?? "stopped") as Provider["lifecycle"],
              distribution: currentTarget.distribution,
              compatibility: currentTarget.compatibility,
            }}
            onClose={() => setInspectTarget(null)}
          />
        </Suspense>
      )}
    </Section>
  );
}

function ProviderTable({
  providers,
  now,
  onInspect,
}: {
  providers: DiagnosticsProvider[];
  now: number;
  onInspect: (provider: DiagnosticsProvider) => void;
}) {
  return (
    <div className="overflow-x-auto">
      <table className="w-full min-w-[760px] border-collapse text-[12.5px]">
        <thead>
          <tr className="border-b border-border text-left text-[12px] text-faint">
            <th scope="col" className="py-2 pr-3 font-medium">Provider</th>
            <th scope="col" className="py-2 pr-3 font-medium">버전</th>
            <th scope="col" className="py-2 pr-3 font-medium">상태</th>
            <th scope="col" className="py-2 pr-3 font-medium">연결</th>
            <th scope="col" className="py-2 pr-3 text-right font-medium" title="최근 10분 동안 자동으로 다시 시작한 횟수">
              자동 재시작
            </th>
            <th scope="col" className="py-2 pr-3 font-medium">다음 재시작</th>
            <th scope="col" className="py-2 pr-3 font-medium">마지막 응답</th>
            <th scope="col" className="py-2 font-medium">모델 목록</th>
          </tr>
        </thead>
        <tbody>
          {providers.map((p) => (
            <tr key={p.id} className="border-b border-border last:border-0">
              <th scope="row" className="py-2 pr-3 text-left font-medium">
                <ProviderId id={p.id} className="text-text" />
              </th>
              <td className="py-2 pr-3">
                <div className="font-mono text-dim">{p.version || "—"}</div>
                <Distribution provider={p} onInspect={onInspect} className="mt-0.5 text-[12px]" />
              </td>
              <td className="py-2 pr-3">
                <Badge className={toneOfLifecycle(p.lifecycle)}>{lifecycleLabel(p.lifecycle)}</Badge>
              </td>
              <td className="py-2 pr-3">
                <HealthDots health={p.health} stopped={p.lifecycle === "stopped"} />
              </td>
              <td className="py-2 pr-3 text-right tabular-nums text-text">{count(p.restarts)}회</td>
              <td className="py-2 pr-3 text-text">
                {p.nextRestartAt ? <Until at={p.nextRestartAt} now={now} /> : <span className="text-faint">—</span>}
              </td>
              <td className="py-2 pr-3 text-dim">{p.lastSeen ? <When at={p.lastSeen} now={now} /> : "—"}</td>
              <td className="py-2 text-dim">{catalogLabel(p.catalogState)}</td>
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  );
}

function ProviderCards({
  providers,
  now,
  onInspect,
}: {
  providers: DiagnosticsProvider[];
  now: number;
  onInspect: (provider: DiagnosticsProvider) => void;
}) {
  return (
    <ul className="space-y-2">
      {providers.map((p) => (
        <li key={p.id} className="rounded-lg border border-border bg-panel2/40 p-3">
          <div className="flex items-start justify-between gap-2">
            <div className="min-w-0">
              <div className="text-13 font-medium">
                <ProviderId id={p.id} className="text-text" />
              </div>
              {p.version && <div className="font-mono text-[12px] text-faint">{p.version}</div>}
            </div>
            <Badge className={toneOfLifecycle(p.lifecycle)}>{lifecycleLabel(p.lifecycle)}</Badge>
          </div>
          <div className="mt-2">
            <HealthDots health={p.health} stopped={p.lifecycle === "stopped"} />
          </div>
          <dl className="mt-1.5 text-[12px]">
            <Field label="자동 재시작 (10분)">{count(p.restarts)}회</Field>
            {p.nextRestartAt ? (
              <Field label="다음 재시작">
                <Until at={p.nextRestartAt} now={now} />
              </Field>
            ) : null}
            <Field label="마지막 응답">{p.lastSeen ? <When at={p.lastSeen} now={now} /> : "—"}</Field>
            <Field label="모델 목록">{catalogLabel(p.catalogState)}</Field>
            {(p.compatibility || p.distribution) && (
              <Field label={p.compatibility ? "호환성" : "배포 확인"}>
                <Distribution provider={p} onInspect={onInspect} />
              </Field>
            )}
          </dl>
        </li>
      ))}
    </ul>
  );
}

function EventsSection({ events, now, className }: { events: DiagnosticsEvent[]; now: number; className?: string }) {
  const [level, setLevel] = useState<LevelFilter>("all");
  const shown = filterEvents(events, level);
  return (
    <Section
      title="최근 문제"
      sub={events.length > 0 ? `새것부터 ${events.length}건` : undefined}
      actions={events.length > 0 ? <Segmented label="문제 수준" value={level} onChange={setLevel} options={LEVEL_FILTERS} /> : undefined}
      className={className}
    >
      {shown.length === 0 ? (
        <p className="py-6 text-center text-[12.5px] text-faint">
          {events.length === 0 ? "Daemon이 시작된 뒤 기록된 문제가 없습니다." : "이 수준의 문제가 없습니다."}
        </p>
      ) : (
        <ol className="divide-y divide-border">
          {shown.map((e, i) => (
            <EventRow key={`${e.at}:${e.code}:${i}`} event={e} now={now} />
          ))}
        </ol>
      )}
    </Section>
  );
}

function EventRow({ event, now }: { event: DiagnosticsEvent; now: number }) {
  return (
    <li className="py-2.5 first:pt-0 last:pb-0">
      <div className="flex flex-wrap items-center gap-x-2 gap-y-1 text-[12px]">
        <Badge className={toneOfLevel(event.level)}>{levelLabel(event.level)}</Badge>
        <code className="font-mono text-[12px] text-text break-all">{event.code}</code>
        {event.provider && <ProviderId id={event.provider} className="text-dim" />}
        {event.session && <SessionId id={event.session} className="text-faint" />}
        {event.status ? <span className="font-mono text-faint">HTTP {event.status}</span> : null}
        <When at={event.at} now={now} className="ml-auto text-faint" />
      </div>
      <p className="mt-1 text-[12.5px] leading-relaxed text-text break-words">{event.message}</p>
    </li>
  );
}

function CrashesSection({ crashes, now, className }: { crashes: CrashRecord[]; now: number; className?: string }) {
  return (
    <Section title="충돌 기록" sub="역할마다 최근 2건까지 남습니다." className={className}>
      {crashes.length === 0 ? (
        <p className="py-6 text-center text-[12.5px] text-faint">충돌 기록이 없습니다.</p>
      ) : (
        <ul className="divide-y divide-border">
          {crashes.map((c, i) => (
            <li key={`${c.role}:${c.at}:${i}`} className="flex flex-wrap items-baseline justify-between gap-x-3 gap-y-0.5 py-2 first:pt-0 last:pb-0">
              <span className="min-w-0 text-[12.5px]">
                <span className="font-medium text-text">{roleLabel(c.role)}</span>
                <span className="ml-2 text-danger">{crashKindLabel(c.kind)}</span>
              </span>
              <When at={c.at} now={now} className="text-[12px] text-faint" />
            </li>
          ))}
        </ul>
      )}
    </Section>
  );
}
