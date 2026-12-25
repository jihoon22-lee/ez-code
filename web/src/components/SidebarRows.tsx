// What the sidebar's lists are made of. A row gets the key of its session and
// reads the rest by it, so a session at work draws its own row again and
// nothing else (LeftSidebar.tsx makes the list).
import { memo, useCallback, type ReactNode } from "react";
import { ChevronDown, ChevronRight, Folder, GitBranch, ListTodo, MoreHorizontal, Pin, Plus, Settings2 } from "lucide-react";
import { buildSessionMenu } from "../lib/menus/session-menus";
import { targetFromPointer, type OpenTarget } from "../lib/pane-layout";
import { GROUP_LABEL, lineOf, type ProgressGroup } from "../lib/progress";
import type { ProgressSummary, Project } from "../lib/types";
import { cn } from "../lib/utils";
import { useAppStore } from "../store/app-store";
import { useProgress, useProgressStore } from "../store/progress";
import { useGroupCounts, useReplyCount } from "../store/session-lists";
import { sessionMenuActions, sessionMenuState } from "../store/session-menu";
import { useUI } from "../store/ui-store";
import { useBriefWork } from "../store/work";
import { useToday } from "./work/parts";
import { ActionMenu, ContextMenuArea, type MenuNode, type MenuSource } from "../ui/action-menu";
import { CountBadge } from "../ui/primitives";
import { AsksBadge, GROUP_DOT, ProgressDot, StateTime, Target } from "./SessionProgress";
import { UNTITLED } from "./SessionRow";

/** Deeper sub-agent levels stop indenting after this many steps. */
const MAX_INDENT_DEPTH = 3;
/** One indent step puts a child's guide line under its parent's chevron. */
const INDENT_STEP = 16;

/** What the user should look at, in three numbers; each opens its list. */
export function StatusStrip() {
  const reply = useReplyCount();
  const { working, failed, done } = useGroupCounts();
  const open = useUI((s) => (s.mainView === "collection" ? s.collection : ""));
  const openCollection = useUI((s) => s.openCollection);
  return (
    <div className="grid grid-cols-3 gap-1 pb-1.5">
      <StatusCell label="응답" name={`${GROUP_LABEL.reply} ${reply}`} count={reply} dot="reply" active={open === "attention"} onClick={() => openCollection("attention")} />
      <StatusCell label="작업 중" name={`${GROUP_LABEL.working} ${working}`} count={working} dot="working" active={open === "running"} onClick={() => openCollection("running")} />
      <StatusCell
        label="확인"
        name={`확인할 세션 ${failed + done}${failed ? `, ${GROUP_LABEL.failed} ${failed}` : ""}`}
        count={failed + done}
        dot={failed ? "failed" : "done"}
        active={open === "review"}
        onClick={() => openCollection("review")}
      />
    </div>
  );
}

function StatusCell({ label, name, count, dot, active, onClick }: { label: string; name: string; count: number; dot: ProgressGroup; active: boolean; onClick: () => void }) {
  return (
    <button
      type="button"
      aria-label={name}
      title={name}
      aria-pressed={active}
      onClick={onClick}
      className={cn(
        "flex flex-col items-start gap-0.5 rounded-md border px-2 py-1.5 text-left cursor-pointer transition-colors",
        active ? "bg-panel2 border-border2" : "bg-bg border-border hover:bg-panel2/70",
      )}
    >
      <span className="flex items-center gap-1.5 text-[12px] text-dim">
        <span aria-hidden className={cn("h-2 w-2 rounded-full shrink-0", count > 0 ? GROUP_DOT[dot] : "bg-faint/40")} />
        {label}
      </span>
      <span className={cn("text-[15px] leading-none font-semibold tabular-nums", count > 0 ? "text-text" : "text-faint")}>{count}</span>
    </button>
  );
}

export function NavButton({ active, icon, label, count, onClick }: { active: boolean; icon: ReactNode; label: string; count?: number; onClick: () => void }) {
  return (
    <button
      type="button"
      onClick={onClick}
      className={cn(
        "w-full flex items-center gap-2 px-2.5 h-8 rounded-md text-[12.5px] font-medium transition-colors cursor-pointer touch-target",
        active ? "bg-panel2 text-text border border-border" : "text-dim hover:text-text hover:bg-panel2/60 border border-transparent",
      )}
    >
      <span className={cn("shrink-0", active ? "text-accent" : "text-faint")}>{icon}</span>
      <span className="flex-1 text-left truncate">{label}</span>
      {count !== undefined && <CountBadge count={count} />}
    </button>
  );
}

/** The tasks and notes; the number is of the tasks that wait for the user's look. */
export function WorkNav({ active }: { active: boolean }) {
  const review = useBriefWork(useToday(), (s) => s.omittedReview + s.tasks.filter((t) => t.status === "review" || t.status === "proposed").length);
  return <NavButton active={active} icon={<ListTodo size={14} />} label="작업과 메모" count={review || undefined} onClick={() => useUI.getState().openWork()} />;
}

/** What the sessions of a folded Project are at. `roots`: their keys, one per line. */
function FoldedState({ roots }: { roots: string }) {
  const counts = useProgressStore((s) => {
    const of: Partial<Record<ProgressGroup, number>> = {};
    for (const key of roots.split("\n")) {
      const group = s.places[key]?.group;
      if (group) of[group] = (of[group] ?? 0) + 1;
    }
    return `${of.reply ?? 0},${of.failed ?? 0},${of.working ?? 0},${of.done ?? 0}`;
  });
  const [reply, failed, working, done] = counts.split(",").map(Number);
  const rest = [["failed", failed], ["working", working], ["done", done]] as const;
  return (
    <>
      <CountBadge count={reply} tone="input" title={`${GROUP_LABEL.reply} ${reply}`} />
      {rest.map(
        ([group, count]) =>
          count > 0 && (
            <span key={group} role="img" aria-label={`${GROUP_LABEL[group]} ${count}`} title={`${GROUP_LABEL[group]} ${count}`} className="inline-flex items-center gap-1 text-[12px] text-dim tabular-nums shrink-0">
              <span className={cn("h-2 w-2 rounded-full", GROUP_DOT[group])} />
              {count}
            </span>
          ),
      )}
    </>
  );
}

export const ProjectHeaderRow = memo(function ProjectHeaderRow({
  project,
  rootCount,
  roots,
  collapsed,
  menu,
}: {
  project: Project;
  rootCount: number;
  /** Keys of its sessions, one per line; only for a folded Project. */
  roots: string;
  collapsed: boolean;
  menu: (project: Project) => MenuNode[];
}) {
  const { toggleProjectCollapsed, openDraftSession, setProjectSettingsId } = useUI.getState();
  const items = useCallback(() => menu(project), [menu, project]);
  return (
    <ContextMenuArea items={items} header={project.name}>
      <div className="group flex items-center gap-1 px-1.5 h-8 rounded-md hover:bg-panel2/70 data-[state=open]:bg-panel2 has-[[data-state=open]]:bg-panel2">
        <button
          type="button"
          onClick={() => toggleProjectCollapsed(project.id)}
          aria-expanded={!collapsed}
          className="flex items-center gap-1.5 flex-1 min-w-0 text-left cursor-pointer"
        >
          <span className="text-faint shrink-0">{collapsed ? <ChevronRight size={13} /> : <ChevronDown size={13} />}</span>
          <Folder size={13} className="text-folder shrink-0" />
          <span className="text-[12.5px] font-semibold text-text truncate">{project.name}</span>
          {collapsed && rootCount > 0 && <span className="text-[12px] font-mono text-faint tabular-nums">{rootCount}</span>}
        </button>

        {collapsed && roots && <FoldedState roots={roots} />}

        <div className="flex items-center gap-0.5 opacity-80 group-hover:opacity-100">
          <button
            type="button"
            onClick={() => openDraftSession(project.id)}
            title={`${project.name}에 새 세션`}
            aria-label={`${project.name} 새 세션`}
            className="h-7 w-7 inline-flex items-center justify-center rounded text-dim hover:text-text hover:bg-panel3 cursor-pointer"
          >
            <Plus size={13} />
          </button>
          <button
            type="button"
            onClick={() => setProjectSettingsId(project.id)}
            title={`${project.name} 프로젝트 설정`}
            aria-label={`${project.name} 설정`}
            className="h-7 w-7 inline-flex items-center justify-center rounded text-dim hover:text-text hover:bg-panel3 cursor-pointer"
          >
            <Settings2 size={12} />
          </button>
          <ActionMenu
            items={items}
            header={project.name}
            trigger={
              <button
                type="button"
                aria-label={`${project.name} 메뉴`}
                className="h-7 w-7 pointer-coarse:h-8 pointer-coarse:w-8 inline-flex items-center justify-center rounded text-dim hover:text-text hover:bg-panel3 cursor-pointer pointer-fine:opacity-0 pointer-fine:group-hover:opacity-100 focus-visible:opacity-100 data-[state=open]:opacity-100"
              >
                <MoreHorizontal size={13} />
              </button>
            }
          />
        </div>
      </div>
    </ContextMenuArea>
  );
});

export function WorkspaceRow({ label, directory, menu }: { label: string; directory: string; menu: MenuSource }) {
  return (
    <ContextMenuArea items={menu} header={directory}>
      <div
        tabIndex={0}
        title={directory}
        className="group/ws flex items-center gap-1.5 pl-5 pr-1 py-0.5 rounded-md text-[12px] font-mono text-faint hover:bg-panel2/60 data-[state=open]:bg-panel2 has-[[data-state=open]]:bg-panel2 focus-visible:outline-2 focus-visible:outline-solid focus-visible:outline-accent -outline-offset-2"
      >
        <GitBranch size={11} className="shrink-0 text-dim" />
        <span className="truncate flex-1">{label}</span>
        <ActionMenu
          items={menu}
          header={directory}
          trigger={
            <button
              type="button"
              aria-label={`${label} 메뉴`}
              className="h-5 w-5 pointer-coarse:h-8 pointer-coarse:w-8 inline-flex items-center justify-center rounded text-faint hover:text-text hover:bg-panel3 cursor-pointer shrink-0 pointer-fine:opacity-0 pointer-fine:group-hover/ws:opacity-100 focus-visible:opacity-100 data-[state=open]:opacity-100"
            >
              <MoreHorizontal size={12} />
            </button>
          }
        />
      </div>
    </ContextMenuArea>
  );
}

/** Below the title: the step of the plan or what is done now, else where it runs, and the time that belongs to it. */
function SecondLine({ summary, provider, updated }: { summary: ProgressSummary; provider: string; updated: number }) {
  const line = lineOf(summary);
  return (
    <span className="flex items-baseline gap-2 mt-0.5 text-[12px] text-faint">
      {line ? (
        <span data-progress-line className="flex-1 min-w-0 flex items-baseline gap-1.5 text-dim">
          {line.count && <span className="shrink-0 font-semibold tabular-nums text-text">{line.count}</span>}
          <span className={line.target ? "shrink-0" : "truncate"}>{line.text}</span>
          <Target doing={line} />
        </span>
      ) : (
        <span className="flex-1 min-w-0 font-mono truncate">{provider}</span>
      )}
      <StateTime summary={summary} updated={updated} className="shrink-0" />
    </span>
  );
}

export interface SessionRowDialogs {
  rename: (key: string) => void;
  remove: (key: string) => void;
}

export const SessionItemRow = memo(function SessionItemRow({
  sessionKey,
  depth,
  childCount,
  below,
  expanded,
  active,
  visibleElsewhere,
  pinned,
  flash,
  filtering,
  provider,
  splitAvailable,
  dialogs,
}: {
  sessionKey: string;
  depth: number;
  /** Sub-agents directly under it. */
  childCount: number;
  /** All sub-agents below it. */
  below: number;
  expanded: boolean;
  active: boolean;
  visibleElsewhere: boolean;
  pinned: boolean;
  /** Just revealed by "사이드바에서 보기". */
  flash: boolean;
  filtering: boolean;
  /** Name of its Provider. */
  provider: string;
  splitAvailable: boolean;
  dialogs: SessionRowDialogs;
}) {
  const child = depth > 0;
  const title = useAppStore((s) => s.sessionsByKey[sessionKey]?.title) || (child ? "서브에이전트" : UNTITLED);
  const updated = useAppStore((s) => s.sessionsByKey[sessionKey]?.updated ?? 0);
  const summary = useProgress(sessionKey);
  const indent = Math.min(depth, MAX_INDENT_DEPTH) * INDENT_STEP;
  const menu = useCallback(() => {
    const state = sessionMenuState(sessionKey, splitAvailable);
    if (!state) return [];
    return buildSessionMenu(state, {
      ...sessionMenuActions(sessionKey),
      rename: () => dialogs.rename(sessionKey),
      remove: () => dialogs.remove(sessionKey),
    });
  }, [sessionKey, splitAvailable, dialogs]);
  const open = (target?: OpenTarget) => useUI.getState().openSession(sessionKey, target);
  const fold = `서브에이전트 ${childCount}개 ${expanded ? "접기" : "펼치기"}`;

  return (
    <ContextMenuArea items={menu} header={title}>
      <div
        data-sidebar-session={sessionKey}
        style={indent ? { marginLeft: indent } : undefined}
        className={cn(
          "group/row relative flex items-center gap-1 pr-1.5 rounded-md transition-colors data-[state=open]:ring-1 data-[state=open]:ring-accent/55 data-[state=open]:bg-panel2 has-[[data-state=open]]:ring-1 has-[[data-state=open]]:ring-accent/55",
          flash && "ring-2 ring-accent",
          child ? "py-1 pl-1" : "py-1.5 pl-1",
          active
            ? "bg-accent/14 text-text border border-accent/35"
            : visibleElsewhere
              ? "bg-panel2/70 text-text border border-border2"
              : "text-dim hover:text-text hover:bg-panel2/80 border border-transparent",
        )}
      >
        {child && <span aria-hidden className="absolute -left-[2px] -top-0.5 bottom-0 w-px bg-border2" />}
        {childCount > 0 ? (
          <button
            type="button"
            onClick={() => useUI.getState().toggleSessionExpanded(sessionKey)}
            disabled={filtering}
            aria-expanded={expanded}
            aria-label={fold}
            title={filtering ? "검색 중에는 일치하는 서브에이전트가 자동으로 펼쳐집니다" : fold}
            className={cn(
              "h-5 w-5 pointer-coarse:h-8 pointer-coarse:w-8 inline-flex items-center justify-center rounded text-dim hover:text-text hover:bg-panel3 cursor-pointer shrink-0 disabled:cursor-default disabled:hover:bg-transparent",
              !child && "self-start mt-0.5",
            )}
          >
            {expanded ? <ChevronDown size={12} /> : <ChevronRight size={12} />}
          </button>
        ) : (
          <span aria-hidden className="w-5 shrink-0" />
        )}
        <button
          type="button"
          onClick={(e) => open(targetFromPointer(e))}
          onAuxClick={(e) => {
            if (e.button === 1) open("other");
          }}
          className="flex items-start gap-2 flex-1 min-w-0 text-left cursor-pointer"
        >
          <ProgressDot summary={summary} className={child ? "mt-[5px]" : "mt-1.5"} />
          <span className="min-w-0 flex-1">
            <span className="flex items-center gap-1">
              {pinned && <Pin size={10} className="text-accent shrink-0" />}
              <span className={cn("truncate", child ? "text-[12px]" : "text-[12.5px]", active ? "font-semibold text-text" : "font-medium")}>{title}</span>
              {childCount > 0 && !expanded && (
                <span className="text-[12px] font-mono text-faint tabular-nums shrink-0" title={`서브에이전트 ${below}개`}>
                  +{below}
                </span>
              )}
            </span>
            {!child && <SecondLine summary={summary} provider={provider} updated={updated} />}
          </span>
        </button>

        <AsksBadge sessionKey={sessionKey} />

        <ActionMenu
          trigger={
            <button
              type="button"
              aria-label={`${title} 메뉴`}
              className="h-6 w-6 pointer-coarse:h-8 pointer-coarse:w-8 inline-flex items-center justify-center rounded text-faint hover:text-text hover:bg-panel3 pointer-fine:opacity-0 pointer-fine:group-hover/row:opacity-100 focus-visible:opacity-100 data-[state=open]:opacity-100 cursor-pointer shrink-0"
            >
              <MoreHorizontal size={13} />
            </button>
          }
          items={menu}
          header={title}
        />
      </div>
    </ContextMenuArea>
  );
});
