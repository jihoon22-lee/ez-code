// The 작업과 메모 screen: a list, a board, a calendar and the notes of all
// Projects or of one, and beside them the task or the note that is open.
// Where there is no room for both, what is open covers the rest.
import { useCallback, useEffect, useRef, useState, type ReactNode } from "react";
import { AlertTriangle, CalendarDays, Columns3, FileDown, ListTodo, MoreHorizontal, NotebookPen, Plus, RefreshCw, Search, StickyNote, X } from "lucide-react";
import { isImeEnter } from "../../lib/shortcuts";
import { STATUS_LABEL, workExportUrl, type TaskStatus } from "../../lib/work";
import { cn } from "../../lib/utils";
import { useAppStore } from "../../store/app-store";
import { useKnownProject, type WorkTab } from "../../store/ui/work";
import { useUI } from "../../store/ui-store";
import { reloadWork, useListedTasks, useWork } from "../../store/work";
import { ActionMenu, type MenuNode } from "../../ui/action-menu";
import { Button, EmptyState, IconButton, Input, Select } from "../../ui/primitives";
import { useElementWidth } from "../../ui/charts/use-width";
import { useKeptScroll } from "../use-kept-scroll";
import { NoteDetail } from "./NoteDetail";
import { NoteList } from "./NoteList";
import { TaskBoard } from "./TaskBoard";
import { TaskDetail } from "./TaskDetail";
import { TaskList } from "./TaskList";
import { WorkCalendar } from "./WorkCalendar";
import { enterResults, WorkSearch } from "./WorkSearch";

const TABS: { id: WorkTab; label: string; icon: ReactNode }[] = [
  { id: "list", label: "목록", icon: <ListTodo size={14} /> },
  { id: "board", label: "보드", icon: <Columns3 size={14} /> },
  { id: "calendar", label: "달력", icon: <CalendarDays size={14} /> },
  { id: "notes", label: "메모", icon: <StickyNote size={14} /> },
];

const COUNTED: TaskStatus[] = ["review", "doing", "todo", "proposed"];

export function WorkView() {
  const projects = useAppStore((s) => s.projects);
  const tab = useUI((s) => s.workTab);
  const project = useKnownProject(useUI((s) => s.workProject));
  const item = useUI((s) => s.workItem);
  const { openWork, setWorkTab, setWorkProject, showWorkItem, setWorkDialog } = useUI.getState();
  const loaded = useWork((s) => s.loaded);
  const error = useWork((s) => s.error);
  const [query, setQuery] = useState("");
  const close = useCallback(() => showWorkItem(null), [showWorkItem]);
  const [view, width] = useElementWidth<HTMLDivElement>();
  const covered = Boolean(item) && width > 0 && width < BESIDE;

  // A note is written for the Project of the filter, or for the first.
  const home = project || projects[0]?.id || "";
  const menu = (): MenuNode[] => {
    const wanted = project ? projects.filter((p) => p.id === project) : projects;
    return wanted.flatMap((p) => [
      { groupLabel: wanted.length > 1 ? `${p.name} 내보내기` : "내보내기" },
      { id: `markdown-${p.id}`, label: "Markdown 파일", icon: <FileDown size={13} />, onSelect: () => download(workExportUrl(p.id, "markdown")) },
      { id: `json-${p.id}`, label: "JSON 파일", icon: <FileDown size={13} />, onSelect: () => download(workExportUrl(p.id, "json")) },
    ]);
  };

  let body: ReactNode;
  if (projects.length === 0) {
    body = <EmptyState icon={<ListTodo size={18} />} title="등록한 프로젝트가 없습니다" description="프로젝트를 등록하면 그 프로젝트의 작업과 메모를 여기에서 관리할 수 있습니다." />;
  } else if (!loaded) {
    body = error ? (
      <EmptyState
        icon={<AlertTriangle size={18} />}
        title="작업과 메모를 불러오지 못했습니다"
        description={error}
        action={
          <Button variant="primary" onClick={reloadWork}>
            <RefreshCw size={13} /> 다시 시도
          </Button>
        }
      />
    ) : (
      <p role="status" className="py-16 text-center text-13 text-faint">
        작업과 메모를 불러오는 중…
      </p>
    );
  } else if (query.trim()) {
    body = <WorkSearch query={query.trim()} project={project} />;
  } else if (tab === "board") {
    body = <TaskBoard project={project} />;
  } else if (tab === "calendar") {
    body = <WorkCalendar project={project} />;
  } else if (tab === "notes") {
    body = <NoteList project={project} />;
  } else {
    body = <TaskList project={project} />;
  }

  return (
    <div ref={view} className="@container/work relative h-full flex min-h-0" data-work-view={tab}>
      <div className="@container/lists flex-1 min-w-0 flex flex-col" inert={covered}>
        <div className="shrink-0 px-4 @2xl/lists:px-6 pt-4 space-y-3 border-b border-border">
          <div className="flex items-start justify-between gap-3">
            <div className="min-w-0">
              <h1 className="text-20 font-bold tracking-tight text-text">작업과 메모</h1>
              <Counts project={project} />
            </div>
            <div className="flex items-center gap-1.5 shrink-0">
              <Button variant="secondary" disabled={!home} onClick={() => openWork("notes", { kind: "note", project: home, id: "" })}>
                <NotebookPen size={14} /> <span className="hidden @md/lists:inline">메모 쓰기</span>
                <span className="sr-only @md/lists:hidden">메모 쓰기</span>
              </Button>
              <Button variant="primary" disabled={!home} onClick={() => setWorkDialog({ kind: "new", project })}>
                <Plus size={14} /> 작업 추가
              </Button>
            </div>
          </div>
          <div className="flex flex-col-reverse gap-x-4 gap-y-1 touch:gap-y-2 @3xl/lists:flex-row @3xl/lists:items-center">
            <div role="tablist" aria-label="보는 방법" className="flex @3xl/lists:gap-1 -mb-px">
              {TABS.map((t) => (
                <button
                  key={t.id}
                  type="button"
                  role="tab"
                  aria-selected={tab === t.id}
                  onClick={() => {
                    setQuery("");
                    setWorkTab(t.id);
                  }}
                  className={cn(
                    "flex-1 @3xl/lists:flex-none inline-flex items-center justify-center gap-1.5 h-36px pointer-coarse:h-[44px] px-2.5 border-b-2 text-13 font-medium cursor-pointer transition-colors -outline-offset-2 whitespace-nowrap",
                    tab === t.id ? "border-accent text-text" : "border-transparent text-dim hover:text-text",
                  )}
                >
                  {t.icon}
                  {t.label}
                </button>
              ))}
            </div>
            <div className="flex items-center gap-1.5 min-w-0 @3xl/lists:ml-auto @3xl/lists:pb-2">
              {projects.length > 1 && (
                <Select aria-label="프로젝트" className="min-w-0 flex-1 @3xl/lists:flex-initial @3xl/lists:max-w-[180px]" value={project} onChange={(e) => setWorkProject(e.target.value)}>
                  <option value="">모든 프로젝트</option>
                  {projects.map((p) => (
                    <option key={p.id} value={p.id}>
                      {p.name}
                    </option>
                  ))}
                </Select>
              )}
              <div className="relative min-w-0 flex-1 @3xl/lists:flex-initial @3xl/lists:w-52">
                <Search size={13} className="absolute left-2.5 top-1/2 -translate-y-1/2 text-faint pointer-events-none" aria-hidden />
                <Input
                  aria-label="작업과 메모 검색"
                  placeholder="검색"
                  className="pl-7.5 pr-8"
                  data-work-search
                  value={query}
                  onChange={(e) => setQuery(e.target.value)}
                  onKeyDown={(e) => {
                    if (e.key === "ArrowDown" && !isImeEnter(e) && enterResults(e.currentTarget)) e.preventDefault();
                  }}
                />
                {query && (
                  <button type="button" aria-label="검색어 지우기" onClick={() => setQuery("")} className="touch-hit absolute right-1.5 top-1/2 -translate-y-1/2 size-24px inline-flex items-center justify-center text-faint hover:text-text cursor-pointer">
                    <X size={13} />
                  </button>
                )}
              </div>
              <ActionMenu
                items={menu}
                header="작업과 메모"
                trigger={
                  <IconButton aria-label="작업과 메모 메뉴" disabled={projects.length === 0}>
                    <MoreHorizontal size={15} />
                  </IconButton>
                }
              />
            </div>
          </div>
        </div>
        {loaded && error && (
          <p role="alert" className="shrink-0 px-4 @2xl/lists:px-6 py-2 text-12 text-warning bg-warning/10 border-b border-warning/35 break-words">
            새로 읽지 못해 이전에 받은 내용을 보여 줍니다. {error}
          </p>
        )}
        <div data-work-scroll ref={useKeptScroll(`work-${tab}`)} className="flex-1 min-h-0 overflow-y-auto">{body}</div>
      </div>
      {/* The title that is seen is out of reach with the lists. */}
      {covered && <h1 className="sr-only">작업과 메모</h1>}
      {item && (
        <Beside label={item.kind === "task" ? "작업 상세" : "메모"} onClose={close}>
          {item.kind === "task" ? (
            <TaskDetail key={item.id} project={item.project} id={item.id} onClose={close} />
          ) : (
            <NoteDetail project={item.project} id={item.id} onClose={close} />
          )}
        </Beside>
      )}
    </div>
  );
}

function download(url: string) {
  const link = document.createElement("a");
  link.href = url;
  link.download = "";
  link.click();
}

/** From this width on what is open stands beside the lists (`@4xl/work`), below it on top of them. */
const BESIDE = 784;

/** "확인 필요 2, 진행 중 1": what there is to do, in the order to look at it. */
function Counts({ project }: { project: string }) {
  const own = useListedTasks(project);
  const text = COUNTED.map((status) => [STATUS_LABEL[status], own.filter((t) => t.status === status).length] as const)
    .filter(([, count]) => count > 0)
    .map(([label, count]) => `${label} ${count}`)
    .join(", ");
  return <p className="mt-0.5 text-13 text-dim tabular-nums">{text || "열린 작업이 없습니다"}</p>;
}

/**
 * What is open, beside the lists. The keyboard goes with it: focus enters when
 * it opens and goes back to where it was when it closes.
 */
function Beside({ label, onClose, children }: { label: string; onClose: () => void; children: ReactNode }) {
  const ref = useRef<HTMLElement>(null);
  const [from] = useState(() => document.activeElement);
  useEffect(() => {
    // What is open may have put the focus in a field of its own.
    if (!ref.current?.contains(document.activeElement)) ref.current?.focus({ preventScroll: true });
    return () => {
      if (from instanceof HTMLElement && from.isConnected) from.focus({ preventScroll: true });
    };
  }, [from]);
  return (
    <aside
      ref={ref}
      aria-label={label}
      tabIndex={-1}
      onKeyDown={(e) => {
        // One an input or a menu has used for itself is not meant for the panel.
        if (e.key !== "Escape" || e.defaultPrevented || e.nativeEvent.isComposing) return;
        if (e.target instanceof HTMLElement && e.target.closest("input, textarea, select, [role='menu'], [role='dialog']")) return;
        e.preventDefault();
        onClose();
      }}
      className="absolute inset-0 z-10 bg-bg overflow-y-auto outline-none @4xl/work:static @4xl/work:w-[46%] @4xl/work:max-w-[620px] @4xl/work:min-w-[400px] @4xl/work:shrink-0 @4xl/work:border-l @4xl/work:border-border @4xl/work:bg-panel"
    >
      {children}
    </aside>
  );
}
