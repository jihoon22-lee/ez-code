// The tabs of the open sessions, and what the menus do with one. A menu reads
// them when it opens: neither the strip nor the line above a conversation is
// drawn again because of something only a menu tells.
import { focusedTab, getPane, paneOf, type PaneId, type PaneLayout } from "../lib/pane-layout";
import type { TabActions, TabPlace } from "../lib/menus/session-menus";
import { useAppStore } from "./app-store";
import { canSplitFocused, useUI } from "./ui-store";

/** The tabs a pane lists. A phone shows one pane, which lists those of both. */
export function paneTabs(layout: PaneLayout, pane: PaneId, desktop: boolean): { key: string; pane: PaneId }[] {
  const panes: PaneId[] = !desktop && layout.right ? ["left", "right"] : [pane];
  return panes.flatMap((p) => (getPane(layout, p)?.tabs ?? []).map((key) => ({ key, pane: p })));
}

/** Where the tab of a session stands, and what can be done with it; nothing for a session without a tab of its own. */
export function tabState(key: string, desktop: boolean): { place: TabPlace; actions: TabActions } | undefined {
  const ui = useUI.getState();
  const { layout } = ui;
  const pane = paneOf(layout, key);
  if (!pane) return undefined;
  const { sessionsByKey } = useAppStore.getState();
  const split = desktop && Boolean(layout.right);
  return {
    place: {
      key,
      tabKeys: paneTabs(layout, pane, desktop).map((t) => t.key).filter((k) => sessionsByKey[k]),
      split,
      splitAvailable: desktop,
      canSplitCandidate: desktop && !split && canSplitFocused(layout),
    },
    actions: {
      close: handingOver("menu", () => ui.closeTab(key)),
      closeOthers: handingOver("menu", () => {
        // The one that stays has to be the one on screen: of a pane that is folded in, only that is sure to be kept.
        if (!desktop && layout.right) {
          ui.activateTab(pane, key);
          ui.closePane(pane === "left" ? "right" : "left");
        }
        ui.closeOtherTabs(desktop ? pane : "left", key);
      }),
      closeRight: handingOver("menu", () => ui.closeTabsToRight(key)),
      closeAll: handingOver("menu", () => ui.closeAllTabs(desktop ? pane : undefined)),
      moveToOtherPane: handingOver("menu", () => ui.moveTabToOtherPane(key)),
      splitBeside: handingOver("menu", ui.splitPane),
      closePane: handingOver("menu", () => ui.closePane(pane)),
    },
  };
}

/** The buttons of the line above a conversation whose menus do something with tabs. */
type TabButton = "menu" | "tabs";

/** How long the next line may take to be drawn. */
const NEXT_LINE = 500;
let expected: { button: TabButton; until: number } | undefined;

/**
 * For an entry after which another conversation may be shown. The line above
 * the one before goes then, and with it the button the focus would come back
 * to: `button` of the line that is there next takes it over (takesOver).
 */
export function handingOver(button: TabButton, run: () => void): () => void {
  return () => {
    expected = { button, until: performance.now() + NEXT_LINE };
    run();
  };
}

/** Whether the focus is now for `button` of the line above the tab `root`. Asked by every line when it is drawn and when the tabs change. */
export function takesOver(button: TabButton, root: string): boolean {
  if (expected?.button !== button || performance.now() > expected.until || focusedTab(useUI.getState().layout) !== root) return false;
  expected = undefined;
  return true;
}
