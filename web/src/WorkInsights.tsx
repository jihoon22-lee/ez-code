import { useRefresh,type SessionSurfaces } from "./use-session-surfaces";
import { boundedJSON } from "./bounded-json";
import { useCallback, useEffect, useRef, useState } from "react";
import { z } from "zod";
import type { ConversationEvents } from "./ConversationEvents";
import { api, sessionConnection, useStore } from "./state";
import { panelMessages, generatedEntry, generatedMessages } from "./generated-catalog";
import { tableMessages, WorkSurface, type WorkMessage } from "./WorkSurface";
import "./work-surfaces.css";

const sessionTabs = [
  ["surfaces", "생성 화면", "Native 모델이 이 세션에서 만든 화면"],
  ["collaboration","협업","현재 세션이 보냈거나 받은 위임 작업"],
  ["usage","컨텍스트·사용량","Native 세션이 보고한 컨텍스트와 사용량"],
  ["tasks","하위 작업","세션과 별도로 추적되는 하위 Agent 및 백그라운드 작업"],
  ["tools", "도구 실행", "Daemon이 이 세션에서 관측한 Native 도구 기록"],
  ["todo", "Native 할 일", "이 세션의 Provider에 등록된 할 일"],
  ["plan", "작업 계획", "이 세션에 저장한 앱 작업 계획"],
] as const;
const planSchema = z.object({
  revision: z.number().int().nonnegative(),
  items: z.array(z.object({ text: z.string().max(1200), done: z.boolean() }).strict()).max(48),
}).strict();
const insightSchema = z.object({
  id: z.string(), title: z.string().max(240), fallback: z.string().max(128_000),
  catalogView:z.literal("panel").optional(),empty: z.boolean(), messages: z.unknown(), plan: planSchema.optional(),
}).strict();
type Insight = Omit<z.infer<typeof insightSchema>, "messages"> & { messages: WorkMessage[] };
type Plan = z.infer<typeof planSchema>;
function GeneratedPanel(props: {session: string; scope: string; surfaces:SessionSurfaces}) {
  const {entries, refresh, error, base} = props.surfaces;
  const {session, scope} = props;
  return <>
    {error && <Retry error={error} refresh={refresh} />}
    {entries?.length === 0 && <p>이 세션에서 생성한 화면이 없습니다.</p>}
    {!entries && !error && <p>불러오는 중</p>}
    {entries?.map((entry) => <GeneratedCard key={entry.id + ":" + entry.version + ":" + entry.state}
      entry={entry} session={session} scope={scope} base={base} refresh={refresh} />)}
  </>;
}

export function GeneratedCard({ entry, session, scope, base, refresh }: {
  entry: z.infer<typeof generatedEntry>;
  session: string; scope: string; base: string; refresh: () => void;
}) {
  const [status, setStatus] = useState("");
  const blocked = useRef(false);
  const parsed = useRef<{ entry: typeof entry; value?: ReturnType<typeof generatedMessages> }>(undefined);
  if (parsed.current?.entry !== entry) {
    try { parsed.current = { entry, value: generatedMessages(entry, session) }; }
    catch { parsed.current = { entry }; }
  }
  const document = parsed.current.value;
  const submit = useCallback<NonNullable<Parameters<typeof WorkSurface>[0]["onAction"]>>(async (event) => {
    const accepted = parsed.current?.value;
    if (!accepted || blocked.current || !scope || !useStore.getState().connected || scope !== sessionConnection(useStore.getState(), session) ||
      entry.state !== "pending" || !entry.version || event.surfaceId !== entry.id || event.sourceComponentId !== "submit" ||
      event.name !== "submit" || Object.keys(event.context).length !== accepted.fields.length) return;
    const values: Record<string, string> = {};
    for (const key of accepted.fields) {
      const value = event.context[key];
      if (!Object.hasOwn(event.context, key) || typeof value !== "string" ||
        new TextEncoder().encode(value).length > 1024 || /[\u0000-\u0008\u000B\u000C\u000E-\u001F\u007F-\u009F]/.test(value)) {
        setStatus("각 입력은 UTF-8 기준 1,024바이트까지 보낼 수 있습니다.");
        return;
      }
      Object.defineProperty(values, key, { value, enumerable: true });
    }
    blocked.current = true;
    setStatus("응답을 보내는 중");
    try {
      await api(base + "/" + encodeURIComponent(entry.id) + "/answer", { action: "submit", version: entry.version, values });
      setStatus("응답을 보냈습니다.");
    } catch (error) {
      const code = typeof error === "object" && error ? (error as { status?: number }).status : undefined;
      if (code === 400) blocked.current = false;
      setStatus(code === 400 ? "입력을 확인해 주세요."
        : code === 404 || code === 409 ? "이미 처리되었거나 만료된 양식입니다."
        : "응답 전달을 확인할 수 없습니다. 화면을 다시 확인해 주세요.");
    } finally {
      refresh();
    }
  }, [base, entry, refresh, scope, session]);
  return <article className="work-surface-card">
    {document ? <div inert={entry.state === "pending" && (!scope || blocked.current)}>
      <WorkSurface id={entry.id} messages={document.messages} draft={entry.kind==="form"?{key:"ez.surface.draft."+JSON.stringify([session,entry.id]),version:entry.state==="pending"?entry.version:undefined,fields:document.fields}:undefined} fallback={entry.fallback} onAction={submit} review={entry.kind === "review"} />
    </div>
      : <><h3>{entry.title}</h3><p className="work-surface-fallback">{entry.fallback}</p></>}
    {entry.state === "pending" && !scope && <p role="status">Provider가 오프라인입니다.</p>}
    {entry.state === "retired" && <p>이 양식은 종료되었습니다.</p>}
    {status && <p role="status">{status}</p>}
  </article>;
}

export function SessionInsights({ session, scope, events, surfaces,native }: { native:boolean; session: string; scope: string; events: ConversationEvents; surfaces:SessionSurfaces }) {
  const [tab, choose] = useState<(typeof sessionTabs)[number][0]>("surfaces");
  const collaboration = useStore(s=>s.features.includes("collaboration-insight"));
  const description = sessionTabs.find(([id]) => id === tab)?.[2];
  return <div className="work-surfaces">
    <nav aria-label="세션 인사이트">
      {sessionTabs.filter(([id])=>(id!=="collaboration" || collaboration) && (native || (id!=="usage" && id!=="tasks"))).map(([id, label]) => <button type="button" key={id} aria-pressed={tab === id} onClick={() => choose(id)}>{label}</button>)}
    </nav>
    <p className="work-surface-source">{description}</p>
    {tab === "surfaces" ? <GeneratedPanel key={scope} session={session} scope={scope} surfaces={surfaces} />
      : <InsightPanel key={tab + ":" + scope} owner={session} area="sessions" kind={tab} scope={scope} events={events} />}
  </div>;
}

export function WorkspaceInsights({ workspace }: { workspace: string }) {
  const [tab, choose] = useState<"git" | "performance">("git");
  return <div className="work-surfaces">
    <nav aria-label="작업 경로 인사이트">
      <button type="button" aria-pressed={tab === "git"} onClick={() => choose("git")}>Git 요약</button>
      <button type="button" aria-pressed={tab === "performance"} onClick={() => choose("performance")}>Daemon 성능</button>
    </nav>
    <p className="work-surface-source">{tab === "git" ? "현재 작업 경로의 Git 상태" : "Daemon 전체의 실행 지표"}</p>
    <InsightPanel key={workspace + ":" + tab} scope={workspace} owner={workspace} area="workspaces" kind={tab} />
  </div>;
}

function Retry({ error, refresh }: { error: string; refresh: () => void }) {
  return <p role="alert">{error} <button type="button" onClick={refresh}>다시 불러오기</button></p>;
}

export function InsightPanel({ owner, scope, area, kind, events }: {
  owner: string; scope: string; area: "sessions" | "workspaces";
  kind: "collaboration" | "usage" | "tasks" | "tools" | "todo" | "plan" | "git" | "performance"; events?: ConversationEvents;
}) {
  const url = "/api/" + area + "/" + encodeURIComponent(owner) + "/insights/" + kind;
  const [result, setResult] = useState<Insight>();
  const last = useRef<Insight | undefined>(undefined);
  const load = useCallback(async (signal: AbortSignal) => {
    const before = last.current;
    try {
      const input = insightSchema.parse(boundedJSON(
        await api(url + "?" + new URLSearchParams({...before?{delta:"1"}:{},...area==="workspaces"?{presentation:"panel"}:{}}), undefined, signal), { values: 4096, depth: 12 },
      ));
      const expect = "insight-" + kind + "-" + owner;
      if (input.id !== expect) throw Error("화면 소유 범위가 다릅니다.");
      let messages:WorkMessage[];
      if(input.catalogView==="panel"){
        if(area!=="workspaces" || !Array.isArray(input.messages)) throw Error("작업 경로 범위가 다릅니다.");
        const payload=input.messages.length===1 && before ? [...before.messages.slice(0,2),...input.messages] : input.messages;
        messages=input.empty && !payload.length ? [] : panelMessages(payload,{id:expect,title:input.title,session:owner,state:"ready"},owner);
      }else messages=tableMessages(input.messages, expect,before?.messages);
      if (signal.aborted) return;
      const next = {
        ...input, messages: before && JSON.stringify(before.messages) === JSON.stringify(messages) ? before.messages : messages,
      };
      last.current = next;
      setResult(next);
    } catch (error) {
      if (!signal.aborted) last.current = undefined;
      throw error;
    }
  }, [url, kind, owner,area]);
  const { error, refresh } = useRefresh(scope, load, events, area === "sessions" ? owner : undefined);
  if (!result) return error ? <Retry error={error} refresh={refresh} /> : <p>불러오는 중</p>;
  return <>
    {(!result.catalogView || result.empty) && <h3>{result.title}</h3>}
    {error && <Retry error={error} refresh={refresh} />}
    {result.empty ? <p>{result.fallback}</p>
      : <WorkSurface id={result.id} messages={result.messages} fallback={result.fallback} />}
    {kind === "plan" && result.plan && <PlanEditor current={result.plan} session={owner} refresh={refresh} />}
  </>;
}

function PlanEditor({ current, session, refresh }: { current: Plan; session: string; refresh: () => void }) {
  const [editing, setEditing] = useState<Plan>();
  const [locked, setLocked] = useState(false);
  const [error, setError] = useState("");
  const pending = useRef(false);
  const stale = !!editing && current.revision !== editing.revision;
  async function save(plan: Plan) {
    if (pending.current || stale || plan.items.some(({ text }) => !text.trim())) return;
    pending.current = true;
    setLocked(true);
    setError("");
    try {
      await api("/api/sessions/" + encodeURIComponent(session) + "/plan", plan, undefined, "PUT");
      setEditing(undefined);
    } catch (error) {
      const stale = typeof error === "object" && error && (error as { status?: number }).status === 409;
      setError(stale ? "다른 곳에서 계획을 변경했습니다. 최신 계획을 확인해 주세요." : "계획을 저장하지 못했습니다.");
    } finally {
      pending.current = false;
      setLocked(false);
      refresh();
    }
  }
  return editing ? <form className="work-plan" onSubmit={(event) => { event.preventDefault(); void save(editing); }}>
    {editing.items.map((item, index) => <div key={index}>
      <input type="checkbox" checked={item.done} aria-label={`항목 ${index + 1} 완료`} disabled={locked}
        onChange={(event) => setEditing({ ...editing, items: editing.items.map((row, rowIndex) => rowIndex === index ? { ...row, done: event.target.checked } : row) })} />
      <input value={item.text} required maxLength={400} aria-label={`계획 항목 ${index + 1}`} disabled={locked}
        onChange={(event) => setEditing({ ...editing, items: editing.items.map((row, rowIndex) => rowIndex === index ? { ...row, text: event.target.value } : row) })} />
      <button type="button" aria-label={`항목 ${index + 1} 삭제`} disabled={locked}
        onClick={() => setEditing({ ...editing, items: editing.items.filter((_, rowIndex) => index !== rowIndex) })}>삭제</button>
    </div>)}
    {stale && <p role="status">최신 계획을 확인한 뒤 다시 편집할 수 있습니다.</p>}
    {error && <p role="alert">{error}</p>}
    <div>
      <button type="button" disabled={locked || editing.items.length >= 48}
        onClick={() => setEditing({ ...editing, items: [...editing.items, { text: "", done: false }] })}>항목 추가</button>
      <button type="submit" disabled={locked || stale}>계획 저장</button>
      <button type="button" disabled={locked} onClick={() => { setEditing(undefined); setError(""); }}>편집 닫기</button>
    </div>
  </form> : <button type="button" onClick={() => setEditing(current)}>계획 편집</button>;
}
