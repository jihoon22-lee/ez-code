// A session in the lists of the overview and of the collections. It reads its
// session and its progress by key, so a list draws again only when sessions
// come, go or change their group, and a row only when what it shows changed.
import { memo, useCallback, useMemo, type ComponentPropsWithRef, type ReactNode } from "react";
import { MoreHorizontal } from "lucide-react";
import { targetFromPointer, type OpenTarget } from "../lib/pane-layout";
import { PANE_TERMS } from "../lib/pane-terms";
import { atWork } from "../lib/progress";
import { getSessionForest } from "../lib/session-forest";
import type { ListedSession } from "../lib/session-list";
import { clickShortcutLabel } from "../lib/shortcuts";
import { sessionFacts } from "../lib/utils";
import { useAppStore } from "../store/app-store";
import { progressOf, useProgress } from "../store/progress";
import { useLacksTodoTool } from "../store/session-lists";
import { sessionMenu } from "../store/session-menu";
import { useUI } from "../store/ui-store";
import { ActionMenu, ContextMenuArea } from "../ui/action-menu";
import { useIsDesktop } from "../ui/use-is-desktop";
import { ProgressDot, ProgressLines, StateTime, useStateText } from "./SessionProgress";

export const UNTITLED = "제목 없는 세션";

/** A session's title; a sub-agent's behind that of the session that sent it. */
export function useSessionTitle(key: string): string {
  return useAppStore((s) => {
    const own = s.sessionsByKey[key]?.title || UNTITLED;
    const parent = getSessionForest(s.listed).parentOf.get(key);
    return parent ? `${s.sessionsByKey[parent]?.title || UNTITLED} › 서브에이전트 · ${own}` : own;
  });
}

/** "ez-code, OpenCode": where a session runs. */
export function usePlaceOf(): (s: ListedSession) => string {
  const projects = useAppStore((s) => s.projects);
  const providers = useAppStore((s) => s.providers);
  return useMemo(() => {
    const project = new Map(projects.map((p) => [p.id, p.name]));
    const provider = new Map(providers.map((p) => [p.id, p.name]));
    return (s) => `${project.get(s.project) ?? s.project}, ${provider.get(s.provider) ?? s.provider}`;
  }, [projects, providers]);
}

/** The menu of a session in these lists, built when it opens. */
function useMenu(key: string) {
  const isDesktop = useIsDesktop();
  return useCallback(() => sessionMenu(key, "overview", isDesktop), [key, isDesktop]);
}

/** Below the title in a session's menu: what it is at, then its Project and branch, its Provider and model. */
export function SessionFacts({ sessionKey }: { sessionKey: string }) {
  const state = useStateText(sessionKey);
  const facts = useAppStore((s) => sessionFacts(s.sessionsByKey[sessionKey], s.projects, s.providers));
  return <><span className="block text-dim">{state}</span>{facts}</>;
}

/** Why a session at work says nothing of a plan, when its Provider has no tool for one. */
function NoTodoTool({ sessionKey }: { sessionKey: string }) {
  return useLacksTodoTool(sessionKey) ? <>, 할 일 도구 꺼짐</> : null;
}

/** The box around the rows of one group. */
export function RowBox({ children }: { children: ReactNode }) {
  return <div className="rounded-lg border border-border bg-panel divide-y divide-border overflow-hidden">{children}</div>;
}

// The session's progress changes much more often than the menus around
// it. Read the title in a menu only while open, and in the trigger itself
// for its accessible name. The trigger forwards Radix's handlers and ref.
function MenuTitle({ sessionKey }: { sessionKey: string }) {
  const title = useSessionTitle(sessionKey);
  return <span title={title}>{title}</span>;
}

function MenuButton({ sessionKey, ...props }: { sessionKey: string } & ComponentPropsWithRef<"button">) {
  const title = useSessionTitle(sessionKey);
  return (
    <button
      {...props}
      type="button"
      aria-label={`${title} 메뉴`}
      className="mt-1.5 mr-1.5 h-7 w-7 pointer-coarse:mt-0.5 pointer-coarse:h-9 pointer-coarse:w-9 inline-flex items-center justify-center rounded text-faint hover:text-text hover:bg-panel3 cursor-pointer shrink-0 pointer-fine:opacity-0 pointer-fine:group-hover/row:opacity-100 focus-visible:opacity-100 data-[state=open]:opacity-100"
    >
      <MoreHorizontal size={14} />
    </button>
  );
}

function SessionBody({ sessionKey, place }: { sessionKey: string; place: string }) {
  const title = useSessionTitle(sessionKey);
  const summary = useProgress(sessionKey);
  const updated = useAppStore((s) => s.sessionsByKey[sessionKey]?.updated ?? 0);
  return (
    <>
      <ProgressDot summary={summary} className="mt-[6px]" />
      <span className="flex-1 min-w-0 flex flex-col gap-1 text-[12.5px] leading-[1.45]">
        <span className="flex items-baseline gap-3">
          <span className="flex-1 min-w-0 line-clamp-2 break-words">
            <span className="text-[13.5px] font-semibold text-text">{title}</span>{" "}
            <span className="ml-1 text-dim">
              {place}
              {atWork(summary) && !summary.plan && <NoTodoTool sessionKey={sessionKey} />}
            </span>
          </span>
          <span className="shrink-0 text-dim">
            <StateTime summary={summary} updated={updated} />
            {summary.state === "reply" && "째 기다림"}
          </span>
        </span>
        <ProgressLines summary={summary} />
      </span>
    </>
  );
}

export const SessionRow = memo(function SessionRow({
  sessionKey,
  place,
  opens,
}: {
  sessionKey: string;
  /** Its Project and Provider. */
  place: string;
  /** The conversation to open, when it is another: the agent's that asks. */
  opens?: string;
}) {
  const known = useAppStore((s) => Boolean(s.sessionsByKey[sessionKey]));
  const menu = { items: useMenu(sessionKey), header: <MenuTitle sessionKey={sessionKey} />, detail: <SessionFacts sessionKey={sessionKey} /> };
  if (!known) return null;
  const open = (target?: OpenTarget) => useUI.getState().openSession(opens ?? sessionKey, target);

  return (
    <ContextMenuArea {...menu}>
      <div
        data-progress-row={sessionKey}
        className="group/row flex items-start hover:bg-panel2/60 data-[state=open]:bg-panel2 has-[[data-state=open]]:bg-panel2 transition-colors"
      >
        <button
          type="button"
          data-open-session={sessionKey}
          onClick={(e) => open(targetFromPointer(e))}
          onAuxClick={(e) => {
            if (e.button === 1) open("other");
          }}
          title={`${clickShortcutLabel()}: ${PANE_TERMS.openBeside}`}
          className="flex-1 min-w-0 flex items-start gap-3 pl-3.5 pr-1 py-2.5 text-left cursor-pointer -outline-offset-2"
        >
          <SessionBody sessionKey={sessionKey} place={place} />
        </button>
        <ActionMenu {...menu} trigger={<MenuButton sessionKey={sessionKey} />} />
      </div>
    </ContextMenuArea>
  );
});

/**
 * A request's card with the menu of the session it belongs to. The wrapper is
 * always there: swapping it in later would mount the card again and drop an
 * answer being typed. Touch gets a visible "…" beside the card.
 */
export function RequestRow({ sessionKey, children }: { sessionKey: string; children: ReactNode }) {
  const known = useAppStore((s) => Boolean(s.sessionsByKey[sessionKey]));
  const title = useSessionTitle(sessionKey);
  const menu = { items: useMenu(sessionKey), header: title, detail: <SessionFacts sessionKey={sessionKey} /> };
  return (
    <ContextMenuArea {...menu} disabled={!known}>
      <div className="flex items-start gap-1 rounded-lg data-[state=open]:ring-1 data-[state=open]:ring-accent/55">
        <div className="flex-1 min-w-0">{children}</div>
        {known && (
          <span className="pointer-fine:hidden shrink-0 pt-1">
            <ActionMenu
              {...menu}
              trigger={
                <button type="button" aria-label={`${title} 메뉴`} className="h-9 w-9 inline-flex items-center justify-center rounded text-faint hover:text-text hover:bg-panel3 cursor-pointer">
                  <MoreHorizontal size={14} />
                </button>
              }
            />
          </span>
        )}
      </div>
    </ContextMenuArea>
  );
}

/** Sessions whose agent drew a form: it is answered in the conversation, so the row leads there. */
export function FormRows({ keys, placeOf }: { keys: string[]; placeOf: (s: ListedSession) => string }) {
  const listed = useAppStore((s) => s.listed);
  if (!keys.length) return null;
  const { byKey } = getSessionForest(listed);
  return (
    <RowBox>
      {keys.map((key) => {
        const session = byKey.get(key);
        if (!session) return null;
        const { ask } = progressOf(key);
        const opens = ask?.agent ? `${session.provider}~${ask.agent}` : undefined;
        return <SessionRow key={key} sessionKey={key} place={placeOf(session)} opens={opens} />;
      })}
    </RowBox>
  );
}
