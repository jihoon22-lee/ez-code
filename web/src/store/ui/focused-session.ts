import { focusedView } from "../../lib/pane-layout";
import type { UIState } from "./state";

/** The session shown in the focused pane (a sub-agent when one is selected). */
export function getFocusedSessionKey(s: Pick<UIState, "mainView" | "layout">): string {
  if (s.mainView !== "session") return "";
  return focusedView(s.layout);
}
