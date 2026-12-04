import { Group, Panel, Separator } from "react-resizable-panels";
import { ActionMenu } from "./ui/action-menu";
import { readNumbers, usePreference, useSeenSession, useTheme } from "./shell-preferences";
import { BrowserSettings } from "./BrowserSettings";
import { AttentionInbox, invalidateAttention } from "./Attention";
import { Dashboard } from "./Dashboard";
import { GlobalTasks, invalidateExecution } from "./Execution";
import { SessionSidebar } from "./SessionSidebar";
import { WorkspaceReference } from "./WorkspaceReference";
import {SessionManagement,sessionOperations,type SessionOperation} from "./SessionManagement";
import { Conversation } from "./Conversation";
import { ConversationEvents } from "./ConversationEvents";
import {
  CommandPalette,
  SessionPanes,
  SessionTabs,
  useNarrowView,
  useSessionNavigation,
} from "./SessionNavigation";
import { Unregister } from "./Unregister";
import { AddProject } from "./Projects";
import {
  ProjectListControls,
  ProjectSettings,
  visibleProjects,
  type ProjectSort,
  type ProjectSettingField,
} from "./ProjectSettings";
import { SessionCollection } from "./SessionCollection";
import { ProviderSettings } from "./ProviderSettings";
import { lazy, Suspense, useCallback, useEffect, useMemo, useRef, useState } from "react";
import { createRoot } from "react-dom/client";
import { Dialog, DialogContent } from "./ui/dialog";
import { CreateSession } from "./CreateSession";
import {
  ArrowRight,
  Box,
  Activity, Bell, Pin, SlidersHorizontal,
  ChevronRight,
  FolderGit2,
  Layers3,
  LayoutDashboard,
  PanelLeft,
  Plus,
  Search,
  Server,
  Settings,
  Terminal,
} from "lucide-react";
import {
  api,
  filterSessions,
  findProject,
  hasWorkspaceRegistry,
  providerOnline,
  statusOptions,
  running,
  upsert,
  useStore,
  type Project,
  type Provider,
  type Session,
  type Snapshot,
} from "./state";
import "./style.css";
import "./shell.css";

const WorkflowList = lazy(() =>
  import("./Workflows").then(({ WorkflowList }) => ({ default: WorkflowList })),
);
const WorkspaceTools = lazy(() =>
  import("./WorkspaceTools").then((module) => ({ default: module.WorkspaceTools })),
);

function Brand() {
  return (
    <span className="brand">
      <b>
        <Terminal size={19} />
      </b>
      <span className="brand-name">ez-code</span>
    </span>
  );
}
function Dot({ on = true }: { on?: boolean }) {
  return <i className={"dot " + (on ? "on" : "")} />;
}
function Login({ done }: { done: () => void }) {
  const [code, setCode] = useState(""),
    [name, setName] = useState(""),
    [error, setError] = useState("");
  return (
    <main className="login">
      <section>
        <Brand />
        <h1>로컬 브라우저 연결</h1>
        <p>
          터미널에서 <code>./scripts/dev pair</code>를 실행하고 일회용 코드를
          10분 안에 입력하세요.
        </p>
        <form
          onSubmit={async (e) => {
            e.preventDefault();
            try {
              await api("/auth/pair", { code, name });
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
          <label>
            브라우저 이름 (선택)
            <input
              maxLength={64}
              placeholder="예: 작업용 PC"
              value={name}
              onChange={(e) => setName(e.target.value)}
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
function App() {
  const [liveEvents] = useState(() => new ConversationEvents());
  const providers = useStore((s) => s.providers),
    sessions = useStore((s) => s.sessions),
    connected = useStore((s) => s.connected),
    generation = useStore((s) => s.generation);
  const [auth, setAuth] = useState<"load" | "pair" | "ok">("load"),
    [retry, setRetry] = useState(0),
    [error, setError] = useState("");
  const [inConversation, setConversation] = useState(
    () => !!localStorage.getItem("ez.active"),
  );
  const navigation = useSessionNavigation(sessions, auth === "ok");
  const key = inConversation ? navigation.active : "";
  const narrow = useNarrowView();
  const [historyOpen, setHistoryOpen] = useState(false);
  const [theme, setTheme] = useTheme();
  const [managing,setManaging]=useState<{session:Session;provider:Provider;action:SessionOperation;generation:string}>();
  const [collection, setCollection] = useState<"" | "running" | "pinned" | "archived">("");
  const [rawPins, savePins] = usePreference("ez.pins");
  const pins = useMemo(() => readNumbers(rawPins), [rawPins]);
  const [taskTarget, setTaskTarget] = useState<{ session: string; id: string; epoch: string }>();
  const [mobileNav, setNav] = useState(false);
  const [query, setQuery] = useState(""),
    [status, setStatus] = useState(""),
    [projectID, setProjectID] = useState(
      () => localStorage.getItem("ez.project") ?? "",
    ),
    [adding, setAdding] = useState(false),
    [editingID, setEditingID] = useState(""),
    [removingID, setRemovingID] = useState(""),
    [groupBy, setGroupBy] = useState(
      () => localStorage.getItem("ez.sessionGroups") || "project",
    ),
    [dialog, setDialog] = useState(false),
    [preferred, setPreferred] = useState(""),
    [newSessionProject, setNewSessionProject] = useState(""),
    [newWorkspace, setNewWorkspace] = useState("");
  const [projectSearch, setProjectSearch] = useState("");
  const [projectSort, setProjectSort] = useState<ProjectSort>(() => {
    const saved = localStorage.getItem("ez.projectSort");
    return saved === "name" || saved === "path" ? saved : "saved";
  });
  const updateProjectSort = (sort: ProjectSort) => {
    localStorage.setItem("ez.projectSort", sort);
    setProjectSort(sort);
  };
  const projects = useStore((s) => s.projects),
    cloneRoot = useStore((s) => s.cloneRoot);
  const [editingField, setEditingField] = useState<ProjectSettingField>();
  const [projectNotice, setProjectNotice] = useState("");
  const savingFavorites = useRef(new Set<string>());
  function editProject(id: string, field?: ProjectSettingField) {
    setEditingField(field);
    setEditingID(id);
  }
  async function toggleFavorite(project: Project) {
    if (savingFavorites.current.has(project.id)) return;
    savingFavorites.current.add(project.id);
    setProjectNotice("");
    try {
      // Registry events also carry changes made by other paired browsers.
      await api("/api/projects/" + encodeURIComponent(project.id),
        { favorite: !project.favorite }, undefined, "PATCH");
    } catch (error) {
      setProjectNotice(project.name + " · " + (error instanceof Error ? error.message : "즐겨찾기를 저장하지 못했습니다."));
    } finally {
      savingFavorites.current.delete(project.id);
    }
  }
  function managementActions(session:Session){
    const provider=providers.find(p=>p.id===session.provider);
    if(!providerOnline(provider)||!provider.capabilities?.manageSessions)return [];
    const actions:SessionOperation[]=["rename","fork",session.archived?"restore":"archive","delete"];
    return actions.map(action=>({label:sessionOperations[action],run:()=>setManaging({session,provider,action,generation})}));
  }
  const editingProject = projects.find((p) => p.id === editingID);
  const removingProject = projects.find((p) => p.id === removingID);
  const [attentionScope, setAttentionScope] = useState<string | null>(null);
  const [dockOpen, setDockOpen] = useState(() => sessionStorage.getItem("ez.tools.open") === "1");
  useEffect(() => { sessionStorage.setItem("ez.tools.open", dockOpen ? "1" : "0"); }, [dockOpen]);
  const toolsTrigger = useRef<HTMLButtonElement>(null);
  function openTools(trigger: HTMLButtonElement) {
    toolsTrigger.current = trigger;
    setDockOpen(true);
  }
  const [settingsMenu, setSettingsMenu] = useState(false),
    [providerSettings, setProviderSettings] = useState(false);
  const active = sessions.find((s) => s.key === key);
  const project = findProject(projects, active?.project ?? projectID);
  const displayedProjects = useMemo(() => visibleProjects(projects, projectSearch, projectSort),
    [projects, projectSearch, projectSort]);
  const projectByID = useMemo(() => new Map(projects.map((item) => [item.id, item])), [projects]);
  const providerByID = useMemo(() => new Map(providers.map((item) => [item.id, item])), [providers]);
  const visibleProjectIDs = useMemo(() => new Set(displayedProjects.map((item) => item.id)), [displayedProjects]);
  const sidebarSessions = useMemo(() => filterSessions(sessions, projectByID, providerByID, "", status, query)
    .filter((session) => visibleProjectIDs.has(session.project) && (!session.archived || running(session.status) || session.attention.permissions+session.attention.questions>0)), [sessions, projectByID, providerByID, status, query, visibleProjectIDs]);
  const ordered = useMemo(() => sessions.filter((session) => {
    if(collection==="archived")return !!session.archived;
    if(!collection && session.archived)return false;
    if (collection === "pinned") return !!pins[session.key];
    if (collection === "running") return providerOnline(providerByID.get(session.provider)) && running(session.status);
    return !project || session.project === project.id;
  }).sort((a, b) => b.updated - a.updated || a.key.localeCompare(b.key)), [sessions, collection, project, pins, providerByID]);
  const [toolWorkspace]=usePreference("ez.tools.workspace."+JSON.stringify([project?.id,key]),active?.workspace??"");
  const widthKey="ez.tools.width."+JSON.stringify([project?.id,key,toolWorkspace]);
  const savedWidth=Number(localStorage.getItem(widthKey)||localStorage.getItem("ez.tools.width"))||40;
  const dockWidth=Math.max(24,Math.min(68,savedWidth));
  const showTools = !!project && !providerSettings && dockOpen;
  const reading = !providerSettings && !settingsMenu && attentionScope === null && !(narrow && (mobileNav || showTools));
  const rawSeen = useSeenSession(reading ? key : "", active?.updated);
  const seen = useMemo(() => readNumbers(rawSeen), [rawSeen]);
  const updateProjects = (changed: Project[]) => {
    useStore.setState((state) => {
      const next = new Map(state.projects.map((project) => [project.id, project]));
      for (const project of changed) next.set(project.id, project);
      return { projects: [...next.values()] };
    });
  };
  const choose = (id: string, owner?: string, pane?: "secondary") => {
    setTaskTarget(undefined);
    if (id) navigation.open(id, pane);
    if (owner) setProjectID(owner);
    setConversation(!!id);
    setCollection("");
    setHistoryOpen(false);
    setNav(false);
    setProviderSettings(false);
    setError("");
  };
  useEffect(() => {
    if (auth !== "ok") return;
    if (key) localStorage.setItem("ez.active", key);
    else localStorage.removeItem("ez.active");
  }, [auth, key]);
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
  const create = (id = "", owner = active?.project ?? project?.id ?? "", workspace = active?.workspace ?? "") => {
    if (!projects.length && providers.some(providerOnline)) {
      setAdding(true);
      return;
    }
    setPreferred(id);
    setNewSessionProject(owner);
    setNewWorkspace(projects.find((p) => p.id === owner)?.workspaces.some((w) => w.id === workspace) ? workspace : "");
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
          setProjectID((id) => findProject(s.projects, id)?.id ?? "");

          useStore.setState({
            projects: s.projects,
            cloneRoot: s.cloneRoot,
            features: s.features ?? [],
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
    let live = true;
    const listeners = new AbortController();
    const options = { signal: listeners.signal };
    const refreshSurfaces = () => {
      invalidateExecution(liveEvents);
      invalidateAttention(liveEvents);
    };
    liveEvents.addEventListener("open", () => {
      if (live) {
        useStore.setState({ connected: true });
        refreshSurfaces();
      }
    }, options);
    let checkingAuth = false;
    liveEvents.addEventListener(
      "error",
      () => {
        if (!live) return;
        useStore.setState({ connected: false });
        if (!checkingAuth) {
          checkingAuth = true;
          void api("/auth/session", undefined, listeners.signal)
            .catch((e) => {
              if (live && e.status === 401) setAuth("pair");
            })
            .finally(() => {
              checkingAuth = false;
            });
        }
      },
      options,
    );
    liveEvents.addEventListener("summary:snapshot", (e) => {
      if (!live) return;
      const d: Snapshot = JSON.parse((e as MessageEvent).data);
      if (!verifyRegistry(d.projects)) return;
      useStore.setState({
        projects: d.projects,
        cloneRoot: d.cloneRoot,
        features: d.features ?? [],
        providers: d.providers,
        sessions: d.sessions,
        generation: d.epoch,
      });
      refreshSurfaces();
    }, options);
    liveEvents.addEventListener("summary:projects", (e) => {
      if (!live) return;
      const projects: Project[] = JSON.parse((e as MessageEvent).data);
      if (verifyRegistry(projects)) {
        useStore.setState({ projects });
        refreshSurfaces();
      }
    }, options);
    liveEvents.addEventListener("summary:providers", (e) => {
      if (!live) return;
      useStore.setState({ providers: JSON.parse((e as MessageEvent).data) });
      refreshSurfaces();
    }, options);
    liveEvents.addEventListener("summary:session", (e) => {
      if (!live) return;
      const d: Session = JSON.parse((e as MessageEvent).data);
      useStore.setState((s) => ({ sessions: upsert(s.sessions, d) }));
    }, options);
    liveEvents.addEventListener("summary:remove", (e) => {
      if (!live) return;
      const id = JSON.parse((e as MessageEvent).data);
      useStore.setState((s) => ({
        sessions: s.sessions.filter((x) => x.key !== id),
      }));
      invalidateExecution(liveEvents, id);
      invalidateAttention(liveEvents);
    }, options);
    liveEvents.addEventListener("summary:execution", (e) => {
      if (!live) return;
      const data: { session: string } = JSON.parse((e as MessageEvent).data);
      invalidateExecution(liveEvents, data.session);
    }, options);
    liveEvents.addEventListener("summary:attention", () => {
      if (live) invalidateAttention(liveEvents);
    }, options);
    liveEvents.addEventListener("summary:resync", () => {
      if (live) refreshSurfaces();
    }, options);
    liveEvents.start();
    return () => {
      live = false;
      listeners.abort();
      liveEvents.stop();
    };
  }, [auth, liveEvents, verifyRegistry]);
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
  const activeProject = projects.find((p) => p.id === active?.project);
  const currentName = activeProject?.name ?? project?.name ?? "전체 프로젝트";
  const collectionName = collection === "archived" ? "보관한 세션" : collection === "running" ? "실행 중인 세션" : "고정 세션";
  const toolsView = showTools && project && <Suspense fallback={<p role="status">도구를 여는 중…</p>}>
    <WorkspaceTools key={JSON.stringify([project.id, key])} project={project} initial={active?.workspace}
      session={active?.title} sessionKey={active?.key} mobile={narrow} close={() => setDockOpen(false)} home={() => { setDockOpen(false); changeProject(""); }}
      returnFocus={() => (document.querySelector<HTMLButtonElement>(".session-pane[data-focused=true] .tools-trigger")
        ?? toolsTrigger.current)?.focus()} />
  </Suspense>;
  return (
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
        >
      {(attentionTrigger) =>     <div className={"app " + (mobileNav ? "show-nav" : "")}>
      <header>
        <button className="mobile icon" aria-label="세션 목록 열기" onClick={() => setNav(!mobileNav)}><PanelLeft size={17} /></button>
        <button className="home-link" aria-label="전체 프로젝트 개요" onClick={() => changeProject("")}><Brand /></button>
        <div className="spacer" />
        <span className={"connection " + (connected ? "healthy" : "")} title={connected ? "Daemon 연결됨" : "다시 연결 중"}>
          <Dot on={connected} /><span>{connected ? "Daemon 연결됨" : "다시 연결 중"}</span>
        </span>
        <CommandPalette
          projects={projects}
          sessions={sessions}
          providers={providers}
          onProject={changeProject}
          onSession={choose}
          onTask={(session, project, id, epoch) => {
            choose(session, project);
            setTaskTarget({ session, id, epoch });
          }}
          actions={[
            { id: "new-session", title: "새 세션 만들기", invoke: () => create() },
            { id: "provider-settings", title: "Provider 설정", invoke: openProviderSettings },
          ]}
        />
        <ActionMenu label="새로 만들기" trigger={<><Plus size={16} /><span>새로 만들기</span></>} actions={[
          { label: "새 세션", run: () => create() }, { label: "프로젝트 등록", run: () => setAdding(true) }
        ]} />
        {attentionTrigger}
        <button
          className="icon settings-trigger"
          aria-label="설정"
          aria-haspopup="dialog"
          onClick={() => setSettingsMenu(true)}
        >
          <Settings size={18} />
        </button>
      </header>
      {projectNotice && <div className="project-notice" role="alert">
        {projectNotice}<button onClick={() => setProjectNotice("")}>닫기</button>
      </div>}
      <div className="layout">
        <aside>
          <nav className="shell-nav" aria-label="전체 탐색">
            <button className={!project && !collection && !providerSettings ? "selected" : ""} onClick={() => changeProject("")}><LayoutDashboard size={16} />전체 개요</button>
            <button className={collection === "running" ? "selected" : ""} onClick={() => { changeProject(""); setCollection("running"); }}><Activity size={16} />실행 중인 세션</button>
            <button onClick={() => setAttentionScope("")}><Bell size={16} />응답 필요</button>
            <button className={collection === "pinned" ? "selected" : ""} onClick={() => { changeProject(""); setCollection("pinned"); }}><Pin size={16} />고정 세션</button>
          </nav>
          <div className="tree-heading"><h2>프로젝트</h2><small>{projects.length}</small>
            <button className="icon" aria-label="프로젝트 등록" title="프로젝트 등록" onClick={() => setAdding(true)}><Plus size={16}/></button>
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
          <details className="tree-filters"><summary><SlidersHorizontal size={13}/>검색 필터</summary>
          <ProjectListControls query={projectSearch} setQuery={setProjectSearch} sort={projectSort} setSort={updateProjectSort} inSidebar />
          <button type="button" onClick={()=>{changeProject("");setCollection("archived")}}>보관한 세션</button>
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
          </details>
          {managing && <SessionManagement {...managing} close={()=>setManaging(undefined)} open={choose}/>}
          <SessionSidebar allSessions={sessions}
            sessions={sidebarSessions} projects={displayedProjects}
            projectByID={projectByID} providerByID={providerByID}
            byStatus={groupBy === "status"} includeEmpty={!query && !status}
            filtered={!!(query || status || projectSearch.trim())}
            filterScope={JSON.stringify([groupBy, projectSearch, projectSort, status, query])}
            active={key} visible={!narrow || mobileNav} choose={choose} currentProject={project?.id}
            openProject={changeProject} create={(id) => create("", id, "")} pins={pins} seen={seen}
            projectActions={(id) => {
              const target = projectByID.get(id);
              if (!target) return [];
              return [
                { label: "이름 변경", run: () => editProject(id, "name") },
                { label: target.favorite ? "즐겨찾기 해제" : "즐겨찾기 추가", run: () => void toggleFavorite(target) },
                { label: "프로젝트 순서", run: () => editProject(id, "order") },
                { label: "작업 경로 관리", run: () => editProject(id, "workspace") },
                { label: "프로젝트 설정", run: () => editProject(id) },
                { label: "등록 해제", run: () => setRemovingID(id) },
              ];
            }}
            sessionActions={(session) => [
              { label: pins[session.key] ? "고정 해제" : "세션 고정", run: () => {
                const next = readNumbers(localStorage.getItem("ez.pins") ?? "");
                if (next[session.key]) delete next[session.key]; else next[session.key] = 1;
                savePins(JSON.stringify(next));
              } },
              { label: "분할 열기", run: () => { choose(session.key, session.project, "secondary"); } },
              ...managementActions(session)
            ]}
          />
        </aside>
        <Group className="work-area" orientation="horizontal" onLayoutChanged={(layout, change) => {
          if (change.isUserInteraction && layout[widthKey]) {
            const width = String(layout[widthKey]);
            localStorage.setItem(widthKey, width);
            localStorage.setItem("ez.tools.width", width);
          }
        }}>
        <Panel id="work" minSize="32%" className="work-column">
        <main className="main">
          {!providerSettings && (
            <SessionTabs
              navigation={navigation}
              sessions={sessions}
              projects={projects}
              providers={providers}
              onSelect={choose}
              selected={!!key}
              onToggleSplit={() => {
                navigation.toggleSplit();
                setConversation(true);
              }}
            />
          )}
          <ProviderSettings providers={providers} visible={providerSettings} />
          {providerSettings ? null : key ? (
            !(mobileNav && narrow) && (
              <SessionPanes
                navigation={navigation}
                renderSession={(paneKey) => {
                  const session = sessions.find((s) => s.key === paneKey);
                  if (!session)
                    return <p className="hint" role="status">세션을 불러오는 중…</p>;
                  const owner = projects.find((p) => p.id === session.project);
                  const work=owner?.workspaces.find(w=>w.id===session.workspace);
                  return (<WorkspaceReference.Provider value={owner && work ? {directory:work.directory,open:(path,diff,trigger)=>{
                    const scope=JSON.stringify([owner.id,session.key]);
                    const view="ez.tools."+JSON.stringify([owner.id,session.key,work.id]);
                    localStorage.setItem("ez.tools.workspace."+scope,work.id);
                    localStorage.setItem(view+".tab",diff?"git":"files");
                    localStorage.setItem(view+(diff?".diff":".file"),diff?JSON.stringify({path,side:"unstaged"}):path);
                    window.dispatchEvent(new Event("ez-preference"));
                    openTools(trigger);
                  }} : undefined}>
                    <Conversation
                      key={session.key}
                      session={session}
                      provider={providers.find((p) => p.id === session.provider)}
                      workspace={work}
                      projectName={owner?.name}
                      taskTarget={taskTarget?.session === session.key ? taskTarget : undefined}
                      events={liveEvents}
                      connected={connected}
                      generation={generation}
                      back={() => choose("", projectID ? session.project : undefined)}
                      openAttention={() => setAttentionScope(session.key)}
                      openProviderSettings={openProviderSettings}
                      openWorkspaceTools={owner ? (trigger) => openTools(trigger) : undefined}
                      openWorkflowSession={choose}
                      newSession={(provider) => create(provider, session.project, session.workspace)}
                    /></WorkspaceReference.Provider>
                  );
                }}
              />
            )
          ) : (
            <section className="overview">
              <div className="overview-title">
                <h1>{collection ? collectionName : currentName}</h1>
                <button className="primary" onClick={() => create()}>
                  <Plus size={16} />새 세션
                </button>
              </div>
              {!collection && <>
              <div className="path">
                <FolderGit2 size={14} />
                {project?.directory ??
                  "등록된 프로젝트 " + projects.length + "개"}
              </div>
              {project ? (
                <div className="project-actions">
                  <button
                    type="button"
                    aria-haspopup="dialog"
                    onClick={(event) => openTools(event.currentTarget)}
                  >
                    <FolderGit2 size={14} /> 작업 경로 도구
                  </button>
                  <button type="button" onClick={() => editProject(project.id)}>
                    <Settings size={14} /> 프로젝트 설정
                  </button>
                  <button className="unlink" onClick={() => setRemovingID(project.id)}>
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
              </>}
              <div className="section-heading"><h2><Layers3 size={16} />{collection ? "세션" : "최근 세션"}</h2><small>{ordered.length}개</small></div>
              {collection==="archived" && ordered.map(item=><div className="archive-item" key={item.key}><button onClick={()=>choose(item.key,item.project)}>{item.title}</button>{managementActions(item).filter(action=>action.label===sessionOperations.restore).map(action=><button key={action.label} onClick={action.run}>{action.label}</button>)}</div>)}
              {collection!=="archived" && <SessionCollection sessions={collection ? ordered : ordered.slice(0, 8)}
                projects={projectByID} providers={providerByID} open={choose} />}
                {!ordered.length && (
                  <div className="empty">
                    <Box />
                    <h3>
                      {collection
                        ? collectionName + "이 없습니다."
                        : "첫 세션을 만들어 보세요"}
                    </h3>
                    <p>
                      {collection === "pinned" ? "세션 메뉴에서 고정할 수 있습니다." : collection
                        ? ""
                        : "Provider를 선택하면 이곳에서 대화를 이어갈 수 있어요."}
                    </p>
                  </div>
                )}
              {!project && !collection && <details className="overview-history" open={historyOpen} onToggle={(event) => setHistoryOpen(event.currentTarget.open)}>
                <summary>실행 및 위임 기록</summary>
                {historyOpen && <>
                  <GlobalTasks events={liveEvents} generation={generation} projects={projects}
                    sessions={sessions} providers={providers} openSession={(session) => choose(session.key, session.project)} />
                  <Suspense fallback={null}>
                    <WorkflowList key={generation} events={liveEvents} projects={projects} openSession={choose} />
                  </Suspense>
                </>}
              </details>}
            </section>
          )}
        </main>
        </Panel>
        {showTools && !narrow && <>
          <Separator className="dock-divider" aria-label="작업 도구 너비 조절" />
          <Panel id={widthKey} key={widthKey} defaultSize={dockWidth+"%"} minSize="24%" maxSize="68%">{toolsView}</Panel>
        </>}
        </Group>
      </div>
      {narrow && toolsView}
      {removingProject && (
        <Unregister
          project={removingProject}
          sessions={sessions}
          close={() => setRemovingID("")}
          removed={() => {
            setRemovingID("");
            if (project?.id === removingProject.id) changeProject("");
          }}
        />
      )}
      {editingProject && (
        <ProjectSettings
          key={editingProject.id}
          project={editingProject}
          initialField={editingField}
          providers={providers}
          close={() => setEditingID("")}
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
        <CreateSession
          projects={projects}
          project={newSessionProject}
          providers={providers}
          choose={(id, target) => {
            choose(id, newSessionProject ? target : undefined);
          }}
          setOpen={setDialog}
          initial={preferred}
          initialWorkspace={newWorkspace}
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
          <label className="theme-option">화면 테마<select value={theme} onChange={(event) => setTheme(event.target.value)}>
            <option value="system">시스템 설정</option><option value="light">라이트</option><option value="dark">다크</option>
          </select></label>
          <BrowserSettings />
        </DialogContent>
      </Dialog>
    </div>}
    </AttentionInbox>
  );
}
createRoot(document.getElementById("root")!).render(<App />);
