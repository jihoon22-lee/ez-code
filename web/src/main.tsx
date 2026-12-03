import { AttentionInbox, invalidateAttention } from "./Attention";
import { Dashboard } from "./Dashboard";
import {
  GlobalTasks,
  SessionExecution,
  invalidateExecution,
} from "./Execution";
import { Unregister } from "./Unregister";
import { AddProject } from "./Projects";
import {
  ProjectListControls,
  ProjectSettings,
  visibleProjects,
  type ProjectSort,
} from "./ProjectSettings";
import { LastObserved, ProviderSettings } from "./ProviderSettings";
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
  Bell,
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
  Settings,
  Square,
  Terminal,
  X,
} from "lucide-react";
import { useVirtualizer } from "@tanstack/react-virtual";
import {
  api,
  filterSessions,
  findProject,
  hasWorkspaceRegistry,
  providerOnline,
  running,
  sessionConnection,
  sessionOptionsAvailable,
  sessionStatus,
  statusOptions,
  statusText,
  upsert,
  useStore,
  type Message,
  type Project,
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
  setOpen,
  initial,
  openProviderSettings,
}: {
  projects: Project[];
  project: string;
  providers: Provider[];
  choose: (id: string, project?: string) => void;
  setOpen: (v: boolean) => void;
  initial: string;
  openProviderSettings: () => void;
}) {
  const [target, setTarget] = useState(
    project || projects.find((p) => p.id === "demo")?.id || projects[0]?.id || "",
  );
  const online = providers.filter(providerOnline);
  function choices(target: string, preferred: string) {
    const defaults = projects.find((project) => project.id === target);
    const id = preferred || defaults?.defaultProvider || online[0]?.id || "";
    const provider = providers.find((provider) => provider.id === id);
    const useDefaults = id === defaults?.defaultProvider;
    return {
      id,
      agent: (useDefaults && defaults?.defaultAgent) || provider?.agents?.[0] || "",
      model: (useDefaults && defaults?.defaultModel) || provider?.models?.[0] || "",
    };
  }
  const [{ id, agent, model }, setOptions] = useState(() => choices(target, initial));
  const [workspace, setWorkspace] = useState("");
  const paths = projects.find((p) => p.id === target)?.workspaces ?? [];
  const work = paths.find((w) => w.id === workspace) ?? paths[0];
  const p = online.find((p) => p.id === id);
  const [title, setTitle] = useState(""),
    [err, setErr] = useState(""),
    [saving, setSaving] = useState(false);
  const validModel = !!p?.models?.includes(model);
  const validAgent = !!p?.agents?.includes(agent);
  return (
    <Dialog open onOpenChange={setOpen}>
      <DialogContent title="새 세션">
        <form
          onSubmit={async (e) => {
            e.preventDefault();
            if (!p || !work || !validModel || !validAgent || saving) return;
            const current = useStore
              .getState()
              .providers.find((provider) => provider.id === id);
            if (
              !providerOnline(current) ||
              current.epoch !== p.epoch ||
              !current.models?.includes(model) ||
              !current.agents?.includes(agent)
            ) {
              setErr(
                "Provider 상태가 바뀌었습니다. Provider와 옵션을 확인하세요.",
              );
              return;
            }
            setSaving(true);
            try {
              const res = await api<{ key: string }>("/api/sessions", {
                provider: id,
                project: target,
                workspace: work?.id,
                agent,
                model,
                title,
              });
              choose(res.key, target);
              setOpen(false);
            } catch (e) {
              setErr(String(e));
            } finally {
              setSaving(false);
            }
          }}
        >
          <label>
            <span id="session-project-label">프로젝트</span>
            <select
              aria-labelledby="session-project-label"
              value={target}
              onChange={(e) => {
                setTarget(e.target.value);
                setWorkspace("");
                setOptions(choices(e.target.value, initial));
                setErr("");
              }}
            >
              {projects.map((p) => (
                <option key={p.id} value={p.id}>
                  {p.name} · {p.directory}
                </option>
              ))}
            </select>
          </label>
          <label>
            <span id="session-workspace-label">작업 경로 (Workspace)</span>
            <select
              aria-labelledby="session-workspace-label"
              value={work?.id ?? ""}
              onChange={(e) => setWorkspace(e.target.value)}
            >
              {paths.map((w) => (
                <option key={w.id} value={w.id}>
                  {w.directory}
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
            <select
              aria-label="Provider"
              value={p?.id ?? ""}
              disabled={!online.length}
              onChange={(e) => {
                setOptions(choices(target, e.target.value));
                setErr("");
              }}
            >
              {!p && (
                <option value="" disabled>
                  {online.length ? "Provider 선택" : "실행 중인 Provider 없음"}
                </option>
              )}
              {online.map((v) => (
                <option key={v.id} value={v.id}>
                  {v.name}
                </option>
              ))}
            </select>
          </label>
          {p && (
            <div className="fields">
              <label>
                모델
                <select
                  value={validModel ? model : ""}
                  onChange={(e) => setOptions((before) => ({ ...before, model: e.target.value }))}
                >
                  {!validModel && (
                    <option value="" disabled>
                      모델 선택
                    </option>
                  )}
                  {p.models?.map((m) => (
                    <option key={m}>{m}</option>
                  ))}
                </select>
              </label>
              <label>
                Agent 모드
                <select
                  value={validAgent ? agent : ""}
                  onChange={(e) => setOptions((before) => ({ ...before, agent: e.target.value }))}
                >
                  {!validAgent && (
                    <option value="" disabled>
                      모드 선택
                    </option>
                  )}
                  {p.agents?.map((a) => (
                    <option key={a}>{a}</option>
                  ))}
                </select>
              </label>
            </div>
          )}
          {!online.length ? (
            <div className="provider-create-notice" role="status">
              <p>새 세션을 만들려면 Provider를 시작하세요.</p>
              <button type="button" onClick={openProviderSettings}>
                Provider 설정 열기 <ArrowRight size={14} />
              </button>
            </div>
          ) : !p && id ? (
            <div className="provider-create-notice" role="status">
              <p>선택한 Provider가 오프라인입니다. 시작하거나 사용 가능한 Provider를 선택하세요.</p>
              <button type="button" onClick={openProviderSettings}>
                Provider 설정 열기 <ArrowRight size={14} />
              </button>
            </div>
          ) : p && (!p.models?.length || !p.agents?.length) ? (
            <div className="provider-create-notice" role="status">
              <p>
                이 Provider에서 사용 가능한 모델과 Agent 모드를 확인할 수
                없습니다.
              </p>
              <button type="button" onClick={openProviderSettings}>
                Provider 설정 열기 <ArrowRight size={14} />
              </button>
            </div>
          ) : p && (!validModel || !validAgent) ? (
            <p role="status">
              저장된 모델 또는 Agent 모드를 사용할 수 없습니다. 사용할 옵션을 다시 선택하세요.
            </p>
          ) : null}
          {err && <p role="alert">{err}</p>}
          <button
            className="primary"
            disabled={saving || !work || !p || !validModel || !validAgent}
          >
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
function History({
  messages,
  assistant,
}: {
  messages: Message[];
  assistant: string;
}) {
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
          <p>아래에서 메시지를 보낼 수 있어요.</p>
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
                  <strong>{m.role === "user" ? "사용자" : assistant}</strong>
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
  const [liveEvents] = useState(() => new EventTarget());
  const providers = useStore((s) => s.providers),
    sessions = useStore((s) => s.sessions),
    connected = useStore((s) => s.connected),
    generation = useStore((s) => s.generation);
  const [auth, setAuth] = useState<"load" | "pair" | "ok">("load"),
    [retry, setRetry] = useState(0),
    [error, setError] = useState("");
  const [key, setKey] = useState(() => localStorage.getItem("ez.active") ?? ""),
    [mobileNav, setNav] = useState(false);
  const selection = useRef({ key });
  const [query, setQuery] = useState(""),
    [status, setStatus] = useState(""),
    [projectID, setProjectID] = useState(
      () => localStorage.getItem("ez.project") ?? "",
    ),
    [adding, setAdding] = useState(false),
    [editingProject, setEditingProject] = useState(false),
    [removing, setRemoving] = useState(false),
    [collapsed, setCollapsed] = useState<Set<string>>(() => new Set()),
    [groupBy, setGroupBy] = useState(
      () => localStorage.getItem("ez.sessionGroups") || "project",
    ),
    [dialog, setDialog] = useState(false),
    [preferred, setPreferred] = useState("");
  const [projectSearch, setProjectSearch] = useState("");
  const [projectSort, setProjectSort] = useState<ProjectSort>(() => {
    const saved = localStorage.getItem("ez.projectSort");
    return saved === "name" || saved === "path" ? saved : "saved";
  });
  const updateProjectSort = (sort: ProjectSort) => {
    localStorage.setItem("ez.projectSort", sort);
    setProjectSort(sort);
  };
  const [attentionScope, setAttentionScope] = useState<string | null>(null);
  const [settingsMenu, setSettingsMenu] = useState(false),
    [providerSettings, setProviderSettings] = useState(false);
  const [history, setHistory] = useState<{
    scope: string;
    messages: Message[];
    error: string;
  }>();
  const [draft, setDraft] = useState(""),
    [sending, setSending] = useState(() => new Set<string>());
  const projects = useStore((s) => s.projects),
    cloneRoot = useStore((s) => s.cloneRoot);
  const project = findProject(projects, projectID);
  const displayedProjects = visibleProjects(projects, projectSearch, projectSort);
  const updateProjects = (changed: Project[]) => {
    useStore.setState((state) => {
      const next = new Map(state.projects.map((project) => [project.id, project]));
      for (const project of changed) next.set(project.id, project);
      return { projects: [...next.values()] };
    });
  };
  const active = sessions.find((s) => s.key === key),
    provider = providers.find((p) => p.id === active?.provider);
  const scope = sessionConnection({ sessions, providers, generation }, key);
  const canPrompt =
    !!active && !!provider && sessionOptionsAvailable(active, provider);
  const currentHistory = history?.scope === scope ? history : undefined;
  const choose = useCallback((id: string) => {
    if (selection.current.key !== id) {
      selection.current = { key: id };
      setKey(id);
      setDraft("");
      setHistory(undefined);
    }
    localStorage.setItem("ez.active", id);
    setNav(false);
    setProviderSettings(false);
    setError("");
  }, []);
  const changeProject = (id: string) => {
    setProjectID(id);
    choose("");
  };
  const currentProjectID = project?.id ?? projectID;
  useEffect(() => {
    if (auth !== "ok") return;
    if (currentProjectID) localStorage.setItem("ez.project", currentProjectID);
    else localStorage.removeItem("ez.project");
    if (currentProjectID !== projectID) setProjectID(currentProjectID);
  }, [auth, currentProjectID, projectID]);
  const create = (id = "") => {
    if (!projects.length && providers.some(providerOnline)) {
      setAdding(true);
      return;
    }
    setPreferred(id);
    setDialog(true);
  };
  const openProviderSettings = () => {
    setSettingsMenu(false);
    setDialog(false);
    setNav(false);
    setProviderSettings(true);
  };
  const verifyRegistry = useCallback((projects: unknown) => {
    if (hasWorkspaceRegistry(projects)) return true;
    useStore.setState({ connected: false });
    setAuth("load");
    setError("이 웹 앱과 호환되는 Daemon 버전이 필요합니다.");
    return false;
  }, []);
  useEffect(() => {
    let live = true;
    api<Snapshot>("/api/state")
      .then((s) => {
        if (live && verifyRegistry(s.projects)) {
          const last = localStorage.getItem("ez.active");
          if (last && !s.sessions.some((row) => row.key === last)) {
            localStorage.removeItem("ez.active");
            selection.current = { key: "" };
            setKey("");
          }
          setProjectID((id) => findProject(s.projects, id)?.id ?? "");

          useStore.setState({
            projects: s.projects,
            cloneRoot: s.cloneRoot,
            providers: s.providers,
            sessions: s.sessions,
            generation: s.epoch,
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
  }, [retry, verifyRegistry]);
  useEffect(() => {
    if (auth !== "ok") return;
    const ctrl = new AbortController();
    const visit = selection.current;
    const alive = () => !ctrl.signal.aborted && selection.current === visit;
    const currentScope = () => sessionConnection(useStore.getState(), key);
    let latestTextSeq = 0;
    let pending = false,
      busy = false,
      timer: ReturnType<typeof setTimeout> | undefined;
    const refresh = async () => {
      const scope = currentScope();
      if (!scope || !alive()) return;
      if (busy) {
        pending = true;
        return;
      }
      busy = true;
      try {
        const since = latestTextSeq;
        const d = await api<{ messages: Message[]; revision: number }>(
          "/api/sessions/" + encodeURIComponent(key),
          undefined,
          ctrl.signal,
        );
        if (alive() && currentScope() === scope) {
          if (since === latestTextSeq) {
            setHistory({ scope, messages: d.messages ?? [], error: "" });
          } else {
            pending = true;
          }
        }
      } catch (e) {
        if (alive() && currentScope() === scope) {
          setHistory((old) => ({
            scope,
            messages: old?.scope === scope ? old.messages : [],
            error:
              e instanceof Error ? e.message : "대화를 불러오지 못했습니다.",
          }));
        }
      } finally {
        busy = false;
        if (pending) {
          pending = false;
          schedule();
        }
      }
    };
    const schedule = () => {
      if (alive() && !timer)
        timer = setTimeout(() => {
          timer = undefined;
          void refresh();
        }, 100);
    };
    const es = new EventSource(
      "/api/events?session=" + encodeURIComponent(key),
    );
    es.onopen = () => {
      if (alive()) {
        useStore.setState({ connected: true });
        invalidateExecution(liveEvents);
        invalidateAttention(liveEvents);
      }
    };
    es.onerror = () => {
      if (alive()) useStore.setState({ connected: false });
    };
    es.addEventListener("snapshot", (e) => {
      if (!alive()) return;
      const d: Snapshot = JSON.parse(e.data);
      if (!verifyRegistry(d.projects)) return;
      useStore.setState({
        projects: d.projects,
        cloneRoot: d.cloneRoot,
        providers: d.providers,
        sessions: d.sessions,
        generation: d.epoch,
      });
      if (!currentScope()) setHistory(undefined);
      invalidateExecution(liveEvents);
      invalidateAttention(liveEvents);
      schedule();
    });
    es.addEventListener("projects", (e) => {
      if (!alive()) return;
      const projects: Project[] = JSON.parse(e.data);
      if (verifyRegistry(projects)) {
        useStore.setState({ projects });
        invalidateExecution(liveEvents);
        invalidateAttention(liveEvents);
      }
    });
    es.addEventListener("providers", (e) => {
      if (!alive()) return;
      const previous = currentScope();
      useStore.setState({ providers: JSON.parse(e.data) });
      const next = currentScope();
      if (!next) setHistory(undefined);
      if (next && next !== previous) schedule();
      invalidateExecution(liveEvents);
      invalidateAttention(liveEvents);
    });
    es.addEventListener("session", (e) => {
      if (!alive()) return;
      const d: Session = JSON.parse(e.data);
      useStore.setState((s) => ({ sessions: upsert(s.sessions, d) }));
      if (d.key === key) schedule();
    });
    es.addEventListener("remove", (e) => {
      if (!alive()) return;
      const id = JSON.parse(e.data);
      useStore.setState((s) => ({
        sessions: s.sessions.filter((x) => x.key !== id),
      }));
      if (key === id) choose("");
      invalidateExecution(liveEvents, id);
      invalidateAttention(liveEvents);
    });
    es.addEventListener("text", (e) => {
      const scope = currentScope();
      if (!scope || !alive()) return;
      latestTextSeq++;
      const msg: Message = JSON.parse(e.data);
      setHistory((old) => {
        const messages = old?.scope === scope ? old.messages : [];
        return {
          scope,
          messages: messages.some((m) => m.id === msg.id)
            ? messages.map((m) => (m.id === msg.id ? msg : m))
            : [...messages, msg],
          error: "",
        };
      });
    });
    es.addEventListener("detail", schedule);
    es.addEventListener("execution", (e) => {
      if (!alive()) return;
      const data: { session: string } = JSON.parse(e.data);
      invalidateExecution(liveEvents, data.session);
    });
    es.addEventListener("attention", () => {
      if (alive()) invalidateAttention(liveEvents);
    });
    es.addEventListener("resync", () => {
      schedule();
      if (alive()) {
        invalidateExecution(liveEvents);
        invalidateAttention(liveEvents);
      }
    });
    return () => {
      es.close();
      ctrl.abort();
      clearTimeout(timer);
    };
  }, [auth, key, choose, liveEvents, verifyRegistry]);
  const send = async () => {
    const latest = useStore.getState();
    const current = latest.sessions.find((session) => session.key === key);
    const serving = latest.providers.find(
      (provider) => provider.id === current?.provider,
    );
    if (
      !current ||
      !serving ||
      !sessionOptionsAvailable(current, serving) ||
      !scope ||
      scope !== sessionConnection(latest, key) ||
      !connected ||
      running(current.status) ||
      !draft.trim() ||
      sending.has(key)
    )
      return;
    const visit = selection.current;
    const sameSession = () =>
      selection.current === visit &&
      scope === sessionConnection(useStore.getState(), key);
    setSending((pending) => new Set(pending).add(key));
    try {
      await api("/api/sessions/" + encodeURIComponent(key) + "/prompt", {
        text: draft,
      });
      if (sameSession()) {
        setDraft("");
        setError("");
      }
    } catch (e) {
      if (sameSession()) setError(String(e));
    } finally {
      setSending((pending) => {
        const next = new Set(pending);
        next.delete(key);
        return next;
      });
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
  const visibleProjectIDs = new Set(displayedProjects.map((p) => p.id));
  const sidebarSessions = project || !projectSearch.trim()
    ? selected
    : selected.filter((s) => visibleProjectIDs.has(s.project));
  const ordered = [...selected].sort((a, b) => b.updated - a.updated);
  const groups =
    groupBy === "project"
      ? (project ? [project] : displayedProjects)
          .map((p) => ({
            id: p.id,
            name: p.name,
            description: p.directory,
            items: selected.filter((s) => s.project === p.id),
            workspaces: p.workspaces.length > 1 ? p.workspaces : [],
          }))
      : Object.entries(statusOptions).map(([id, name]) => ({
          id,
          name,
          description: name,
          items: sidebarSessions.filter((s) => sessionStatus(s, providers) === id),
          workspaces: [],
        }));
  const activeProject = projects.find((p) => p.id === active?.project);
  const activeWorkspace = activeProject?.workspaces.find(
    (w) => w.id === active?.workspace,
  );
  const currentName = activeProject?.name ?? project?.name ?? "전체 프로젝트";
  const version = (id: string) =>
    providers.find((p) => p.id === id)?.version.split(".")[0] ?? "?";
  const observedStatus = (s: Session) =>
    providerOnline(providers.find((p) => p.id === s.provider))
      ? statusText(s.status)
      : "오프라인";
  const online = providers.filter(
    (p) => providerOnline(p) && p.health.stream,
  ).length;
  const sessionButton = (s: Session) => (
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
  );
  return (
    <div className={"app " + (mobileNav ? "show-nav" : "")}>
      <header>
        <Brand />
        <i className="slash">/</i>
        <button className="topname" onClick={() => changeProject("")}>
          전체 프로젝트 개요
        </button>
        <div className="spacer" />
        <span className="connection">
          <Dot on={connected} />
          {connected ? "Daemon 연결됨" : "다시 연결 중"}
        </span>
        <AttentionInbox
          key={generation}
          events={liveEvents}
          generation={generation}
          connected={connected}
          scope={attentionScope}
          setScope={setAttentionScope}
          projects={projects}
          sessions={sessions}
          providers={providers}
          openSession={(session) => {
            setProjectID(session.project);
            choose(session.key);
          }}
        />
        <button
          className="icon settings-trigger"
          aria-label="설정"
          aria-haspopup="dialog"
          onClick={() => setSettingsMenu(true)}
        >
          <Settings size={18} />
        </button>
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
              {(project && !visibleProjectIDs.has(project.id)
                ? [project, ...displayedProjects] : displayedProjects).map((p) => (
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
          <ProjectListControls
            query={projectSearch}
            setQuery={setProjectSearch}
            sort={projectSort}
            setSort={updateProjectSort}
            inSidebar
          />
          <button
            className={
              "nav " + (!active && !providerSettings ? "selected" : "")
            }
            onClick={() => choose("")}
          >
            <LayoutDashboard size={16} />
            프로젝트 개요
          </button>
          <div className="side-title sessions-heading">
            세션 <span>{sidebarSessions.length}</span>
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
              .filter(
                (group) =>
                  group.items.length > 0 ||
                  (groupBy === "project" && !query && !status),
              )
              .map((group) => (
                <div key={group.id}>
                  <button
                    className="session-group"
                    title={group.description}
                    aria-expanded={!collapsed.has(group.id)}
                    onClick={() =>
                      setCollapsed((c) => {
                        const next = new Set(c);
                        if (next.has(group.id)) next.delete(group.id);
                        else next.add(group.id);
                        return next;
                      })
                    }
                  >
                    {groupBy === "project" ? (
                      <FolderGit2 size={13} />
                    ) : (
                      <Activity size={13} />
                    )}{" "}
                    {group.name}
                    <small>{group.items.length}</small>
                  </button>
                  {!collapsed.has(group.id) && (
                    <>
                      {group.workspaces.map((workspace) => {
                        const items = group.items.filter(
                          (s) => s.workspace === workspace.id,
                        );
                        if (!items.length && (query || status)) return null;
                        return (
                          <div
                            key={workspace.id}
                            role="group"
                            aria-label={workspace.directory}
                          >
                            <div className="mx-2 mt-2 flex items-start gap-2 pl-2 text-[11px] text-[var(--muted)]">
                              <GitBranch
                                className="mt-0.5 shrink-0"
                                size={12}
                                aria-hidden="true"
                              />
                              <code className="min-w-0 break-all">
                                {workspace.directory}
                              </code>
                            </div>
                            {items.map(sessionButton)}
                          </div>
                        );
                      })}
                      {group.items
                        .filter(
                          (s) =>
                            !group.workspaces.some(
                              (workspace) => workspace.id === s.workspace,
                            ),
                        )
                        .map(sessionButton)}
                    </>
                  )}
                </div>
              ))}
            {sidebarSessions.length === 0 && (
              <p className="hint">
                {query || status || projectSearch.trim()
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
                <Dot on={providerOnline(p) && p.health.stream} />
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
            {providerSettings ? (
              <Settings size={14} />
            ) : (
              <FolderGit2 size={14} />
            )}
            {providerSettings ? "설정" : currentName}
            <ChevronRight size={13} />
            {providerSettings ? "Provider" : active ? "세션" : "개요"}
          </div>
          {!providerSettings && (error || currentHistory?.error) && (
            <div className="error" role="alert">
              {error || currentHistory?.error}
              <button
                className="icon"
                onClick={() => {
                  setError("");
                  setHistory((old) => old && { ...old, error: "" });
                }}
                aria-label="오류 닫기"
              >
                <X size={14} />
              </button>
            </div>
          )}
          <ProviderSettings providers={providers} visible={providerSettings} />
          {providerSettings ? null : active && provider ? (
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
                      key={`${generation}:${provider.epoch}:${key}:${!!scope}`}
                      id={key}
                      revision={active.status + !!scope + connected}
                    />
                  </Suspense>
                </div>
              </div>
              <div className="chat-meta">
                <Cpu size={14} />
                {provider.name}
                {active.model && (
                  <>
                    <i />
                    <span>{active.model}</span>
                  </>
                )}
                <i />
                {active.agent || "기본"}
                {!scope && (
                  <>
                    <i />
                    <LastObserved at={provider.lastSeen} />
                  </>
                )}
              </div>
              {activeWorkspace && (
                <div className="mt-2 flex items-start gap-2 text-xs text-[var(--muted)]">
                  <FolderGit2
                    className="shrink-0"
                    size={14}
                    aria-hidden="true"
                  />
                  <span className="sr-only">작업 경로</span>
                  <code className="min-w-0 break-all">
                    {activeWorkspace.directory}
                  </code>
                </div>
              )}
              {!!(active.attention?.permissions || active.attention?.questions) && (
                <button
                  className="attention-session-link"
                  type="button"
                  aria-haspopup="dialog"
                  onClick={() => setAttentionScope(active.key)}
                >
                  <Bell size={14} /> 세션 요청 보기
                  <span>
                    {(active.attention?.permissions ?? 0) +
                      (active.attention?.questions ?? 0)}개
                  </span>
                </button>
              )}
              <SessionExecution
                key={key}
                events={liveEvents}
                generation={generation}
                session={key}
              />
              {scope ? (
                currentHistory ? (
                  <History
                    key={scope}
                    messages={currentHistory.messages}
                    assistant={provider.name}
                  />
                ) : (
                  <div className="history empty" role="status">
                    대화 기록을 불러오는 중…
                  </div>
                )
              ) : (
                <div className="history empty">
                  <MessageSquare />
                  <p>Provider를 시작하면 대화 기록을 볼 수 있습니다.</p>
                  <button type="button" onClick={openProviderSettings}>
                    Provider 설정 열기 <ArrowRight size={14} />
                  </button>
                </div>
              )}
              {scope && !canPrompt && (
                <div
                  className="provider-create-notice chat-option-notice"
                  role="status"
                >
                  <p>
                    이 세션의 모델 또는 Agent 모드를 사용할 수 없습니다. 새
                    세션에서 지원하는 모델과 모드를 선택하세요.
                  </p>
                  <button type="button" onClick={() => create(provider.id)}>
                    새 세션 열기 <ArrowRight size={14} />
                  </button>
                </div>
              )}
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
                  disabled={!scope || !canPrompt}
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
                    <Dot on={!!scope} />
                    {scope ? "Provider 연결됨" : "Provider 오프라인"}
                  </span>
                  {scope && running(active.status) ? (
                    <button
                      type="button"
                      disabled={!connected}
                      onClick={() => {
                        const visit = selection.current;
                        api(
                          "/api/sessions/" +
                            encodeURIComponent(key) +
                            "/interrupt",
                          {},
                        ).catch((e) => {
                          if (
                            selection.current === visit &&
                            scope ===
                              sessionConnection(useStore.getState(), key)
                          )
                            setError(String(e));
                        });
                      }}
                    >
                      <Square size={14} />
                      중단
                    </button>
                  ) : (
                    <button
                      className="primary"
                      aria-label="메시지 보내기"
                      disabled={
                        !draft.trim() ||
                        !scope ||
                        !canPrompt ||
                        !connected ||
                        sending.has(key)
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
              {project ? (
                <div className="project-actions">
                  <button type="button" onClick={() => setEditingProject(true)}>
                    <Settings size={14} /> 프로젝트 설정
                  </button>
                  <button className="unlink" onClick={() => setRemoving(true)}>
                    프로젝트 등록 해제
                  </button>
                </div>
              ) : (
                <ProjectListControls
                  query={projectSearch}
                  setQuery={setProjectSearch}
                  sort={projectSort}
                  setSort={updateProjectSort}
                />
              )}
              <Dashboard
                projects={projects}
                displayedProjects={displayedProjects}
                project={project}
                sessions={sessions}
                providers={providers}
                connection={generation + connected}
                openProject={changeProject}
                openSession={choose}
              />
              {!project && (
                <GlobalTasks
                  events={liveEvents}
                  generation={generation}
                  projects={projects}
                  sessions={sessions}
                  providers={providers}
                  openSession={(session) => {
                    setProjectID(session.project);
                    choose(session.key);
                  }}
                />
              )}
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
                        <Dot on={providerOnline(p) && p.health.stream} />
                        {providerOnline(p) && p.health.stream
                          ? "온라인"
                          : "오프라인"}
                      </small>
                    </div>
                    <h3>{p.name}</h3>
                    <code>{p.id}</code>
                    <button
                      onClick={() => create(p.id)}
                      disabled={!providerOnline(p)}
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
                {ordered.slice(0, 8).map((s) => {
                  const owner = providers.find((p) => p.id === s.provider);
                  const offline = !providerOnline(owner);
                  return (
                    <button key={s.key} onClick={() => choose(s.key)}>
                      <MessageSquare size={16} />
                      <strong>{s.title}</strong>
                      <code>
                        {projects.find((p) => p.id === s.project)?.name} · v
                        {version(s.provider)}
                      </code>
                      <small className="recent-status">
                        {observedStatus(s)}
                        {offline && <LastObserved at={owner?.lastSeen} />}
                      </small>
                      <ChevronRight size={14} />
                    </button>
                  );
                })}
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
      {removing && project && (
        <Unregister
          project={project}
          sessions={sessions}
          close={() => setRemoving(false)}
          removed={() => {
            setRemoving(false);
            changeProject("");
          }}
        />
      )}
      {editingProject && project && (
        <ProjectSettings
          key={project.id}
          project={project}
          providers={providers}
          close={() => setEditingProject(false)}
          update={(project) => updateProjects([project])}
        />
      )}
      <AddProject
        open={adding}
        onOpenChange={setAdding}
        cloneRoot={cloneRoot}
        providers={providers}
        imported={updateProjects}
        openProviderSettings={openProviderSettings}
        registered={(p) => {
          updateProjects([p]);
          changeProject(p.id);
        }}
      />
      {dialog && (
        <Create
          projects={projects}
          project={project?.id ?? active?.project ?? ""}
          providers={providers}
          choose={(id, target) => {
            if ((project || active) && target) setProjectID(target);
            choose(id);
          }}
          setOpen={setDialog}
          initial={preferred}
          openProviderSettings={openProviderSettings}
        />
      )}
      <Dialog open={settingsMenu} onOpenChange={setSettingsMenu}>
        <DialogContent title="설정">
          <button
            className="settings-option"
            type="button"
            onClick={openProviderSettings}
          >
            <Server size={16} /> Provider <ChevronRight size={15} />
          </button>
        </DialogContent>
      </Dialog>
    </div>
  );
}
createRoot(document.getElementById("root")!).render(<App />);
