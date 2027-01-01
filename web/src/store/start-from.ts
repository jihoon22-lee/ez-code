// Ways to the new-session screen. Nothing starts yet: the user reads the text
// that is there, adds to it, and chooses who answers and where.
import { mergeDraft } from "../lib/draft-merge";
import { newSessionDraftKey, writeDraft } from "../lib/new-session-draft";
import { useAppStore } from "./app-store";
import { getFocusedSessionKey, useUI } from "./ui-store";

/**
 * What a ‘새 세션’ opens that names no Project: the text that was not sent yet,
 * or else a new one for the Project of the session on screen.
 */
export function startHere() {
  const ui = useUI.getState();
  const { projects, sessionsByKey } = useAppStore.getState();
  if (ui.mainView === "draft" || ui.drafts[newSessionDraftKey(ui.draftProjectId)]?.trim()) return ui.openDraftSession();
  ui.openDraftSession(sessionsByKey[getFocusedSessionKey(ui)]?.project ?? (ui.draftProjectId || projects[0]?.id));
}

/** Opens it with an issue, a pull request or a note in its field, after what was typed there before. */
export function startFrom(project: string, workspace: string, text: string) {
  const ui = useUI.getState();
  const key = newSessionDraftKey(project);
  const typed = (ui.drafts[key] ?? "").trimEnd();
  const all = mergeDraft(typed && `${typed}\n\n`, text).trimEnd();
  writeDraft(useUI, key, all);
  ui.openDraftSession(project, workspace, all.lastIndexOf(text.trim()));
}
