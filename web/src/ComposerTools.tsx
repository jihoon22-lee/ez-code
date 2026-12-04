import { useCallback, useEffect, useRef, useState } from "react";
import { Paperclip, ListPlus } from "lucide-react";
import {
  api,
  providerOnline,
  running,
  type Provider,
  type Session,
} from "./state";
import { newRequestID } from "./request-id";
import type { NativeReference, PromptAttachment } from "./prompt-delivery";

type Queued = {
  id: string;
  text: string;
  epoch: string;
  generation: string;
  state: string;
  revision: number;
};
type Entry = { name: string; path: string; kind: string };
type Props = {
  refs: NativeReference[]; setRefs:(refs:NativeReference[])=>void; steer:()=>void;
  choices: boolean;
  session: Session;
  provider?: Provider;
  generation: string;
  connected: boolean;
  text: string;
  edit: (text: string) => void;
  files: PromptAttachment[];
  setFiles: (files: PromptAttachment[]) => void;
  attachFile: (file: File) => Promise<void>;
  plan: (tab: "plan" | "todo") => void;
  tools: () => void;
  pending: boolean;
};
export function ComposerTools({
  session,
  choices, refs, setRefs, steer,
  provider,
  generation,
  connected,
  text,
  edit,
  files,
  setFiles,
  attachFile,
  plan,
  tools,
  pending,
}: Props) {
  const [queue, setQueue] = useState<Queued[]>([]);
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);
  const [editing, setEditing] = useState<Queued>();
  const [entries, setEntries] = useState<Entry[]>([]);
  const picker = useRef<HTMLInputElement>(null);
  const mount = useRef(true);
  const url = "/api/sessions/" + encodeURIComponent(session.key);
  const scope = {
    project: session.project,
    workspace: session.workspace,
    epoch: provider?.epoch,
    generation,
  };
  const ready = connected && providerOnline(provider);
  const token = text.match(/(?:^|\s)@([^\s@]*)$/)?.[1];
  const dir = token?.slice(0, token.lastIndexOf("/") + 1) ?? "";
  const native = !!provider?.capabilities?.nativeInputs;
  type Choice = {id:string; name:string};
  const [catalog,setCatalog]=useState<Record<string,Choice[]>>({});
  const discover = ready && native && (token!==undefined || text.startsWith("/"));
  useEffect(()=>{
    setCatalog({});
    if(!discover)return;
    const ctrl=new AbortController();
    let timer:ReturnType<typeof setTimeout>;
    const load=(retry:boolean)=>void api<Record<string,Choice[]>>(url+"/native-choices",undefined,ctrl.signal).then(value=>{
      if(ctrl.signal.aborted)return;
      setCatalog(value);
      if(retry && (!value.command?.length || !value.skill?.length)) timer=setTimeout(()=>load(false),900);
    },()=>{});
    load(true);
    return ()=>{ctrl.abort();clearTimeout(timer);};
  },[discover,url,generation,session.workspace,provider?.epoch]);
  function reference(kind:NativeReference["kind"],value:string) {
    if (refs.some(r=>r.kind===kind && r.value===value) || refs.length>=8)return;
    const next=kind==="command"?refs.filter(r=>r.kind!=="command"):refs;
    setRefs([...next,{kind,value,workspace:session.workspace}]);
    edit(token===undefined?"":text.slice(0,text.length-token.length-1));
  }
  const commands = ["/plan", "/todo", "/files"].filter(
    (c) =>
      text.startsWith("/") && c.startsWith(text.trim()) && !text.includes(" "),
  );
  useEffect(() => {
    mount.current = true;
    return () => {
      mount.current = false;
    };
  }, []);
  useEffect(() => {
    if (
      token === undefined ||
      dir.startsWith("/") ||
      dir.split("/").includes("..")
    ) {
      setEntries([]);
      return;
    }
    const controller = new AbortController();
    const id = setTimeout(() => {
      void api<{ entries: Entry[] }>(
        "/api/workspaces/" +
          encodeURIComponent(session.workspace) +
          "/tree?" +
          new URLSearchParams({ path: dir.replace(/\/$/, "") }),
        undefined,
        controller.signal,
      ).then(
        (v) => {
          if (!controller.signal.aborted) setEntries(v.entries ?? []);
        },
        () => {
          if (!controller.signal.aborted) setEntries([]);
        },
      );
    }, 100);
    return () => {
      controller.abort();
      clearTimeout(id);
    };
  }, [session.workspace, dir, token === undefined]);
  const refresh = useCallback(
    async (signal?: AbortSignal) => {
      const data = await api<Queued[]>(url + "/queue", undefined, signal);
      if (!signal?.aborted && mount.current && Array.isArray(data))
        setQueue(data);
    },
    [url],
  );
  useEffect(() => {
    if (!ready) return;
    const controller = new AbortController();
    const check = () => {
      if (!document.hidden) void refresh(controller.signal).catch(() => {});
    };
    check();
    const id = setInterval(check, 3000);
    document.addEventListener("visibilitychange", check);
    return () => {
      controller.abort();
      clearInterval(id);
      document.removeEventListener("visibilitychange", check);
    };
  }, [ready, refresh]);
  async function run(action: () => Promise<void>) {
    if (busy) return;
    setBusy(true);
    setError("");
    try {
      await action();
    } catch (e) {
      if (mount.current)
        setError(e instanceof Error ? e.message : "작업에 실패했습니다.");
    } finally {
      if (mount.current) setBusy(false);
    }
  }
  function change(action: string, item?: Queued) {
    return run(async () => {
      const value = action === "add" ? text : editing?.text;
      const slot = "ez.queue-add:" + session.key;
      let id = item?.id;
      if (action === "add") {
        const previous = JSON.parse(sessionStorage.getItem(slot) ?? "null");
        id =
          previous?.text === value && previous?.workspace === scope.workspace
            ? previous.id
            : newRequestID();
        sessionStorage.setItem(
          slot,
          JSON.stringify({ id, text: value, workspace: scope.workspace }),
        );
      }
      await api(url + "/queue", {
        ...scope,
        id,
        action,
        text: value,
        revision: item?.revision ?? 0,
      });
      if (
        action === "add" &&
        localStorage.getItem("ez.draft:" + session.key) === value
      )
        edit("");
      if (action === "add") sessionStorage.removeItem(slot);
      setEditing(undefined);
      await refresh();
    });
  }
  function option(field: "model" | "agent", value: string, variant = "") {
    void run(async () => {
      await api(
        url + "/composer",
        { ...scope, field, value, variant },
        undefined,
        "PATCH",
      );
    });
  }
  return (
    <section className="composer-options" aria-label="프롬프트 도구">
      {!!queue.length && (
        <ol className="prompt-queue" aria-label="프롬프트 대기열">
          {queue.map((q, i) => (
            <li key={q.id}>
              <span>
                {i + 1} ·{" "}
                {q.state === "sending" || q.state === "checking"
                  ? "접수 확인 중"
                  : q.state === "blocked"
                    ? "확인 필요"
                    : "대기"}
              </span>
              {editing?.id === q.id ? (
                <input
                  onKeyDown={(e) => {
                    if (e.key === "Enter" && !e.nativeEvent.isComposing) {
                      e.preventDefault();
                      void change("edit", q);
                    }
                  }}
                  aria-label="대기 메시지 편집"
                  value={editing.text}
                  onChange={(e) =>
                    setEditing({ ...editing, text: e.target.value })
                  }
                />
              ) : (
                <strong>{q.text}</strong>
              )}
              {q.state === "waiting" && (
                <>
                  <button
                    type="button"
                    onClick={() =>
                      editing?.id === q.id
                        ? void change("edit", q)
                        : setEditing(q)
                    }
                    disabled={busy}
                  >
                    {editing?.id === q.id ? "저장" : "편집"}
                  </button>
                  <button
                    type="button"
                    aria-label="앞으로 이동"
                    disabled={busy || i === 0}
                    onClick={() => void change("up", q)}
                  >
                    ↑
                  </button>
                  <button
                    type="button"
                    aria-label="뒤로 이동"
                    disabled={busy || i === queue.length - 1}
                    onClick={() => void change("down", q)}
                  >
                    ↓
                  </button>
                  {(generation !== q.generation ||
                    provider?.epoch !== q.epoch) && (
                    <button
                      type="button"
                      onClick={() => void change("resume", q)}
                    >
                      새 연결에서 대기
                    </button>
                  )}
                </>
              )}
              <button
                type="button"
                disabled={busy || q.state === "sending"}
                onClick={() => {
                  if (
                    q.state !== "checking" ||
                    window.confirm(
                      "이미 전송되었을 수 있습니다. 이 항목의 확인을 종료할까요?",
                    )
                  )
                    void change("remove", q);
                }}
              >
                삭제
              </button>
            </li>
          ))}
        </ol>
      )}
      {!!refs.length && <div className="composer-reference-list">{refs.map((r,i)=><button type="button" key={r.kind+r.value} disabled={pending} aria-label={r.value+" 참조 제거"} onClick={()=>setRefs(refs.filter((_,n)=>n!==i))}>{r.kind} · {r.value} ×</button>)}</div>}
      {discover && (token!==undefined?["agent"]:["command","skill"]).map(kind=>(catalog[kind]??[]).filter(c=>c.name.toLowerCase().includes((token??text.slice(1)).toLowerCase())).slice(0,8).map(c=><button type="button" key={kind+c.id} disabled={pending} onClick={()=>reference(kind as NativeReference["kind"],c.id)}>Native {kind} · {c.name}</button>))}
      {token !== undefined &&
        entries
          .filter(
            (e) =>
              ["file", "directory"].includes(e.kind) &&
              e.path.startsWith(token),
          )
          .slice(0, 12)
          .map((e) => (
            <button
              key={e.path}
              type="button"
              onClick={() => native && e.kind==="file" ? reference("file",e.path) :
                edit(
                  text.slice(0, text.length - token.length) +
                    e.path +
                    (e.kind === "directory" ? "/" : " "),
                )
              }
            >
              {e.path}
            </button>
          ))}
      {commands.map((c) => (
        <button
          key={c}
          type="button"
          onClick={() => {
            edit("");
            if (c === "/files") tools();
            else plan(c === "/plan" ? "plan" : "todo");
          }}
        >
          앱 {c}
        </button>
      ))}
      {files.map((file, i) => (
        <button
          type="button"
          key={i}
          disabled={busy || pending}
          onClick={() => setFiles(files.filter((_, index) => index !== i))}
        >
          {file.name} ×
        </button>
      ))}
      <input
        type="file"
        hidden
        ref={picker}
        onChange={(e) => {
          const f = e.target.files?.[0];
          e.target.value = "";
          if (f) void run(() => attachFile(f));
        }}
      />
      <div className="composer-tools-row">
        <button
          type="button"
          title="이미지 또는 텍스트 파일 첨부"
          aria-label="파일 첨부"
          disabled={!ready || busy || pending}
          onClick={() => picker.current?.click()}
        >
          <Paperclip size={15} />
        </button>
        {native && running(session.status) && <button type="button" disabled={!ready||busy||pending||!text.trim()} onClick={steer}>실행 중 지시</button>}
        {running(session.status) && (
          <button
            type="button"
            disabled={
              !ready || busy || pending || !text.trim() || !!refs.length || !!files.length
            }
            onClick={() => void change("add")}
          >
            <ListPlus size={14} />
            대기열에 추가
          </button>
        )}
      </div>
      {choices && (
        <div className="composer-tools-row">
          <label>
            모델
            <select
              aria-label="모델"
              value={session.model ?? ""}
              disabled={!ready || busy || running(session.status)}
              onChange={(e) => option("model", e.target.value)}
            >
              {provider?.models?.map((m) => <option key={m}>{m}</option>)}
            </select>
          </label>
          <label>
            Agent 모드
            <select
              aria-label="Agent 모드"
              value={session.agent}
              disabled={!ready || busy || running(session.status)}
              onChange={(e) => option("agent", e.target.value)}
            >
              {provider?.agents?.map((m) => <option key={m}>{m}</option>)}
            </select>
          </label>
          {!!provider?.variants?.[session.model ?? ""]?.length && (
            <label>
              Variant
              <select
                aria-label="Variant"
                value={session.variant ?? ""}
                disabled={!ready || busy || running(session.status)}
                onChange={(e) =>
                  option("model", session.model!, e.target.value)
                }
              >
                <option value="">기본</option>
                {provider.variants[session.model!].map((v) => (
                  <option key={v}>{v}</option>
                ))}
              </select>
            </label>
          )}
        </div>
      )}
      {error && <p role="alert">{error}</p>}
    </section>
  );
}
