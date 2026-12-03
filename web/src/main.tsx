import { AddProject } from "./Projects";
import {
  filterSessions,
  sessionStatus,
  statusOptions,
  type Project,
} from "./state";
import {
  lazy,
  Suspense,
  useCallback,
  useEffect,
  useRef,
  useState,
} from "react";
import { createRoot } from "react-dom/client";
import { Dialog, DialogContent } from "./ui/dialog";
import * as Label from "@radix-ui/react-label";
import {
  Activity,
  ArrowLeft,
  ArrowRight,
  ArrowUp,
  Box,
  Braces,
  Check,
  ChevronRight,
  Cpu,
  FolderGit2,
  GitBranch,
  Layers3,
  LayoutDashboard,
  MessageSquare,
  PanelLeft,
  Plus,
  Radio,
  Search,
  Server,
  Square,
  Terminal,
  X,
} from "lucide-react";
import { useVirtualizer } from "@tanstack/react-virtual";
import {
  api,
  running,
  statusText,
  upsert,
  useStore,
  type Message,
  type Provider,
  type Session,
  type Snapshot,
} from "./state";
const Surface = lazy(() =>
  import("./Surface").then((m) => ({ default: m.Surface })),
);
import "./style.css";

function Brand() {
  return (
    <span className="brand">
      <b>
        <Terminal size={19} />
      </b>
      ez-code
    </span>
  );
}
function Dot({ on = true }: { on?: boolean }) {
  return <i className={"dot " + (on ? "on" : "")} />;
}
function Create({
  projects,
  project,
  providers,
  choose,
  open,
  setOpen,
  initial,
}: {
  projects: Project[];
  project: string;
  providers: Provider[];
  choose: (id: string) => void;
  open: boolean;
  setOpen: (v: boolean) => void;
  initial: string;
}) {
  const [id, setID] = useState(initial);
  const [target, setTarget] = useState(project || "demo");
  const p = providers.find((p) => p.id === id) ?? providers[0];
  const [agent, setAgent] = useState("build"),
    [model, setModel] = useState("demo/demo"),
    [title, setTitle] = useState(""),
    [err, setErr] = useState(""),
    [saving, setSaving] = useState(false);
  useEffect(() => {
    if (open) {
      setID(initial);
      setTarget(project || "demo");
      setTitle("");
      setErr("");
    }
  }, [open, initial, project]);
  useEffect(() => {
    setAgent(p?.agents[0] ?? "");
    setModel(p?.models[0] ?? "");
  }, [p?.id]);
  return (
    <Dialog open={open} onOpenChange={setOpen}>
      <DialogContent title="새 세션">
        <form
          onSubmit={async (e) => {
            e.preventDefault();
            if (!p || saving) return;
            setSaving(true);
            try {
              const res = await api<{ key: string }>("/api/sessions", {
                provider: p.id,
                project: target,
                agent,
                model,
                title,
              });
              choose(res.key);
              setOpen(false);
            } catch (e) {
              setErr(String(e));
            } finally {
              setSaving(false);
            }
          }}
        >
          <label>
            프로젝트
            <select value={target} onChange={(e) => setTarget(e.target.value)}>
              {projects.map((p) => (
                <option key={p.id} value={p.id}>
                  {p.name} · {p.directory}
                </option>
              ))}
            </select>
          </label>
          <Label.Root htmlFor="session-title">세션 이름</Label.Root>
          <input
            id="session-title"
            maxLength={80}
            value={title}
            onChange={(e) => setTitle(e.target.value)}
            placeholder="새 세션"
          />
          <label>
            Provider
            <select value={p?.id ?? ""} onChange={(e) => setID(e.target.value)}>
              {providers.map((v) => (
                <option key={v.id} value={v.id} disabled={!v.health.api}>
                  {v.name}
                </option>
              ))}
            </select>
          </label>
          <div className="fields">
            <label>
              모델
              <select value={model} onChange={(e) => setModel(e.target.value)}>
                {p?.models.map((m) => (
                  <option key={m}>{m}</option>
                ))}
              </select>
            </label>
            <label>
              Agent 모드
              <select value={agent} onChange={(e) => setAgent(e.target.value)}>
                {p?.agents.map((a) => (
                  <option key={a}>{a}</option>
                ))}
              </select>
            </label>
          </div>
          {err && <p role="alert">{err}</p>}
          <button className="primary" disabled={saving || !p?.health.api}>
            {saving ? "생성 중…" : "세션 만들기"}
            <ArrowRight size={15} />
          </button>
        </form>
      </DialogContent>
    </Dialog>
  );
}
function Login({ done }: { done: () => void }) {
  const [code, setCode] = useState(""),
    [error, setError] = useState("");
  return (
    <main className="login">
      <section>
        <Brand />
        <h1>로컬 브라우저 연결</h1>
        <p>
          터미널에서 <code>./scripts/dev pair</code>를 실행하고 일회용 코드를
          입력하세요.
        </p>
        <form
          onSubmit={async (e) => {
            e.preventDefault();
            try {
              await api("/auth/pair", { code });
              done();
            } catch (e) {
              setError(String(e));
            }
          }}
        >
          <label>
            페어링 코드
            <input
              autoFocus
              autoComplete="one-time-code"
              value={code}
              onChange={(e) => setCode(e.target.value)}
            />
          </label>
          {error && <p role="alert">{error}</p>}
          <button className="primary">
            연결하기
            <ArrowRight size={16} />
          </button>
        </form>
      </section>
    </main>
  );
}
function History({ messages }: { messages: Message[] }) {
  const ref = useRef<HTMLDivElement>(null),
    stick = useRef(true);
  const v = useVirtualizer({
    count: messages.length,
    getScrollElement: () => ref.current,
    estimateSize: () => 110,
    overscan: 5,
    getItemKey: (i) => messages[i].id,
  });
  useEffect(() => {
    if (stick.current && messages.length)
      v.scrollToIndex(messages.length - 1, { align: "end" });
  }, [messages, v]);
  return (
    <div
      className="history"
      ref={ref}
      onScroll={() => {
        const n = ref.current;
        if (n)
          stick.current = n.scrollHeight - n.scrollTop - n.clientHeight < 120;
      }}
    >
      {messages.length === 0 ? (
        <div className="empty">
          <MessageSquare />
          <h3>대화를 시작하세요</h3>
          <p>아래에서 로컬 데모 모델에 메시지를 보낼 수 있어요.</p>
        </div>
      ) : (
        <div style={{ height: v.getTotalSize(), position: "relative" }}>
          {v.getVirtualItems().map((item) => {
            const m = messages[item.index];
            return (
              <article
                key={m.id}
                ref={v.measureElement}
                data-index={item.index}
                style={{
                  position: "absolute",
                  width: "100%",
                  transform: "translateY(" + item.start + "px)",
                }}
              >
                <div className={"avatar " + m.role}>
                  {m.role === "user" ? "나" : <Terminal size={16} />}
                </div>
                <div>
                  <strong>{m.role === "user" ? "사용자" : "OpenCode"}</strong>
                  <p>{m.text || "…"}</p>
                </div>
              </article>
            );
          })}
        </div>
      )}
    </div>
  );
}
function App() {
  const providers = useStore((s) => s.providers),
    sessions = useStore((s) => s.sessions),
    connected = useStore((s) => s.connected);
  const [auth, setAuth] = useState<"load" | "pair" | "ok">("load"),
    [retry, setRetry] = useState(0),
    [error, setError] = useState("");
  const [key, setKey] = useState(() => localStorage.getItem("ez.active") ?? ""),
    [mobileNav, setNav] = useState(false);
  const [query, setQuery] = useState(""),
    [status, setStatus] = useState(""),
    [projectID, setProjectID] = useState(
      () => localStorage.getItem("ez.project") ?? "",
    ),
    [adding, setAdding] = useState(false),
    [groupBy, setGroupBy] = useState(
      () => localStorage.getItem("ez.sessionGroups") || "project",
    ),
    [dialog, setDialog] = useState(false),
    [preferred, setPreferred] = useState("");
  const [messages, setMessages] = useState<Message[]>([]),
    [draft, setDraft] = useState(""),
    [sending, setSending] = useState(false);
  const [generation, setGeneration] = useState("");
  const projects = useStore((s) => s.projects),
    cloneRoot = useStore((s) => s.cloneRoot);
  const project = projects.find((p) => p.id === projectID);
  const active = sessions.find((s) => s.key === key),
    provider = providers.find((p) => p.id === active?.provider);
  const choose = useCallback((id: string) => {
    setKey(id);
    localStorage.setItem("ez.active", id);
    setNav(false);
    setError("");
    setDraft("");
    setMessages([]);
  }, []);
  const changeProject = (id: string) => {
    setProjectID(id);
    localStorage.setItem("ez.project", id);
    choose("");
  };
  const create = (id = "") => {
    setPreferred(id || providers.find((p) => p.health.api)?.id || "");
    setDialog(true);
  };
  useEffect(() => {
    let live = true;
    api<Snapshot>("/api/state")
      .then((s) => {
        if (live) {
          useStore.setState({
            projects: s.projects,
            cloneRoot: s.cloneRoot,
            providers: s.providers,
            sessions: s.sessions,
          });
          setAuth("ok");
          setError("");
        }
      })
      .catch((e) => {
        if (live) {
          if (e.status === 401) setAuth("pair");
          else setError(String(e));
        }
      });
    return () => {
      live = false;
    };
  }, [retry]);
  useEffect(() => {
    if (auth !== "ok") return;
    const ctrl = new AbortController();
    let pending = false,
      busy = false,
      timer: ReturnType<typeof setTimeout> | undefined;
    const refresh = async () => {
      if (!key || ctrl.signal.aborted) return;
      if (busy) {
        pending = true;
        return;
      }
      busy = true;
      try {
        const d = await api<{ messages: Message[] }>(
          "/api/sessions/" + encodeURIComponent(key),
          undefined,
          ctrl.signal,
        );
        if (!ctrl.signal.aborted) setMessages(d.messages);
      } catch (e) {
        if (!ctrl.signal.aborted) setError(String(e));
      } finally {
        busy = false;
        if (pending) {
          pending = false;
          schedule();
        }
      }
    };
    const schedule = () => {
      if (!timer)
        timer = setTimeout(() => {
          timer = undefined;
          void refresh();
        }, 100);
    };
    const es = new EventSource(
      "/api/events?session=" + encodeURIComponent(key),
    );
    es.onopen = () => useStore.setState({ connected: true });
    es.onerror = () => useStore.setState({ connected: false });
    es.addEventListener("snapshot", (e) => {
      const d: Snapshot = JSON.parse(e.data);
      useStore.setState({
        projects: d.projects,
        cloneRoot: d.cloneRoot,
        providers: d.providers,
        sessions: d.sessions,
      });
      setGeneration(d.epoch);
      schedule();
    });
    es.addEventListener("projects", (e) =>
      useStore.setState({ projects: JSON.parse(e.data) }),
    );
    es.addEventListener("providers", (e) =>
      useStore.setState({ providers: JSON.parse(e.data) }),
    );
    es.addEventListener("session", (e) => {
      const d: Session = JSON.parse(e.data);
      useStore.setState((s) => ({ sessions: upsert(s.sessions, d) }));
      if (d.key === key) schedule();
    });
    es.addEventListener("remove", (e) => {
      const id = JSON.parse(e.data);
      useStore.setState((s) => ({
        sessions: s.sessions.filter((x) => x.key !== id),
      }));
      if (key === id) choose("");
    });
    es.addEventListener("text", (e) => {
      const msg: Message = JSON.parse(e.data);
      setMessages((old) =>
        old.some((m) => m.id === msg.id)
          ? old.map((m) => (m.id === msg.id ? msg : m))
          : [...old, msg],
      );
    });
    es.addEventListener("detail", schedule);
    es.addEventListener("resync", schedule);
    return () => {
      es.close();
      ctrl.abort();
      clearTimeout(timer);
    };
  }, [auth, key, choose]);
  const send = async () => {
    if (
      !active ||
      !provider?.health.api ||
      !connected ||
      running(active.status) ||
      !draft.trim() ||
      sending
    )
      return;
    setSending(true);
    try {
      await api("/api/sessions/" + encodeURIComponent(key) + "/prompt", {
        text: draft,
      });
      setDraft("");
      setError("");
    } catch (e) {
      setError(String(e));
    } finally {
      setSending(false);
    }
  };
  if (auth === "pair") return <Login done={() => setRetry((n) => n + 1)} />;
  if (auth === "load")
    return (
      <main className="login">
        <section>
          <Brand />
          <p>{error || "프로젝트에 연결 중…"}</p>
          {error && (
            <button onClick={() => setRetry((n) => n + 1)}>다시 연결</button>
          )}
        </section>
      </main>
    );
  const selected = filterSessions(
    sessions,
    projects,
    providers,
    project?.id ?? "",
    status,
    query,
  );
  const ordered = [...selected].sort((a, b) => b.updated - a.updated);
  const groups =
    groupBy === "project"
      ? projects.map((p) => ({
          id: p.id,
          name: p.name,
          description: p.directory,
          items: selected.filter((s) => s.project === p.id),
        }))
      : Object.entries(statusOptions).map(([id, name]) => ({
          id,
          name,
          description: name,
          items: selected.filter((s) => sessionStatus(s, providers) === id),
        }));
  const currentName =
    projects.find((p) => p.id === active?.project)?.name ??
    project?.name ??
    "전체 프로젝트";
  const version = (id: string) =>
    providers.find((p) => p.id === id)?.version.split(".")[0] ?? "?";
  const observedStatus = (s: Session) =>
    providers.find((p) => p.id === s.provider)?.health.api
      ? statusText(s.status)
      : "오프라인";
  const online = providers.filter(
    (p) => p.health.api && p.health.stream,
  ).length;
  return (
    <div className={"app " + (mobileNav ? "show-nav" : "")}>
      <header>
        <Brand />
        <i className="slash">/</i>
        <span className="topname">프로젝트</span>
        <div className="spacer" />
        <span className="connection">
          <Dot on={connected} />
          {connected ? "Daemon 연결됨" : "다시 연결 중"}
        </span>
      </header>
      <div className="layout">
        <aside>
          <div className="side-title">
            프로젝트
            <button
              className="mobile icon"
              aria-label="목록 닫기"
              onClick={() => setNav(false)}
            >
              <X size={16} />
            </button>
          </div>
          <div className="project-picker">
            <select
              aria-label="프로젝트 필터"
              value={project?.id ?? ""}
              onChange={(e) => {
                changeProject(e.target.value);
                setNav(mobileNav);
              }}
            >
              <option value="">전체 프로젝트</option>
              {projects.map((p) => (
                <option key={p.id} value={p.id}>
                  {p.name} · {p.directory}
                </option>
              ))}
            </select>
            <button
              className="icon"
              onClick={() => setAdding(true)}
              aria-label="프로젝트 등록"
            >
              <Plus size={18} />
            </button>
          </div>
          <button
            className={"nav " + (!active ? "selected" : "")}
            onClick={() => choose("")}
          >
            <LayoutDashboard size={16} />
            프로젝트 개요
          </button>
          <div className="side-title sessions-heading">
            세션 <span>{selected.length}</span>
            <button
              className="icon"
              aria-label="새 세션 추가"
              onClick={() => create()}
            >
              <Plus size={17} />
            </button>
          </div>
          <div className="search">
            <Search size={15} />
            <input
              value={query}
              onChange={(e) => setQuery(e.target.value)}
              placeholder="세션 검색"
              aria-label="세션 검색"
            />
          </div>
          <div className="list-controls">
            <select
              className="status-select"
              aria-label="세션 목록 보기"
              value={groupBy}
              onChange={(e) => {
                setGroupBy(e.target.value);
                localStorage.setItem("ez.sessionGroups", e.target.value);
              }}
            >
              <option value="project">프로젝트별</option>
              <option value="status">상태별</option>
            </select>
            <select
              className="status-select"
              aria-label="세션 상태 필터"
              value={status}
              onChange={(e) => setStatus(e.target.value)}
            >
              <option value="">모든 상태</option>
              {Object.entries(statusOptions).map(([value, label]) => (
                <option key={value} value={value}>
                  {label}
                </option>
              ))}
            </select>
          </div>
          <div className="session-list">
            {groups
              .filter((group) => group.items.length > 0)
              .map((group) => (
                <div key={group.id}>
                  <div className="session-group" title={group.description}>
                    {groupBy === "project" ? (
                      <FolderGit2 size={13} />
                    ) : (
                      <Activity size={13} />
                    )}{" "}
                    {group.name}
                    <small>{group.items.length}</small>
                  </div>
                  {group.items.map((s) => (
                    <button
                      className={"session " + (s.key === key ? "selected" : "")}
                      key={s.key}
                      onClick={() => choose(s.key)}
                    >
                      <MessageSquare size={14} />
                      <span>{s.title}</span>
                      <small>
                        {groupBy === "status"
                          ? projects.find((p) => p.id === s.project)?.name
                          : observedStatus(s)}{" "}
                        · v{version(s.provider)}
                      </small>
                    </button>
                  ))}
                </div>
              ))}
            {selected.length === 0 && (
              <p className="hint">
                {query || status
                  ? "일치하는 세션이 없습니다."
                  : "아직 세션이 없습니다."}
              </p>
            )}
          </div>
          <div className="side-bottom">
            <div className="side-title">
              연결된 Provider{" "}
              <span>
                {online}/{providers.length}
              </span>
            </div>
            {providers.map((p) => (
              <div className="provider-row" key={p.id}>
                <Cpu size={15} />
                <span>{p.name}</span>
                <Dot on={p.health.api && p.health.stream} />
              </div>
            ))}
          </div>
        </aside>
        <main className="main">
          <div className="breadcrumb">
            <button
              className="mobile icon"
              aria-label="세션 목록 열기"
              onClick={() => setNav(true)}
            >
              <PanelLeft size={17} />
            </button>
            <FolderGit2 size={14} />
            {currentName}
            <ChevronRight size={13} />
            {active ? "세션" : "개요"}
          </div>
          {error && (
            <div className="error" role="alert">
              {error}
              <button
                className="icon"
                onClick={() => setError("")}
                aria-label="오류 닫기"
              >
                <X size={14} />
              </button>
            </div>
          )}
          {active && provider ? (
            <section className="chat">
              <div className="chat-title">
                <button
                  className="icon"
                  onClick={() => choose("")}
                  aria-label="개요로 돌아가기"
                >
                  <ArrowLeft size={18} />
                </button>
                <div>
                  <div className="eyebrow">
                    <MessageSquare size={13} />
                    세션
                  </div>
                  <h1>{active.title}</h1>
                </div>
                <div className="spacer" />
                <div className="surface-wrap">
                  <Activity size={14} />
                  <Suspense fallback="연결 중">
                    <Surface
                      key={generation + key}
                      id={key}
                      revision={active.status + provider.health.api + connected}
                    />
                  </Suspense>
                </div>
              </div>
              <div className="chat-meta">
                <Cpu size={14} />
                {provider.name}
                <i />
                demo/demo
                <i />
                {active.agent || "기본"}
              </div>
              <History messages={messages} />
              <form
                className="composer"
                onSubmit={(e) => {
                  e.preventDefault();
                  void send();
                }}
              >
                <textarea
                  aria-label="메시지"
                  placeholder="메시지를 입력하세요…"
                  value={draft}
                  onChange={(e) => setDraft(e.target.value)}
                  onKeyDown={(e) => {
                    if (
                      e.key === "Enter" &&
                      !e.shiftKey &&
                      !e.nativeEvent.isComposing
                    ) {
                      e.preventDefault();
                      void send();
                    }
                  }}
                />
                <div>
                  <span>
                    <Dot on={provider.health.api} />
                    로컬 데모 모델
                  </span>
                  {running(active.status) ? (
                    <button
                      type="button"
                      onClick={() =>
                        api("/api/sessions/" + key + "/interrupt", {}).catch(
                          (e) => setError(String(e)),
                        )
                      }
                    >
                      <Square size={14} />
                      중단
                    </button>
                  ) : (
                    <button
                      className="primary"
                      aria-label="메시지 보내기"
                      disabled={
                        !draft.trim() || !provider.health.api || sending
                      }
                    >
                      <ArrowUp size={17} />
                    </button>
                  )}
                </div>
              </form>
            </section>
          ) : (
            <section className="overview">
              <div className="eyebrow">
                <GitBranch size={14} />
                프로젝트
              </div>
              <div className="overview-title">
                <h1>{currentName}</h1>
                <button className="primary" onClick={() => create()}>
                  <Plus size={16} />새 세션
                </button>
              </div>
              <div className="path">
                <FolderGit2 size={14} />
                {project?.directory ??
                  "등록된 프로젝트 " + projects.length + "개"}
              </div>
              <div className="section-heading">
                <h2>
                  <Server size={17} />
                  Provider
                </h2>
                <small>{online}개 연결됨</small>
              </div>
              <div className="provider-grid">
                {providers.map((p, i) => (
                  <div className={"card c" + i} key={p.id}>
                    <div className="line">
                      <div className="chip">
                        <Braces size={20} />
                      </div>
                      <small className="pill">
                        <Dot on={p.health.api && p.health.stream} />
                        {p.health.api && p.health.stream
                          ? "온라인"
                          : "오프라인"}
                      </small>
                    </div>
                    <h3>{p.name}</h3>
                    <code>{p.id}</code>
                    <button
                      onClick={() => create(p.id)}
                      disabled={!p.health.api}
                    >
                      세션 생성
                      <ArrowRight size={14} />
                    </button>
                  </div>
                ))}
              </div>
              <div className="section-heading">
                <h2>
                  <Layers3 size={17} />
                  최근 세션
                </h2>
                <small>{selected.length}개</small>
              </div>
              <div className="recent">
                {ordered.slice(0, 8).map((s) => (
                  <button key={s.key} onClick={() => choose(s.key)}>
                    <MessageSquare size={16} />
                    <strong>{s.title}</strong>
                    <code>
                      {projects.find((p) => p.id === s.project)?.name} · v
                      {version(s.provider)}
                    </code>
                    <small>{observedStatus(s)}</small>
                    <ChevronRight size={14} />
                  </button>
                ))}
                {!ordered.length && (
                  <div className="empty">
                    <Box />
                    <h3>
                      {status || query
                        ? "일치하는 세션이 없습니다."
                        : "첫 세션을 만들어 보세요"}
                    </h3>
                    <p>
                      {status || query
                        ? "검색어나 상태 필터를 변경하세요."
                        : "Provider를 선택하면 이곳에서 대화를 이어갈 수 있어요."}
                    </p>
                  </div>
                )}
              </div>
            </section>
          )}
        </main>
      </div>
      <footer>
        <span>
          <GitBranch size={13} /> {currentName}
        </span>
        <span>
          <Radio size={12} />
          {online} Provider
        </span>
        <span className="spacer" />
        <span>
          <Check size={12} />
          로컬 환경
        </span>
      </footer>
      <AddProject
        open={adding}
        onOpenChange={setAdding}
        cloneRoot={cloneRoot}
        registered={(p) => {
          useStore.setState((s) => ({
            projects: [...s.projects.filter((o) => o.id !== p.id), p].sort(
              (a, b) => a.name.localeCompare(b.name),
            ),
          }));
          changeProject(p.id);
        }}
      />
      <Create
        projects={projects}
        project={project?.id ?? ""}
        providers={providers}
        choose={choose}
        open={dialog}
        setOpen={setDialog}
        initial={preferred}
      />
    </div>
  );
}
createRoot(document.getElementById("root")!).render(<App />);
