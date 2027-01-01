// The tabs on a phone, which has no strip of them. The one on screen is the
// name in the line above its conversation; the others are behind the button
// beside it.
import { useEffect, useRef } from "react";
import { ChevronDown } from "lucide-react";
import { useShallow } from "zustand/react/shallow";
import { closeMoreTabs } from "../lib/menus/session-menus";
import { paneOf } from "../lib/pane-layout";
import { asksOf, IDLE } from "../lib/progress";
import { useAppStore } from "../store/app-store";
import { useProgressStore } from "../store/progress";
import { handingOver, paneTabs, tabState, takesOver } from "../store/session-tabs";
import { useUI } from "../store/ui-store";
import { ActionMenu, ContextMenuArea, type MenuSource } from "../ui/action-menu";
import { StateDot, TabDot } from "./SessionProgress";
import { SessionFacts, UNTITLED } from "./SessionRow";

/** The line itself, as high as a finger needs. */
export const PHONE_LINE = "h-[44px] flex items-center shrink-0 border-b border-border";

/** The tab on screen. Pressed, it shows the session in the list; held, it opens the menu of the line. */
export function PhoneTab({ sessionKey, items, onOpenChange }: { sessionKey: string; items: MenuSource; onOpenChange?: (open: boolean) => void }) {
  const title = useAppStore((s) => s.sessionsByKey[sessionKey]?.title) || UNTITLED;
  return (
    <ContextMenuArea items={items} header={title} detail={<SessionFacts sessionKey={sessionKey} />} onOpenChange={onOpenChange}>
      <div data-tab-key={sessionKey} className="flex-1 min-w-0 h-full flex rounded data-[state=open]:bg-panel2">
        <button
          type="button"
          data-open-session={sessionKey}
          title={`${title}\n누르면 목록에서 이 세션을 보여 줍니다`}
          onClick={() => useUI.getState().revealInSidebar(sessionKey)}
          className="flex-1 min-w-0 flex items-center gap-2 pl-3.5 pr-2 text-left text-text cursor-pointer -outline-offset-2"
        >
          <TabDot sessionKey={sessionKey} />
          <span className="truncate text-14 font-semibold">{title}</span>
        </button>
      </div>
    </ContextMenuArea>
  );
}

/** How many tabs are open, and the way to the others. Nothing while there is no other. */
export function PhoneTabs({ activeKey }: { activeKey: string }) {
  const button = useRef<HTMLButtonElement>(null);
  const layout = useUI((s) => s.layout);
  const tabs = useAppStore(useShallow((s) => paneTabs(layout, "left", false).map((t) => t.key).filter((key) => s.sessionsByKey[key])));
  useEffect(() => {
    if (takesOver("tabs", activeKey)) button.current?.focus({ preventScroll: true });
  }, [activeKey]);
  if (!tabs.some((key) => key !== activeKey)) return null;
  const name = `열린 탭 ${tabs.length}개`;
  return (
    <ActionMenu
      header={name}
      items={() => tabList(tabs, activeKey)}
      trigger={
        <button
          ref={button}
          type="button"
          data-phone-tabs
          aria-label={name}
          className="h-[44px] min-w-[44px] px-2 inline-flex items-center justify-center gap-1 rounded-md text-13 text-dim hover:text-text data-[state=open]:text-text data-[state=open]:bg-panel2 whitespace-nowrap tabular-nums shrink-0 cursor-pointer"
        >
          탭 {tabs.length}
          <ChevronDown size={12} aria-hidden />
        </button>
      }
    />
  );
}

/** Read while the menu is open. */
const tabList = (tabs: string[], activeKey: string) => {
  const { sessionsByKey, projects } = useAppStore.getState();
  const { summaries } = useProgressStore.getState();
  const closing = tabState(activeKey, false);
  return [
    ...tabs.map((key) => {
      const session = sessionsByKey[key];
      const asks = asksOf(summaries[key] ?? IDLE);
      return {
        id: `tab-${key}`,
        label: session.title || UNTITLED,
        icon: <StateDot sessionKey={key} />,
        detail: [projects.find((p) => p.id === session.project)?.name, asks > 0 && `응답 필요 ${asks}건`].filter(Boolean).join(" · "),
        current: key === activeKey,
        onSelect: handingOver("tabs", () => {
          const { layout, activateTab } = useUI.getState();
          const pane = paneOf(layout, key);
          if (pane) activateTab(pane, key);
        }),
      };
    }),
    "separator" as const,
    ...(closing ? closeMoreTabs(closing.place, closing.actions) : []),
  ];
};

/** The line of a tab whose session is not there, or not yet: it has the way to the others. */
export function MissingPhoneTab({ activeKey }: { activeKey: string }) {
  const layout = useUI((s) => s.layout);
  const others = useAppStore((s) => paneTabs(layout, "left", false).some((t) => t.key !== activeKey && s.sessionsByKey[t.key]));
  if (!others) return null;
  return (
    <div data-session-title className={`${PHONE_LINE} justify-end pr-[6px]`}>
      <PhoneTabs activeKey={activeKey} />
    </div>
  );
}
