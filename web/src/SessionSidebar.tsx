import {
  useCallback,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
  type KeyboardEvent,
} from "react";
import {
  defaultRangeExtractor,
  useVirtualizer,
  type Range,
} from "@tanstack/react-virtual";
import { ActionMenu, type MenuAction } from "./ui/action-menu";
import { Activity, ChevronRight, FolderGit2, GitBranch, MessageSquare, Plus, Pin, Star } from "lucide-react";
import {
  observedSessionStatus,
  statusOptions,
  statusText,
  type Project,
  type Provider,
  type Session,
} from "./state";

type Row =
  | {
      type: "group";
      key: string;
      name: string;
      description: string;
      count: number;
    }
  | { type: "workspace"; key: string; directory: string }
  | { type: "session"; key: string; session: Session; directory?: string };

function groupedRows(
  sessions: Session[],
  projects: Project[],
  providers: Map<string, Provider>,
  byStatus: boolean,
  collapsed: Set<string>,
  includeEmpty: boolean,
) {
  const groups = new Map<
    string,
    {
      header: Extract<Row, { type: "group" }>;
      workspaces: Map<string, { directory: string; sessions: Session[] }>;
      sessions: Session[];
    }
  >();
  function group(
    id: string,
    name: string,
    description: string,
    workspaces: Project["workspaces"] = [],
  ) {
    groups.set(id, {
      header: {
        type: "group",
        key: (byStatus ? "status:" : "project:") + id,
        name,
        description,
        count: 0,
      },
      workspaces: new Map(
        workspaces.map((ws) => [
          ws.id,
          { directory: ws.directory, sessions: [] },
        ]),
      ),
      sessions: [],
    });
  }
  if (byStatus) {
    for (const [id, name] of Object.entries(statusOptions))
      group(id, name, name);
  } else {
    for (const project of projects) {
      group(
        project.id,
        project.name,
        project.directory,
        project.workspaces.length > 1 ? project.workspaces : [],
      );
    }
  }
  for (const session of sessions) {
    const id = byStatus
      ? observedSessionStatus(session, providers.get(session.provider))
      : session.project;
    const owner = groups.get(id);
    if (!owner) continue;
    owner.header.count++;
    (owner.workspaces.get(session.workspace)?.sessions ?? owner.sessions).push(
      session,
    );
  }
  const rows: Row[] = [];
  function appendSessions(items: Session[], directory?: string) {
    for (const session of items)
      rows.push({
        type: "session",
        key: "session:" + session.key,
        session,
        directory,
      });
  }
  for (const owner of groups.values()) {
    if (!owner.header.count && (byStatus || !includeEmpty)) continue;
    rows.push(owner.header);
    if (collapsed.has(owner.header.key)) continue;
    for (const [id, workspace] of owner.workspaces) {
      if (!includeEmpty && !workspace.sessions.length) continue;
      rows.push({
        type: "workspace",
        key: JSON.stringify([owner.header.key, id]),
        directory: workspace.directory,
      });
      appendSessions(workspace.sessions, workspace.directory);
    }
    appendSessions(owner.sessions);
  }
  return rows;
}

const rowHeight = 36;
const estimateSize = () => rowHeight;

export function SessionSidebar({
  sessions,
  projects,
  providerByID,
  projectByID,
  byStatus,
  includeEmpty,
  filtered,
  filterScope,
  active,
  visible,
  choose, openProject, create, projectActions, sessionActions, pins, seen, currentProject,
}: {
  sessions: Session[];
  projects: Project[];
  providerByID: Map<string, Provider>;
  projectByID: Map<string, Project>;
  byStatus: boolean;
  includeEmpty: boolean;
  filtered: boolean;
  filterScope: string;
  active: string;
  visible: boolean;
  choose: (key: string) => void;
  openProject: (id: string) => void;
  create: (id: string) => void;
  projectActions: (id: string) => MenuAction[];
  sessionActions: (session: Session) => MenuAction[];
  pins: Record<string, number>;
  seen: Record<string, number>;
  currentProject?: string;
}) {
  const [collapsed, setCollapsed] = useState(() => new Set<string>());
  const rows = useMemo(
    () =>
      groupedRows(
        sessions,
        projects,
        providerByID,
        byStatus,
        collapsed,
        includeEmpty,
      ),
    [sessions, projects, providerByID, byStatus, collapsed, includeEmpty],
  );
  const positions = useMemo(
    () => new Map(rows.map((row, i) => [row.key, i])),
    [rows],
  );
  const scroller = useRef<HTMLDivElement>(null);
  const [focused, setFocused] = useState("");
  const pending = useRef("");
  const lastFocusedIndex = useRef(0);
  const virtual = rows.length > 64;
  const getScrollElement = useCallback(() => scroller.current, []);
  const getItemKey = useCallback((i: number) => rows[i].key, [rows]);
  const rangeExtractor = useCallback(
    (range: Range) => {
      const rangeRows = defaultRangeExtractor(range);
      const i = positions.get(focused);
      if (i !== undefined && !rangeRows.includes(i))
        return [...rangeRows, i].sort((a, b) => a - b);
      return rangeRows;
    },
    [positions, focused],
  );
  const list = useVirtualizer({
    count: rows.length,
    enabled: virtual && visible,
    getScrollElement,
    getItemKey,
    rangeExtractor,
    estimateSize,
    overscan: 5,
  });

  function scrollTo(i: number) {
    if (virtual) list.scrollToIndex(i, { align: "auto" });
    else
      scroller.current
        ?.querySelector<HTMLElement>(`[data-side-index="${i}"]`)
        ?.scrollIntoView({ block: "nearest" });
  }
  const revealed = useRef<{ filter: string; session: string } | undefined>(
    undefined,
  );
  const selectedIndex = positions.get("session:" + active);
  useLayoutEffect(() => {
    if (!visible) {
      revealed.current = undefined;
      return;
    }
    const last = revealed.current;
    const session = selectedIndex === undefined ? "" : active;
    if (last?.session === session && last.filter === filterScope) return;
    revealed.current = { filter: filterScope, session };
    if (selectedIndex !== undefined) scrollTo(selectedIndex);
    else if (last?.filter !== filterScope && scroller.current)
      scroller.current.scrollTop = 0;
  }, [active, visible, selectedIndex, virtual, filterScope]);

  function focusRow(index: number) {
    pending.current = rows[index].key;
    setFocused(pending.current);
    scrollTo(index);
    const button = scroller.current?.querySelector<HTMLButtonElement>(
      `[data-side-index="${index}"] button`,
    );
    if (button) {
      pending.current = "";
      button.focus({ preventScroll: true });
    }
  }

  useLayoutEffect(() => {
    // A Native summary can remove a session while its button has keyboard focus.
    if (
      !visible ||
      !focused ||
      positions.has(focused) ||
      document.activeElement !== document.body
    )
      return;
    let index = Math.min(lastFocusedIndex.current, rows.length - 1);
    while (rows[index]?.type === "workspace") index--;
    if (index >= 0) focusRow(index);
    else scroller.current?.focus({ preventScroll: true });
  }, [visible, focused, positions]);

  function onKey(event: KeyboardEvent<HTMLDivElement>) {
    if (event.ctrlKey || event.metaKey || event.altKey) return;
    const button = (event.target as HTMLElement).closest<HTMLButtonElement>(
      "button",
    );
    const raw =
      button?.closest<HTMLElement>("[data-side-index]")?.dataset.sideIndex;
    if (raw === undefined) return;
    const from = Number(raw);
    let step = 1;
    let next = from + 1;
    switch (event.key) {
      case "End":
        step = -1;
        next = rows.length - 1;
        break;
      case "Home":
        next = 0;
        break;
      case "ArrowUp":
        step = -1;
        next = from - 1;
        break;
      case "ArrowDown":
        break;
      case "Tab":
        if (!virtual) return;
        const siblings = button?.closest("li")?.querySelectorAll("button");
        if (siblings?.length && button !== siblings[event.shiftKey ? 0 : siblings.length - 1]) return;
        if (event.shiftKey) {
          step = -1;
          next = from - 1;
        }
        break;
      default:
        return;
    }
    while (rows[next]?.type === "workspace") next += step;
    if (!rows[next]) return; // Tab at the first/last row continues outside the list.
    event.preventDefault();
    focusRow(next);
  }
  function bind(key: string, node: HTMLButtonElement | null) {
    if (node && pending.current === key) {
      pending.current = "";
      node.focus({ preventScroll: true });
    }
  }
  function render(row: Row) {
    if (row.type === "workspace")
      return (
        <div className="sidebar-workspace" title={row.directory}>
          <GitBranch size={12} aria-hidden="true" />
          <code>{row.directory}</code>
        </div>
      );
    if (row.type === "group") {
      const expanded = !collapsed.has(row.key);
      const toggle = () => setCollapsed((before) => {
        const next = new Set(before);
        if (expanded) next.add(row.key);
        else next.delete(row.key);
        return next;
      });
      if (byStatus) return <button className="session-group" aria-expanded={expanded}
        ref={(node) => bind(row.key, node)} onClick={toggle}><Activity size={13} />{row.name}<small>{row.count}</small></button>;
      const id = row.key.slice("project:".length);
      return <ActionMenu label={row.name + " 메뉴"} actions={projectActions(id)}>
        <button className="branch-toggle" ref={(node) => bind(row.key, node)}
          aria-expanded={expanded} aria-label={row.name + " 펼침 전환"} onClick={toggle}>
          <ChevronRight size={13} />
        </button>
        <button className="session-group" title={row.description} data-current={currentProject === id}
          aria-label={row.name + " 개요"} onClick={() => openProject(id)}>
          <FolderGit2 size={15} /><span>{row.name}</span>{projectByID.get(id)?.favorite && <Star size={12} aria-label="즐겨찾기" />}<small>{row.count}</small>
        </button>
        <button className="tree-add" onClick={() => create(id)} aria-label={row.name + " 새 세션"}><Plus size={14} /></button>
      </ActionMenu>;
    }
    const session = row.session;
    const provider = providerByID.get(session.provider);
    const owner = projectByID.get(session.project);
    const status = observedSessionStatus(session, provider);
    const label = byStatus
      ? owner?.name
      : status === "offline"
        ? statusOptions.offline
        : statusText(session.status);
    return (
      <ActionMenu label={session.title + " 메뉴"} actions={sessionActions(session)}>
      <button
        ref={(node) => bind(row.key, node)}
        className={"session " + (active === session.key ? "selected" : "")}
        aria-current={active === session.key || undefined}
        aria-description={[owner?.name ?? session.project, row.directory]
          .filter(Boolean)
          .join(" · ")}
        title={session.title}
        onClick={() => choose(session.key)}
      >
        {pins[session.key] ? <Pin size={13} /> : <MessageSquare size={13} />}
        <span>{session.title}</span>
        {active !== session.key && session.updated > (seen[session.key] ?? 0) && <i className="unread-dot" aria-label="읽지 않음" />}
        <small data-status={status}>
          {label} · v{provider?.version.split(".")[0] ?? "?"}
        </small>
      </button>
      </ActionMenu>
    );
  }

  const visibleRows = virtual
    ? list.getVirtualItems()
    : rows.map((_, index) => ({ index, start: 0 }));
  return (
    <div
      ref={scroller}
      className="session-list"
      tabIndex={-1}
      onKeyDown={onKey}
      onFocus={(event) => {
        const index = (event.target as HTMLElement).closest<HTMLElement>(
          "[data-side-index]",
        )?.dataset.sideIndex;
        if (index !== undefined && rows[Number(index)]) {
          lastFocusedIndex.current = Number(index);
          setFocused(rows[Number(index)].key);
        }
      }}
      onBlur={(event) => {
        if (
          event.relatedTarget &&
          !event.currentTarget.contains(event.relatedTarget)
        ) {
          pending.current = "";
          setFocused("");
        }
      }}
    >
      <ul
        className={"sidebar-rows" + (virtual ? " sidebar-window" : "")}
        aria-label="세션 목록"
        style={virtual ? { height: list.getTotalSize() } : undefined}
      >
        {visibleRows.map(({ index, start }) => {
          const row = rows[index];
          return (
            <li
              key={row.key}
              data-side-index={index}
              aria-posinset={index + 1}
              aria-setsize={rows.length}
              style={
                virtual
                  ? { height: rowHeight, transform: `translateY(${start}px)` }
                  : undefined
              }
            >
              {render(row)}
            </li>
          );
        })}
      </ul>
      {!sessions.length && (
        <p className="hint">
          {filtered ? "일치하는 세션이 없습니다." : "아직 세션이 없습니다."}
        </p>
      )}
    </div>
  );
}
