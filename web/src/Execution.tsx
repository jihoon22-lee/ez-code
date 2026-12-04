import { useEffect, useRef, useState } from "react";
import { Activity, ChevronRight } from "lucide-react";
import { LastObserved } from "./ProviderSettings";
import { api, useStore, type Project, type Provider, type Session } from "./state";

export type ExecutionItem = {
  message?: string; part?: string; started?: number;
  id: string;
  parent?: string;
  kind: string;
  status: string;
  title?: string;
  source: string;
  observed: number;
  session: string;
  project: string;
  provider: string;
  epoch: string;
  phase?: string;
  phaseSource?: string;
  phaseObserved?: number;
  nativeFirstToken?: number; firstOutputObserved?: number;
};

type ExecutionSnapshot = {
  items: ExecutionItem[];
  revision: number;
  total?: number;
  nextOffset?: number;
};
type ExecutionResult = {
  scope: string;
  snapshot?: ExecutionSnapshot;
  error: boolean;
};

export function invalidateExecution(events: EventTarget, session?: string) {
  events.dispatchEvent(
    new CustomEvent("execution", { detail: session ?? null }),
  );
}

const pageSize = 50;

export function useExecution(
  events: EventTarget,
  generation: string,
  session?: string,
  offset = 0,
) {
  const scope = JSON.stringify([generation, session, offset]);
  const path =
    session === undefined
      ? `/api/tasks?offset=${offset}&limit=${pageSize}`
      : "/api/sessions/" + encodeURIComponent(session) + "/execution";
  const [result, setResult] = useState<ExecutionResult>();
  const [retry, setRetry] = useState(0);
  useEffect(() => {
    const ctrl = new AbortController();
    let changed = 0;
    let busy = false;
    let timer: ReturnType<typeof setTimeout> | undefined;
    const schedule = () => {
      if (!ctrl.signal.aborted && !busy && timer === undefined) {
        timer = setTimeout(() => {
          timer = undefined;
          void refresh();
        }, 100);
      }
    };
    const refresh = async () => {
      busy = true;
      const requested = changed;
      const current = () => !ctrl.signal.aborted && requested === changed;
      try {
        const snapshot = await api<ExecutionSnapshot>(
          path,
          undefined,
          ctrl.signal,
        );
        if (current()) {
          setResult((previous) => {
            const old =
              previous?.scope === scope ? previous.snapshot : undefined;
            return {
              scope,
              snapshot:
                old && old.revision > snapshot.revision ? old : snapshot,
              error: false,
            };
          });
        }
      } catch {
        if (current()) {
          setResult((previous) => ({
            scope,
            snapshot: previous?.scope === scope ? previous.snapshot : undefined,
            error: true,
          }));
        }
      } finally {
        busy = false;
        if (requested !== changed) schedule();
      }
    };
    const invalidate = (event: Event) => {
      const updated = (event as CustomEvent<string | null>).detail;
      if (session === undefined || updated === null || updated === session) {
        changed++;
        schedule();
      }
    };

    events.addEventListener("execution", invalidate);
    void refresh();
    return () => {
      ctrl.abort();
      clearTimeout(timer);
      events.removeEventListener("execution", invalidate);
    };
  }, [events, path, retry, scope, session]);
  return {
    result: result?.scope === scope ? result : undefined,
    refresh: () => setRetry((count) => count + 1),
  };
}

const kinds: Record<string, string> = {
  run: "실행",
  step: "단계",
  tool: "도구",
  job: "백그라운드 작업",
  subagent: "하위 세션",

};

const phases: Record<string, string> = {
  step: "단계 처리",
  reasoning: "추론",
  text: "텍스트 응답",
  tool: "도구 실행",
};

const statuses: Record<string, string> = {
  queued: "대기열에 있음",
  pending: "대기",
  retry: "재시도 중",
  busy: "실행 중",
  running: "실행 중",
  succeeded: "완료",
  failed: "실패",
  interrupted: "중단",
  unknown: "결과 확인 불가",
  idle: "유휴",
};

function executionKey(item: ExecutionItem, id = item.id) {
  return JSON.stringify([item.session, item.epoch, id]);
}

function ExecutionDetails({ item }: { item: ExecutionItem }) {
  const canCancel=useStore(s=>s.connected && s.providers.some(p=>p.id===item.provider && p.epoch===item.epoch && p.capabilities?.jobCancellation));
  const [cancelState,setCancelState]=useState("");
  async function cancelJob() {
    if(!canCancel || !window.confirm("이 세션의 백그라운드 작업을 취소할까요?")) return;
    setCancelState("요청 중");
    try {
      await api("/api/sessions/"+encodeURIComponent(item.session)+"/jobs/"+encodeURIComponent(item.id.slice(4))+"/cancel",
        {project:item.project,workspace:useStore.getState().sessions.find(row=>row.key===item.session)?.workspace,epoch:item.epoch,generation:useStore.getState().generation});
      setCancelState("취소 요청 접수");
    } catch(err){setCancelState(err instanceof Error?err.message:"요청 결과를 확인하세요.");}
  }
  return (
    <>
      <div className="execution-item-heading">
        <span>{kinds[item.kind] ?? item.kind}</span>
        {item.title && <strong>{item.title}</strong>}
        <span className="execution-state" data-status={item.status}>
          {statuses[item.status] ?? item.status}
        </span>
      </div>
      <div className="execution-item-meta">
        <span>
          관측 근거 <code>{item.source}</code>
        </span>
        <LastObserved at={item.observed} />
      </div>
      {item.firstOutputObserved && <small>첫 출력 관측 <time>{new Date(item.firstOutputObserved).toLocaleTimeString()}</time></small>}
      {item.nativeFirstToken && <small>Native 첫 토큰 <time>{new Date(item.nativeFirstToken).toLocaleTimeString()}</time></small>}
      {item.kind==="job" && item.status==="running" && item.id.startsWith("job:") && canCancel &&
        <button type="button" disabled={!!cancelState} onClick={()=>void cancelJob()}>Job 취소</button>}
      {cancelState && <small role="status">{cancelState}</small>}
      {item.phase && (
        <div className="execution-item-meta">
          <span>관측된 구간 {phases[item.phase] ?? item.phase}</span>
          {item.phaseSource && <code>{item.phaseSource}</code>}
          <LastObserved at={item.phaseObserved} />
        </div>
      )}
    </>
  );
}

function ExecutionFeedback({
  result,
  refresh,
  empty,
}: {
  result?: ExecutionResult;
  refresh: () => void;
  empty: string;
}) {
  if (result?.error)
    return (
      <div role="status" className="execution-feedback">
        실행 상태를 불러오지 못했습니다.
        <button type="button" onClick={refresh}>
          다시 불러오기
        </button>
      </div>
    );
  if (!result?.snapshot)
    return (
      <p role="status" className="execution-feedback">
        실행 상태를 불러오는 중…
      </p>
    );
  return result.snapshot.items.length ? null : (
    <p className="execution-feedback">{empty}</p>
  );
}

export function SessionExecution({ data, target }: {
  data: ReturnType<typeof useExecution>; target?: { id: string; epoch: string };
}) {
  const {result,refresh}=data;
  const items = result?.snapshot?.items ?? [];
  const byId = new Map(items.map((item) => [executionKey(item), item]));
  const details = useRef<HTMLDetailsElement>(null);
  const selectedRow = useRef<HTMLLIElement>(null);
  const previousTarget = useRef<typeof target>(undefined);
  const selected = target && items.find((item) =>
    item.id === target.id && (!target.epoch || item.epoch === target.epoch));
  const selectedKey = selected && executionKey(selected);
  useEffect(() => {
    const fresh = previousTarget.current !== target;
    previousTarget.current = target;
    if (!target || !details.current) return;
    const summary = details.current.querySelector("summary");
    // A late snapshot must not take focus away from another pane or input.
    if (!fresh && !details.current.contains(document.activeElement) && document.activeElement !== document.body)
      return;
    details.current.open = true;
    const node = selectedRow.current ?? summary;
    node?.focus({ preventScroll: true });
    node?.scrollIntoView({ block: "nearest", inline: "nearest" });
  }, [target, selectedKey]);
  return (
    <details className="execution-timeline" ref={details}>
      <summary>
        실행 타임라인{result?.snapshot && ` · ${items.length}`}
      </summary>
      <div className="execution-timeline-content">
        <ExecutionFeedback
          result={result}
          refresh={refresh}
          empty="관측된 실행 기록이 없습니다."
        />
        {target && result?.snapshot && !selected && (
          <p role="status" className="execution-feedback">선택한 작업이 현재 세션 기록에 없습니다.</p>
        )}
        <ol className="execution-list">
          {items.map((item) => {
            const parent = item.parent
              ? byId.get(executionKey(item, item.parent))
              : undefined;
            return (
              <li
                className="execution-item"
                key={executionKey(item)}
                ref={item === selected ? selectedRow : undefined}
                tabIndex={item === selected ? -1 : undefined}
                aria-current={item === selected ? "true" : undefined}
              >
                <ExecutionDetails item={item} />
                {parent && (
                  <span className="execution-parent">
                    상위 {kinds[parent.kind] ?? parent.kind} {parent.title}
                  </span>
                )}
              </li>
            );
          })}
        </ol>
      </div>
    </details>
  );
}

export function GlobalTasks({
  events,
  generation,
  projects,
  sessions,
  providers,
  openSession,
}: {
  events: EventTarget;
  generation: string;
  projects: Project[];
  sessions: Session[];
  providers: Provider[];
  openSession: (session: Session) => void;
}) {
  const [offset, setOffset] = useState(0);
  const { result, refresh } = useExecution(events, generation, undefined, offset);
  const snapshot = result?.snapshot;
  const total = snapshot?.total;
  const next = snapshot?.nextOffset;
  useEffect(() => {
    if (offset && total !== undefined && offset >= total) {
      setOffset(Math.max(0, Math.floor((total - 1) / pageSize) * pageSize));
    }
  }, [offset, total]);
  const projectNames = new Map(projects.map((p) => [p.id, p.name]));
  const sessionByKey = new Map(sessions.map((s) => [s.key, s]));
  const providerNames = new Map(providers.map((p) => [p.id, p.name]));
  return (
    <section aria-labelledby="global-tasks">
      <div className="section-heading">
        <h2 id="global-tasks">
          <Activity size={17} />
          전체 작업
        </h2>
      </div>
      <ExecutionFeedback
        result={result}
        refresh={refresh}
        empty="관측된 작업이 없습니다."
      />
      <ul className="execution-list execution-global-list" key={offset}>
        {snapshot?.items.map((item) => {
          const projectName = projectNames.get(item.project);
          if (projectName === undefined) return null;
          const session = sessionByKey.get(item.session);
          const accessible = session?.project === item.project;
          return (
            <li className="execution-item" key={executionKey(item)}>
              <ExecutionDetails item={item} />
              <div className="execution-item-meta">
                <span>
                  {projectName} · {providerNames.get(item.provider) ?? item.provider}
                </span>
                {accessible && (
                  <button type="button" onClick={() => openSession(session)}>
                    {session.title} 열기 <ChevronRight size={14} />
                  </button>
                )}
              </div>
            </li>
          );
        })}
      </ul>
      {(offset > 0 || next !== undefined) && (
        <nav className="execution-pages" aria-label="전체 작업 페이지">
          <button
            type="button"
            disabled={!offset}
            onClick={() => setOffset(Math.max(0, offset - pageSize))}
          >
            이전
          </button>
          {snapshot && total !== undefined && total > offset && (
            <span>
              {offset + 1}–{offset + snapshot.items.length} / {total}
            </span>
          )}
          <button
            type="button"
            disabled={next === undefined}
            onClick={() => setOffset(next ?? offset)}
          >
            다음
          </button>
        </nav>
      )}
    </section>
  );
}
