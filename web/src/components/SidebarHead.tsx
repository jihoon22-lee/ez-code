// What stands around the list of the sidebar: the views above it, the line
// that searches it, shows its archive and registers a Project, and the views
// below. On a touch screen everything here is 44px high.
import { useRef, useState, type ReactNode } from "react";
import { flushSync } from "react-dom";
import { Archive, CalendarClock, FolderPlus, LayoutGrid, ListTodo, Search, X } from "lucide-react";
import { GROUP_LABEL, type ProgressGroup } from "../lib/progress";
import { cn } from "../lib/utils";
import { useGroupCounts } from "../store/session-lists";
import { useUI } from "../store/ui-store";
import { useBriefWork } from "../store/work";
import { GROUP_DOT } from "./SessionProgress";
import { useToday } from "./work/parts";

/** The view on screen; for a collection which one. */
const useView = () => useUI((s) => (s.mainView === "collection" ? s.collection : s.mainView));

export function SidebarViews({ touch }: { touch: boolean }) {
  const view = useView();
  const { working, failed, done } = useGroupCounts();
  const { openOverview, openCollection, openSchedules } = useUI.getState();
  return (
    <nav aria-label="핵심 보기" className="px-[8px] py-[6px] border-b border-border shrink-0">
      <View active={view === "overview"} touch={touch} icon={<LayoutGrid size={14} />} label="전체 프로젝트" onClick={openOverview}>
        <StateCount dot="working" count={working} name={`${GROUP_LABEL.working} ${working}`} active={view === "running"} touch={touch} onClick={() => openCollection("running")} />
        <StateCount
          dot={failed ? "failed" : "done"}
          count={failed + done}
          name={`${GROUP_LABEL.done} ${failed + done}${failed ? `, ${GROUP_LABEL.failed} ${failed}` : ""}`}
          active={view === "review"}
          touch={touch}
          onClick={() => openCollection("review")}
        />
      </View>
      <WorkView active={view === "work"} touch={touch} />
      <View active={view === "schedules"} touch={touch} icon={<CalendarClock size={14} />} label="예약" onClick={() => openSchedules()} />
    </nav>
  );
}

/** The tasks and notes; the number is of the tasks that wait for the user's look. */
function WorkView({ active, touch }: { active: boolean; touch: boolean }) {
  const review = useBriefWork(useToday(), (s) => s.omittedReview + s.tasks.filter((t) => t.status === "review" || t.status === "proposed").length);
  return <View active={active} touch={touch} icon={<ListTodo size={14} />} label="작업과 메모" count={review} onClick={() => useUI.getState().openWork()} />;
}

function View({ active, touch, icon, label, count, onClick, children }: { active: boolean; touch: boolean; icon: ReactNode; label: string; count?: number; onClick: () => void; children?: ReactNode }) {
  return (
    <div className={cn("flex items-center rounded-md transition-colors", touch ? "h-[44px]" : "h-32px", active ? "bg-panel2 ez-open-row" : "hover:bg-panel2/60")}>
      <button
        type="button"
        onClick={onClick}
        aria-current={active ? "page" : undefined}
        className="flex-1 min-w-0 h-full flex items-center gap-[10px] px-[9px] rounded-md text-left text-13 text-text cursor-pointer"
      >
        <span className="shrink-0 text-dim">{icon}</span>
        <span className="flex-1 truncate">{label}</span>
        {Boolean(count) && <span className="shrink-0 text-12 text-dim tabular-nums">{count}</span>}
      </button>
      {children}
    </div>
  );
}

/** How many sessions are in one state, and the way to them. Nothing when there are none. */
function StateCount({ dot, count, name, active, touch, onClick }: { dot: ProgressGroup; count: number; name: string; active: boolean; touch: boolean; onClick: () => void }) {
  if (count === 0) return null;
  return (
    <button
      type="button"
      aria-label={name}
      title={name}
      aria-current={active ? "page" : undefined}
      onClick={onClick}
      className={cn(
        "inline-flex items-center justify-center gap-[5px] rounded text-12 tabular-nums shrink-0 cursor-pointer transition-colors last:mr-[3px]",
        touch ? "h-full min-w-[44px]" : "h-24px px-[6px]",
        active ? "bg-panel2 text-text ez-open-row" : "text-dim hover:text-text hover:bg-panel3",
      )}
    >
      <span aria-hidden className={cn("h-2 w-2 rounded-full shrink-0", GROUP_DOT[dot])} />
      {count}
    </button>
  );
}

const TOOL = "inline-flex items-center justify-center rounded shrink-0 cursor-pointer transition-colors";
const REST = "text-dim hover:text-text hover:bg-panel2";

/**
 * The line above the list. A search and the archive stay in sight, with the
 * button that ends them, for as long as they decide what the list shows.
 */
export function SidebarTools({ projects, touch }: { projects: number; touch: boolean }) {
  const query = useUI((s) => s.sidebarQuery);
  const archived = useUI((s) => s.sidebarFilter === "archived");
  const { setSidebarQuery, setSidebarFilter, setAddProjectOpen } = useUI.getState();
  const [opened, setOpened] = useState(false);
  const field = useRef<HTMLInputElement>(null);
  const opener = useRef<HTMLButtonElement>(null);
  const searching = opened || query !== "";
  const search = () => {
    // Focus within the tap itself: a phone opens its keyboard for nothing else.
    flushSync(() => setOpened(true));
    field.current?.focus();
  };
  const endSearch = () => {
    setOpened(false);
    setSidebarQuery("");
    opener.current?.focus();
  };
  const tool = cn(TOOL, touch ? "h-[44px] w-[44px]" : "h-24px w-24px");
  return (
    <div className="px-[8px] pt-[4px] shrink-0">
      <div className={cn("flex items-center gap-[4px] pl-[9px]", touch ? "h-[44px]" : "h-32px")}>
        <span className="flex-1 min-w-0 truncate text-12 text-dim">
          프로젝트 <span className="tabular-nums">{projects}</span>
        </span>
        <button ref={opener} type="button" title="찾기" aria-label="찾기" aria-expanded={searching} onClick={search} className={cn(tool, searching ? "text-text bg-panel2" : REST)}>
          <Search size={14} />
        </button>
        <button
          type="button"
          title="보관한 세션 보기"
          aria-label="보관한 세션 보기"
          aria-pressed={archived}
          onClick={() => setSidebarFilter(archived ? "all" : "archived")}
          className={cn(tool, archived ? "text-text bg-panel2" : REST)}
        >
          <Archive size={14} />
        </button>
        <button type="button" title="프로젝트 등록" aria-label="프로젝트 등록" onClick={() => setAddProjectOpen(true)} className={cn(tool, REST)}>
          <FolderPlus size={14} />
        </button>
      </div>
      {searching && (
        <div className="relative mb-[6px]">
          <Search size={13} aria-hidden className="absolute left-[9px] top-1/2 -translate-y-1/2 text-faint pointer-events-none" />
          <input
            ref={field}
            value={query}
            onChange={(e) => {
              // The field stays open when its last letter is deleted.
              setOpened(true);
              setSidebarQuery(e.target.value);
            }}
            onKeyDown={(e) => {
              if (e.key !== "Escape" || e.nativeEvent.isComposing) return;
              // On a phone Esc would close the drawer around the list as well.
              e.preventDefault();
              endSearch();
            }}
            placeholder="제목, 브랜치, 모델…"
            aria-label="프로젝트와 세션 찾기"
            className={cn("w-full pl-[28px] rounded-md bg-bg border border-border text-13 text-text placeholder:text-faint focus:border-accent outline-none", touch ? "h-[44px] pr-[44px]" : "h-32px pr-[30px]")}
          />
          <button type="button" title="찾기 끝내기" aria-label="찾기 끝내기" onClick={endSearch} className={cn(TOOL, "absolute inset-y-0 my-auto text-dim hover:text-text", touch ? "right-0 h-[44px] w-[44px]" : "right-[4px] h-24px w-24px")}>
            <X size={13} />
          </button>
        </div>
      )}
      {archived && (
        <div className="flex items-center gap-2 pl-[9px] mb-[2px] text-12 text-text">
          <span className="flex-1 min-w-0">보관한 세션만 보는 중</span>
          <button type="button" onClick={() => setSidebarFilter("all")} className={cn("rounded text-accent hover:bg-panel2 cursor-pointer", touch ? "h-[44px] px-[12px]" : "h-24px px-[6px]")}>
            끄기
          </button>
        </div>
      )}
    </div>
  );
}

export function SidebarFoot({ touch }: { touch: boolean }) {
  const view = useView();
  const { openUsage, openDiagnostics } = useUI.getState();
  const foot = (label: string, active: boolean, open: () => void) => (
    <button
      type="button"
      // Not with the event, which would say what to open.
      onClick={() => open()}
      aria-current={active ? "page" : undefined}
      className={cn("rounded px-[9px] text-13 cursor-pointer transition-colors", touch ? "h-[44px]" : "h-24px", active ? "bg-panel2 text-text ez-open-row" : REST)}
    >
      {label}
    </button>
  );
  return (
    <nav aria-label="사용량과 진단" className="flex items-center gap-[4px] px-[8px] py-[5px] border-t border-border shrink-0">
      {foot("사용량", view === "usage", openUsage)}
      {foot("진단", view === "diagnostics", openDiagnostics)}
    </nav>
  );
}
