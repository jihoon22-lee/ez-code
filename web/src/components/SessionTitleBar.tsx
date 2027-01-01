// The line below the tabs: where the session works, the task it was given, what
// has changed there and its menu. On top of that menu stands what it does with the conversation
// below; the rest is the menu the session has everywhere.
import { Fragment, memo, useMemo, useRef, useState, type FormEvent, type RefObject } from "react";
import { Check, MoreHorizontal, PanelRight } from "lucide-react";
import { buildSessionMenu, titleEntries, type TitleActions } from "../lib/menus/session-menus";
import { planLeft } from "../lib/progress";
import { protocolOf } from "../lib/provider-protocols";
import { isImeEnter } from "../lib/shortcuts";
import type { Session } from "../lib/types";
import { cn, sessionPlace } from "../lib/utils";
import { useAppStore } from "../store/app-store";
import { progressOf } from "../store/progress";
import { renameSession } from "../store/session-actions";
import { sessionMenuActions, sessionMenuState } from "../store/session-menu";
import { useUI } from "../store/ui-store";
import { ActionMenu, afterMenu } from "../ui/action-menu";
import { Button } from "../ui/primitives";
import { useIsDesktop } from "../ui/use-is-desktop";
import { ChangeChip } from "./flow/ChangeChip";
import { useSessionGrants } from "./ProjectBoundary";
import { SessionFacts, UNTITLED } from "./SessionRow";
import { SessionTaskChip } from "./work/SessionTaskChip";

/** Key handling of the session title input; Enter submits the form natively. */
export function titleKeyDown(
  e: { key: string; isComposing?: boolean; keyCode?: number; nativeEvent?: { isComposing?: boolean }; preventDefault: () => void },
  stop: () => void,
) {
  // Committing an IME syllable must not submit the form with half a title.
  if (e.key === "Enter" && isImeEnter(e)) e.preventDefault();
  else if (e.key === "Escape") stop();
}

const ICON_BUTTON =
  "touch-hit h-24px w-24px max-md:h-32px max-md:w-32px pointer-coarse:h-32px pointer-coarse:w-32px inline-flex items-center justify-center rounded-md text-dim hover:text-text hover:bg-panel2 data-[state=open]:text-text data-[state=open]:bg-panel2 cursor-pointer shrink-0";

export const SessionTitleBar = memo(function SessionTitleBar({
  session,
  planOpen,
  left,
  selecting,
  conversation,
  menuButton,
}: {
  session: Session;
  /** The plan is shown above the composer. */
  planOpen: boolean;
  /** What is still open on the user's own list. */
  left: number;
  selecting: boolean;
  /** What the menu does with the conversation below. It stays the same object. */
  conversation: Omit<TitleActions, "grants">;
  /** The menu's button, which has the focus when something it started has ended. */
  menuButton: RefObject<HTMLButtonElement | null>;
}) {
  const renaming = useUI((s) => s.renamingKey === session.key);
  const isDesktop = useIsDesktop();
  const tree = useAppStore((s) => Boolean(protocolOf(s.providers.find((p) => p.id === session.provider)?.protocol).keepsTree));
  const grants = useSessionGrants(session.key);

  const items = () => {
    const state = sessionMenuState(session.key, "tab", isDesktop);
    if (!state) return [];
    return buildSessionMenu(
      state,
      // The name is changed in this line, not in a dialog.
      { ...sessionMenuActions(session.key, "tab"), rename: afterMenu(() => useUI.getState().startRename(session.key)) },
      titleEntries({ planOpen, left: left + planLeft(progressOf(session.key)), selecting, tree, grants: grants.count }, { ...conversation, grants: grants.show }),
    );
  };

  return (
    <div data-session-title className="h-[38px] max-md:h-[44px] pointer-coarse:h-[44px] pl-4 pr-2 flex items-center gap-2 max-md:gap-[12px] pointer-coarse:gap-[12px] shrink-0">
      {renaming ? (
        <TitleForm key={session.key} session={session} leave={() => menuButton.current?.focus()} />
      ) : (
        <>
          <Place session={session} />
          <span className="flex-1" />
          <SessionTaskChip sessionKey={session.key} />
          <ChangeChip session={session} />
        </>
      )}
      <ActionMenu
        items={items}
        header={session.title || UNTITLED}
        detail={<SessionFacts sessionKey={session.key} />}
        trigger={
          <button ref={menuButton} type="button" data-session-menu aria-label="세션 메뉴" title="세션 메뉴" className={ICON_BUTTON}>
            <MoreHorizontal size={15} />
          </button>
        }
      />
      <button type="button" aria-label="도구 열기" title="도구 열기" onClick={() => useUI.getState().setMobileToolsOpen(true)} className={cn(ICON_BUTTON, "md:hidden")}>
        <PanelRight size={15} />
      </button>
      {grants.dialog}
    </div>
  );
});

/** Where the session works. Pointed at, it tells the folder and the Provider; pressed, it shows the session in the list. */
function Place({ session }: { session: Session }) {
  const projects = useAppStore((s) => s.projects);
  const provider = useAppStore((s) => s.providers.find((p) => p.id === session.provider)?.name ?? session.provider);
  const parts = useMemo(() => sessionPlace(session, projects), [session, projects]);
  const folder = projects.find((p) => p.id === session.project)?.workspaces.find((w) => w.id === session.workspace)?.directory;
  return (
    <button
      type="button"
      onClick={() => useUI.getState().revealInSidebar(session.key)}
      title={[folder, provider, "누르면 목록에서 이 세션을 보여 줍니다"].filter(Boolean).join("\n")}
      className="touch-hit min-w-0 flex text-12 text-dim hover:text-text rounded cursor-pointer"
    >
      {/* A long Project leaves room for the branch, and the other way round. */}
      {parts.map((part, i) => (
        <Fragment key={i}>
          {i > 0 && <span className="shrink-0 whitespace-pre"> / </span>}
          <span className="truncate">{part}</span>
        </Fragment>
      ))}
    </button>
  );
}

/** The session's name, changed where the line stands. */
function TitleForm({ session, leave }: { session: Session; leave: () => void }) {
  const [title, setTitle] = useState(session.title);
  const form = useRef<HTMLFormElement>(null);
  const { stopRename } = useUI.getState();
  const done = () => {
    // Saving takes a moment. Whoever left the field meanwhile ended this already, and has the focus elsewhere.
    if (!form.current) return;
    stopRename();
    leave();
  };
  async function save(e: FormEvent) {
    e.preventDefault();
    if (await renameSession(session, title)) done();
  }
  return (
    <form ref={form} onSubmit={(e) => void save(e)} className="flex items-center gap-1 min-w-0 flex-1">
      <input
        value={title}
        onChange={(e) => setTitle(e.target.value)}
        onKeyDown={(e) => titleKeyDown(e, done)}
        onBlur={(e) => {
          if (!e.currentTarget.form?.contains(e.relatedTarget as Node)) stopRename();
        }}
        autoFocus
        onFocus={(e) => e.currentTarget.select()}
        aria-label="세션 이름"
        className="h-24px max-md:h-32px pointer-coarse:h-32px px-2 rounded-md bg-bg border border-accent text-13 text-text outline-none w-full max-w-[420px] min-w-0"
      />
      <Button type="submit" size="24" className="touch-hit" onMouseDown={(e) => e.preventDefault()} aria-label="제목 저장">
        <Check size={13} />
      </Button>
    </form>
  );
}
