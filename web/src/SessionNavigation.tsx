import { Command } from "cmdk";
import { Columns2, PanelTopClose, Search, X } from "lucide-react";
import {
  useCallback,
  useEffect,
  useRef,
  useState,
  useSyncExternalStore,
  type KeyboardEvent,
  type ReactNode,
} from "react";
import { Group, Panel, Separator } from "react-resizable-panels";
import {
  activeSession,
  closeSessionTab,
  focusSessionPane,
  paneSizes,
  placeSession,
  pruneSessionLayout,
  readSessionLayout,
  sessionLayoutStorageKey,
  toggleSessionSplit,
  type SessionPane,
} from "./session-layout";
import {
  api,
  statusText,
  type Project,
  type Provider,
  type Session,
} from "./state";
import { Dialog, DialogContent } from "./ui/dialog";
import "./session-navigation.css";

export function useSessionNavigation(sessions: Session[], ready: boolean) {
  const [layout, setLayout] = useState(() => {
    try {
      return readSessionLayout(
        localStorage.getItem(sessionLayoutStorageKey),
        localStorage.getItem("ez.active") ?? "",
      );
    } catch {
      return readSessionLayout(null);
    }
  });
  const previousSessions = useRef<Set<string>>(null);
  useEffect(() => {
    if (!ready) return;
    const current = new Set(sessions.map((session) => session.key));
    const previous = previousSessions.current;
    previousSessions.current = current;
    setLayout((layout) => {
      if (!previous) return pruneSessionLayout(layout, current);
      // A create result can reach the browser before its session SSE event.
      const accessible = new Set(
        layout.tabs.filter((key) => current.has(key) || !previous.has(key)),
      );
      return pruneSessionLayout(layout, accessible);
    });
  }, [sessions, ready]);
  useEffect(() => {
    try {
      localStorage.setItem(sessionLayoutStorageKey, JSON.stringify(layout));
    } catch {
      // Session navigation remains usable when storage is unavailable.
    }
  }, [layout]);

  const open = useCallback((key: string, pane?: SessionPane) => {
    setLayout((current) => placeSession(current, key, pane));
  }, []);
  const close = useCallback((key: string) => {
    setLayout((current) => closeSessionTab(current, key));
  }, []);
  const activate = useCallback((pane: SessionPane) => {
    setLayout((current) => focusSessionPane(current, pane));
  }, []);
  const toggleSplit = useCallback(() => setLayout(toggleSessionSplit), []);
  const saveSizes = useCallback((first: number, second: number) => {
    const sizes = paneSizes(first, second);
    setLayout((current) =>
      current.sizes[0] === sizes[0] ? current : { ...current, sizes },
    );
  }, []);

  return {
    layout,
    active: activeSession(layout),
    open,
    close,
    activate,
    toggleSplit,
    saveSizes,
  };
}

type Navigation = ReturnType<typeof useSessionNavigation>;

const narrowView = "(max-width: 760px), (max-height: 480px) and (max-width: 940px)";
function mediaSubscribe(onChange: () => void) {
  const media = window.matchMedia(narrowView);
  media.addEventListener("change", onChange);
  return () => media.removeEventListener("change", onChange);
}
export function useNarrowView() {
  return useSyncExternalStore(
    mediaSubscribe,
    () => window.matchMedia(narrowView).matches,
    () => false,
  );
}

function tabID(key: string) {
  return "session-tab-" + encodeURIComponent(key);
}

function paneID(pane: SessionPane) {
  return "session-pane-" + pane;
}

const paneNames: Record<SessionPane, string> = {
  primary: "첫 번째 세션",
  secondary: "두 번째 세션",
};
const paneOrder = ["primary", "secondary"] as const;

function providerLabel(id: string | undefined, providers: Provider[]) {
  const provider = providers.find((item) => item.id === id);
  if (!provider || !provider.name) return id;
  return providers.some((item) => item.id !== id && item.name === provider.name)
    ? `${provider.name} (${provider.id})`
    : provider.name;
}

export function sessionTabName(
  session: Session,
  projects: Project[],
  providers: Provider[],
) {
  const project = projects.find((project) => project.id === session.project);
  const workspace = project?.workspaces.find(
    (workspace) => workspace.id === session.workspace,
  );
  return [
    session.title,
    project?.name ?? session.project,
    providerLabel(session.provider, providers),
    project && project.workspaces.length > 1 ? workspace?.directory : undefined,
  ]
    .filter(Boolean)
    .join(" · ");
}

export function SessionTabs({
  navigation,
  sessions,
  projects,
  providers,
  onSelect,
  onClose,
  onToggleSplit,
  selected = true,
}: {
  navigation: Navigation;
  sessions: Session[];
  projects: Project[];
  providers: Provider[];
  onSelect: (key: string) => void;
  onClose?: (key: string) => void;
  onToggleSplit?: () => void;
  selected?: boolean;
}) {
  const { layout, active } = navigation;
  const buttons = useRef(new Map<string, HTMLButtonElement>());
  const byKey = new Map(sessions.map((session) => [session.key, session]));
  const tabs = layout.tabs.filter((key) => byKey.has(key));
  if (!tabs.length) return null;
  const close = onClose ?? navigation.close;
  const toggleSplit = onToggleSplit ?? navigation.toggleSplit;

  function remove(index: number) {
    const key = tabs[index];
    const replacement = activeSession(closeSessionTab(layout, key));
    close(key);
    buttons.current.get(replacement)?.focus();
  }

  function keyboard(event: KeyboardEvent<HTMLButtonElement>, index: number) {
    switch (event.key) {
      case "Delete": {
        event.preventDefault();
        remove(index);
        return;
      }
      case "ArrowLeft":
      case "ArrowRight":
      case "Home":
      case "End": {
        event.preventDefault();
        let next: string;
        if (event.key === "Home") next = tabs[0];
        else if (event.key === "End") next = tabs[tabs.length - 1];
        else
          next =
            tabs[
              (index + (event.key === "ArrowLeft" ? -1 : 1) + tabs.length) %
                tabs.length
            ];
        onSelect(next);
        buttons.current.get(next)?.focus();
      }
    }
  }

  return (
    <div className="session-tabbar">
      <div className="session-tab-scroll"><div className="session-tab-grid" style={{gridTemplateColumns:`repeat(${tabs.length}, max-content)`}}>
      <div className="session-tablist" role="tablist" aria-label="열린 세션">
        {tabs.map((key, index) => {
          const session = byKey.get(key)!;
          const label = sessionTabName(session, projects, providers);
          const pane =
            layout.primary === key
              ? "primary"
              : layout.split && layout.secondary === key
                ? "secondary"
                : undefined;
          const current = selected && active === key;
          return (
            <div
              className="session-tab"
              data-current={current}
              data-pane={pane}
              key={key}
            >
              <button
                aria-controls={paneID(pane ?? layout.focused)}
                aria-label={label}
                aria-selected={current}
                className="session-tab-main"
                id={tabID(key)}
                onClick={() => onSelect(key)}
                onKeyDown={(event) => keyboard(event, index)}
                ref={(element) => {
                  if (element) buttons.current.set(key, element);
                  else buttons.current.delete(key);
                }}
                role="tab"
                tabIndex={
                  key === active || (!tabs.includes(active) && index === 0)
                    ? 0
                    : -1
                }
                title={label}
                type="button"
              >
                <span>{session.title}</span>
                <small>
                  {projects.find((project) => project.id === session.project)
                    ?.name ?? session.project}{" "}
                  · {providerLabel(session.provider, providers)}
                </small>
              </button>

            </div>
          );
        })}
      </div>
      {tabs.map((key,index)=>(              <button key={key} style={{gridColumn:index+1}}
                aria-label={sessionTabName(byKey.get(key)!,projects,providers) + " 탭 닫기"}
                className="session-tab-close"
                onClick={() => remove(index)}
                title="탭 닫기"
                type="button"
              >
                <X aria-hidden="true" size={14} />
              </button>))}</div></div>
      <button
        aria-label={layout.split ? "분할 보기 닫기" : "분할 보기"}
        aria-pressed={layout.split}
        className="session-split-toggle"
        onClick={toggleSplit}
        title={layout.split ? "분할 보기 닫기" : "분할 보기"}
        type="button"
      >
        {layout.split ? <PanelTopClose size={17} /> : <Columns2 size={17} />}
      </button>
    </div>
  );
}

export function SessionPanes({
  navigation,
  renderSession,
  onFocus,
}: {
  navigation: Navigation;
  renderSession: (key: string, pane: SessionPane) => ReactNode;
  onFocus?: (pane: SessionPane) => void;
}) {
  const narrow = useNarrowView();
  const { layout } = navigation;
  function focus(pane: SessionPane) {
    if (layout.focused === pane) return;
    navigation.activate(pane);
    onFocus?.(pane);
  }
  function paneContents(pane: SessionPane) {
    const key = layout[pane];
    return (
      <section
        aria-label={key ? undefined : paneNames[pane]}
        aria-labelledby={key ? tabID(key) : undefined}
        className="session-pane"
        data-focused={layout.focused === pane}
        id={paneID(pane)}
        onFocusCapture={() => focus(pane)}
        onPointerDownCapture={() => focus(pane)}
        role={key ? "tabpanel" : "region"}
      >
        {key ? (
          renderSession(key, pane)
        ) : (
          <button
            className="session-pane-empty"
            onClick={() => focus(pane)}
            type="button"
          >
            {paneNames[pane]} 열기
            <span>탭이나 사이드바에서 세션을 선택하세요.</span>
          </button>
        )}
      </section>
    );
  }
  return (
    <div className="session-panes">
      {layout.split && narrow && (
        <nav aria-label="분할 세션 전환" className="session-pane-picker">
          {paneOrder.map((pane) => (
            <button
              aria-pressed={layout.focused === pane}
              key={pane}
              onClick={() => focus(pane)}
              type="button"
            >
              {paneNames[pane]}
            </button>
          ))}
        </nav>
      )}
      {layout.split && !narrow ? (
        <Group
          className="session-pane-group"
          defaultLayout={{
            primary: layout.sizes[0],
            secondary: layout.sizes[1],
          }}
          onLayoutChanged={(sizes, change) => {
            if (change.isUserInteraction) {
              const latest = change.requestedLayout ?? sizes;
              navigation.saveSizes(latest.primary, latest.secondary);
            }
          }}
          orientation="horizontal"
        >
          <Panel id="primary" minSize="25%" className="session-pane-shell">
            {paneContents("primary")}
          </Panel>
          <Separator
            aria-label="세션 패널 너비 조절"
            className="session-pane-divider"
          />
          <Panel id="secondary" minSize="25%" className="session-pane-shell">
            {paneContents("secondary")}
          </Panel>
        </Group>
      ) : (
        paneContents(layout.split ? layout.focused : "primary")
      )}
    </div>
  );
}

export type NavigationSearchItem = {
  kind: "project" | "session" | "task";
  id: string;
  title: string;
  project: string;
  session?: string;
  workspace?: string;
  provider?: string;
  status?: string;
  epoch?: string;
};

export function navigationResultKey(item: NavigationSearchItem) {
  return JSON.stringify([
    item.kind,
    item.project,
    item.session,
    item.provider,
    item.id,
    item.epoch,
  ]);
}

const searchLabels = { project: "프로젝트", session: "세션", task: "작업" };

export function CommandPalette({
  projects,
  sessions,
  providers,
  onProject,
  onSession,
  onTask,
  actions = [],
}: {
  projects: Project[];
  sessions: Session[];
  providers: Provider[];
  onProject: (id: string) => void;
  onSession: (key: string, project?: string) => void;
  onTask: (session: string, project: string, id: string, epoch: string) => void;
  actions?: { id: string; title: string; invoke: () => void }[];
}) {
  const [open, setOpen] = useState(false);
  const [input, setInput] = useState("");
  const [response, setResponse] = useState<{
    query: string;
    items: NavigationSearchItem[];
    error?: boolean;
  }>();
  const nextAction = useRef<(() => void) | undefined>(undefined);
  const trigger = useRef<HTMLButtonElement>(null);
  const searchInput = useRef<HTMLInputElement>(null);
  const query = input.trim();
  const close = useCallback(() => {
    setInput("");
    setResponse(undefined);
    setOpen(false);
  }, []);

  useEffect(() => {
    const keyboard = (event: globalThis.KeyboardEvent) => {
      if (
        event.defaultPrevented ||
        event.repeat ||
        event.altKey ||
        event.shiftKey ||
        (!event.ctrlKey && !event.metaKey) ||
        event.key.toLowerCase() !== "k"
      )
        return;
      event.preventDefault();
      if (open) close();
      else setOpen(true);
    };
    window.addEventListener("keydown", keyboard);
    return () => window.removeEventListener("keydown", keyboard);
  }, [close, open]);
  useEffect(() => {
    if (!open) return;
    const controller = new AbortController();
    const timer = setTimeout(() => {
      void api<{ items: NavigationSearchItem[] }>(
        "/api/search?" + new URLSearchParams({ q: query }),
        undefined,
        controller.signal,
      ).then(
        (result) => {
          if (!controller.signal.aborted)
            setResponse({ query, items: result.items });
        },
        () => {
          if (!controller.signal.aborted)
            setResponse({ query, items: [], error: true });
        },
      );
    }, 140);
    return () => {
      clearTimeout(timer);
      controller.abort();
    };
  }, [open, query]);

  const result = response?.query === query ? response : undefined;
  const commands = [
    {
      id: "overview",
      title: "전체 프로젝트 개요",
      invoke: () => onProject(""),
    },
    ...actions,
  ];
  const shownCommands = commands.filter((item) =>
    item.title.toLowerCase().includes(query.toLowerCase()),
  );
  function invoke(action: () => void) {
    nextAction.current = action;
    close();
  }

  return (
    <>
      <button
        aria-keyshortcuts="Control+K Meta+K"
        aria-label="명령 팔레트"
        className="icon navigation-search"
        onClick={() => setOpen(true)}
        ref={trigger}
        title="명령 팔레트"
        type="button"
      >
        <Search aria-hidden="true" size={17} />
      </button>
      <Dialog
        onOpenChange={(next) => {
          if (next) setOpen(true);
          else close();
        }}
        open={open}
      >
        <DialogContent
          className="modal navigation-palette"
          onOpenAutoFocus={(event) => {
            event.preventDefault();
            searchInput.current?.focus();
          }}
          onCloseAutoFocus={(event) => {
            event.preventDefault();
            trigger.current?.focus();
            const action = nextAction.current;
            nextAction.current = undefined;
            action?.();
          }}
          title="명령 팔레트"
        >
          <Command
            label="세션 검색"
            loop
            shouldFilter={false}
            vimBindings={false}
          >
            <Command.Input
              ref={searchInput}
              aria-label="세션 검색"
              onValueChange={setInput}
              placeholder="프로젝트, 세션, 작업 검색"
              value={input}
            />
            <Command.List label="검색 결과">
              {shownCommands.length > 0 && (
                <Command.Group heading="명령">
                  {shownCommands.map((item) => (
                    <Command.Item
                      key={item.id}
                      value={"action:" + item.id}
                      onSelect={() => invoke(item.invoke)}
                    >
                      <span>{item.title}</span>
                    </Command.Item>
                  ))}
                </Command.Group>
              )}
              {result?.error && (
                <p role="status">검색 결과를 가져오지 못했습니다.</p>
              )}
              {!result && <p role="status">검색 중</p>}
              {result &&
                !result.error &&
                !shownCommands.length &&
                !result.items.length && (
                  <Command.Empty>검색 결과가 없습니다.</Command.Empty>
                )}
              {(
                Object.keys(searchLabels) as NavigationSearchItem["kind"][]
              ).map((kind) => {
                const items =
                  result?.items.filter((item) => item.kind === kind) ?? [];
                if (!items.length) return null;
                return (
                  <Command.Group heading={searchLabels[kind]} key={kind}>
                    {items.map((item) => {
                      const key = navigationResultKey(item);
                      const session = sessions.find(
                        (row) => row.key === item.session,
                      );
                      const project = projects.find(
                        (row) => row.id === item.project,
                      );
                      const workspace = project?.workspaces.find(
                        (row) => row.id === item.workspace,
                      );
                      const detail =
                        kind === "project"
                          ? project?.directory
                          : [
                              kind === "task" ? session?.title : undefined,
                              project?.name ?? item.project,
                              providerLabel(item.provider, providers),
                              workspace?.directory,
                              item.status === "offline"
                                ? "오프라인"
                                : item.status && statusText(item.status),
                            ]
                              .filter(Boolean)
                              .join(" · ");
                      return (
                        <Command.Item
                          key={key}
                          value={key}
                          onSelect={() =>
                            invoke(() => {
                              if (kind === "project") onProject(item.project);
                              else if (kind === "task" && item.session)
                                onTask(item.session, item.project, item.id, item.epoch ?? "");
                              else if (item.session)
                                onSession(item.session, item.project);
                              else if (kind === "session")
                                onSession(item.id, item.project);
                            })
                          }
                        >
                          <span>{item.title}</span>
                          {detail && <small>{detail}</small>}
                        </Command.Item>
                      );
                    })}
                  </Command.Group>
                );
              })}
            </Command.List>
          </Command>
        </DialogContent>
      </Dialog>
    </>
  );
}
