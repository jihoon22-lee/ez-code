// The rows of the sidebar's list. A row gets the key of its session and reads
// the rest by it, so a session at work draws its own row again and nothing
// else. Each fills the height that lib/sidebar-rows.ts tells for it.
//
// With a mouse the controls of a row come up where it is pointed at or
// focused. On a touch screen its menu has a place of its own.
import { memo, useCallback, type ReactNode } from "react";
import { ChevronDown, ChevronRight, GitBranch, MoreHorizontal, Plus } from "lucide-react";
import { targetFromPointer, type OpenTarget } from "../lib/pane-layout";
import { GROUP_LABEL, lineOf, type ProgressGroup } from "../lib/progress";
import type { Project } from "../lib/types";
import { cn, sessionFacts } from "../lib/utils";
import { useAppStore } from "../store/app-store";
import { useProgress, useProgressStore } from "../store/progress";
import { sessionMenu } from "../store/session-menu";
import { useUI } from "../store/ui-store";
import { ActionMenu, ContextMenuArea, type MenuNode } from "../ui/action-menu";
import { CountBadge } from "../ui/primitives";
import { AsksBadge, GROUP_DOT, StateDot, StateTime, Target } from "./SessionProgress";
import { SessionFacts, UNTITLED } from "./SessionRow";

/** Deeper sub-agent levels stop indenting after this many steps. */
const MAX_INDENT_DEPTH = 3;
/** One step puts a sub-agent's guide line under the dot of the session that sent it. */
const INDENT_STEP = 16;

const CONTROL = "inline-flex items-center justify-center rounded text-dim hover:text-text hover:bg-panel3 cursor-pointer shrink-0";
/** Not there for the eye until it is of use; the keyboard finds it all the same. */
const ON_HOVER = "opacity-0 focus-visible:opacity-100 data-[state=open]:opacity-100";
const CONTROL_SIZE = (touch: boolean) => (touch ? "h-full w-[44px]" : "h-24px w-24px");

/** The name of the group above the Projects. */
export function PinnedHeading() {
  return <div className="h-full flex items-end pl-[9px] pb-[4px] text-12 font-semibold text-text">고정</div>;
}

export function EmptyRow({ children }: { children: ReactNode }) {
  return <div className="h-full flex items-center pl-[26px] text-12 text-faint">{children}</div>;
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
    <span className="flex items-center gap-2 mr-[4px] shrink-0">
      <CountBadge count={reply} tone="input" title={`${GROUP_LABEL.reply} ${reply}`} />
      {rest.map(
        ([group, count]) =>
          count > 0 && (
            <span key={group} role="img" aria-label={`${GROUP_LABEL[group]} ${count}`} title={`${GROUP_LABEL[group]} ${count}`} className="inline-flex items-center gap-1 text-12 text-dim tabular-nums">
              <span className={cn("h-2 w-2 rounded-full", GROUP_DOT[group])} />
              {count}
            </span>
          ),
      )}
    </span>
  );
}

export const ProjectRow = memo(function ProjectRow({
  project,
  count,
  roots,
  folded,
  searching,
  touch,
  menu,
}: {
  project: Project;
  count: number;
  /** Keys of its sessions, one per line; only for a folded Project. */
  roots: string;
  folded: boolean;
  /** A search shows what it found in every Project. */
  searching: boolean;
  touch: boolean;
  menu: (project: Project) => MenuNode[];
}) {
  const { toggleProjectCollapsed, openDraftSession } = useUI.getState();
  const items = useCallback(() => menu(project), [menu, project]);
  const Chevron = folded ? ChevronRight : ChevronDown;
  return (
    // Above the box is the room that parts one Project from the next.
    <div className={cn("h-full", touch ? "pt-[4px]" : "pt-[6px]")}>
      <ContextMenuArea items={items} header={project.name}>
        <div className="group/project h-full flex items-center rounded-md hover:bg-panel2/70 data-[state=open]:bg-panel2 has-[[data-state=open]]:bg-panel2">
          <button
            type="button"
            onClick={() => toggleProjectCollapsed(project.id)}
            disabled={searching}
            aria-expanded={!folded}
            title={searching ? `${project.name}\n찾는 동안에는 모두 펼쳐 보입니다` : project.name}
            className="group/fold flex-1 min-w-0 h-full flex items-center gap-1 pl-[9px] rounded-md text-left cursor-pointer disabled:cursor-default"
          >
            <span className="truncate text-13 font-semibold text-text">{project.name}</span>
            {!searching && (
              <Chevron
                size={13}
                aria-hidden
                className={cn("shrink-0 text-dim", !folded && (touch ? "hidden" : "opacity-0 group-hover/project:opacity-100 group-focus-visible/fold:opacity-100"))}
              />
            )}
            {folded && count > 0 && <span className="shrink-0 text-12 text-dim tabular-nums">{count}</span>}
          </button>
          {roots && <FoldedState roots={roots} />}
          {!touch && (
            <button
              type="button"
              onClick={() => openDraftSession(project.id)}
              title={`${project.name}에 새 세션`}
              aria-label={`${project.name} 새 세션`}
              className={cn(CONTROL, CONTROL_SIZE(touch), ON_HOVER, "group-hover/project:opacity-100")}
            >
              <Plus size={14} />
            </button>
          )}
          <ActionMenu
            items={items}
            header={project.name}
            trigger={
              <button type="button" aria-label={`${project.name} 메뉴`} className={cn(CONTROL, CONTROL_SIZE(touch), !touch && [ON_HOVER, "group-hover/project:opacity-100 mr-[5px]"].join(" "))}>
                <MoreHorizontal size={14} />
              </button>
            }
          />
        </div>
      </ContextMenuArea>
    </div>
  );
});

/** Below the title: the step of the plan or what is done now, what it asks, or why it stopped. */
function SecondLine({ sessionKey }: { sessionKey: string }) {
  const line = lineOf(useProgress(sessionKey));
  // Its place stays while the list is used, although there may be nothing to say by now.
  if (!line) return <span aria-hidden className="block h-[17px]" />;
  return (
    <span data-progress-line className="flex items-baseline gap-1.5 h-[17px] text-12 leading-[17px] text-dim">
      {line.count && <span className="shrink-0 tabular-nums text-text">{line.count}</span>}
      <span className={line.target ? "shrink-0" : "truncate"}>{line.text}</span>
      <Target doing={line} />
    </span>
  );
}

function RowTime({ sessionKey, className }: { sessionKey: string; className?: string }) {
  const updated = useAppStore((s) => s.sessionsByKey[sessionKey]?.updated ?? 0);
  return (
    <span className={cn("shrink-0 min-w-[20px] text-right text-12 text-dim", className)}>
      <StateTime summary={useProgress(sessionKey)} updated={updated} short />
    </span>
  );
}

export const SessionItemRow = memo(function SessionItemRow({
  sessionKey,
  lines,
  branch,
  depth,
  childCount,
  below,
  unfolded,
  active,
  visibleElsewhere,
  flash,
  searching,
  touch,
  splitAvailable,
}: {
  sessionKey: string;
  lines: 1 | 2;
  /** Where it works, when that is not the Project's own folder. */
  branch: string;
  depth: number;
  /** Sub-agents directly under it. */
  childCount: number;
  /** All sub-agents below it. */
  below: number;
  unfolded: boolean;
  active: boolean;
  visibleElsewhere: boolean;
  /** Just revealed by "사이드바에서 보기". */
  flash: boolean;
  searching: boolean;
  touch: boolean;
  splitAvailable: boolean;
}) {
  const agent = depth > 0;
  const title = useAppStore((s) => s.sessionsByKey[sessionKey]?.title) || (agent ? "서브에이전트" : UNTITLED);
  const facts = useAppStore((s) => sessionFacts(s.sessionsByKey[sessionKey], s.projects, s.providers));
  const items = useCallback(() => sessionMenu(sessionKey, "list", splitAvailable), [sessionKey, splitAvailable]);
  const menu = { items, header: title, detail: <SessionFacts sessionKey={sessionKey} /> };
  const open = (target?: OpenTarget) => useUI.getState().openSession(sessionKey, target);
  const fold = `서브에이전트 ${childCount}개 ${unfolded ? "접기" : "펼치기"}`;
  const Chevron = unfolded ? ChevronDown : ChevronRight;
  const indent = Math.min(depth, MAX_INDENT_DEPTH) * INDENT_STEP;

  return (
    <ContextMenuArea {...menu}>
      <div
        data-sidebar-session={sessionKey}
        style={indent ? { marginLeft: indent } : undefined}
        className={cn(
          "group/row relative h-full flex items-center rounded-md transition-colors",
          active ? "bg-accent/14 ez-open-row" : visibleElsewhere ? "bg-panel2/70" : "hover:bg-panel2/80 data-[state=open]:bg-panel2 has-[[data-state=open]]:bg-panel2",
          flash && "ring-2 ring-accent",
        )}
      >
        {agent && <span aria-hidden className="absolute -left-[3px] inset-y-0 w-px bg-border2" />}
        {childCount > 0 && (
          // In the margin, left of the dot. A finger gets the dot's place too.
          <button
            type="button"
            onClick={() => useUI.getState().toggleSessionExpanded(sessionKey)}
            disabled={searching}
            aria-expanded={unfolded}
            aria-label={fold}
            title={searching ? "찾는 동안에는 맞는 서브에이전트를 펼쳐 보입니다" : fold}
            className={cn(
              "absolute z-10 -left-[8px] inset-y-0 flex items-center pl-[5px] rounded text-dim hover:text-text cursor-pointer disabled:cursor-default",
              touch ? "w-[44px]" : "w-[17px]",
            )}
          >
            <Chevron size={12} aria-hidden />
          </button>
        )}
        <button
          type="button"
          data-open-session={sessionKey}
          aria-current={active || undefined}
          title={facts ? `${title}\n${facts}` : title}
          onClick={(e) => open(targetFromPointer(e))}
          onAuxClick={(e) => {
            if (e.button === 1) open("other");
          }}
          className={cn("flex-1 min-w-0 h-full flex items-center gap-[9px] pl-[9px] rounded-md text-left cursor-pointer", !touch && "pr-[9px]")}
        >
          <StateDot sessionKey={sessionKey} />
          <span className="flex-1 min-w-0">
            <span className="flex items-center gap-1.5 leading-[18px] text-text">
              <span className={cn("truncate", agent ? "text-12" : "text-13")}>{title}</span>
              {childCount > 0 && !unfolded && (
                <span className="shrink-0 text-12 text-dim tabular-nums" title={`서브에이전트 ${below}개`}>
                  +{below}
                </span>
              )}
            </span>
            {lines === 2 && <SecondLine sessionKey={sessionKey} />}
          </span>
          {/* One request is told by the line below the title. A sub-agent has none. */}
          <AsksBadge sessionKey={sessionKey} from={agent ? 1 : 2} />
          {branch && (
            <span role="img" aria-label={`브랜치 ${branch}`} title={`브랜치 ${branch}`} className="shrink-0 text-dim">
              <GitBranch size={12} />
            </span>
          )}
          {agent ? (
            !touch && <span aria-hidden className="shrink-0 w-[20px]" />
          ) : (
            <RowTime
              sessionKey={sessionKey}
              className={cn(!touch && "group-hover/row:invisible group-has-[[data-row-menu]:focus-visible]/row:invisible group-has-[[data-state=open]]/row:invisible group-data-[state=open]/row:invisible")}
            />
          )}
        </button>
        <ActionMenu
          {...menu}
          trigger={
            <button
              type="button"
              data-row-menu
              aria-label={`${title} 메뉴`}
              className={cn(CONTROL, CONTROL_SIZE(touch), !touch && ["absolute right-[5px] inset-y-0 my-auto", ON_HOVER, "group-hover/row:opacity-100 group-data-[state=open]/row:opacity-100"].join(" "))}
            >
              <MoreHorizontal size={14} />
            </button>
          }
        />
      </div>
    </ContextMenuArea>
  );
});
