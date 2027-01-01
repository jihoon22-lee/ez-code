// Sessions that are being started from a new-session screen. Making a Worktree
// takes a while, so a start goes on without its screen: whoever comes back to
// it finds what is going on, or why it did not come about.
import { create } from "zustand";
import { api, ApiError } from "../lib/api";
import { holdPrompt } from "../lib/held-prompt";
import { newSessionDraftKey, withoutSent, writeDraft } from "../lib/new-session-draft";
import { isRefusal } from "../lib/refusal";
import { rememberChoice } from "../lib/session-choice";
import { newRequestID } from "../request-id";
import { useAppStore } from "./app-store";
import { readMemory, writeMemory } from "./composer-memory";
import { launchDraft, type DraftLaunch, type DraftLaunchDeps } from "./draft-launch";
import { followHeldRequest, retainInactiveFirstPrompt } from "./held-requests";
import { replacing } from "./navigation";
import { beginPrompt, submitPrompt, wasResolved } from "./pending-prompts";
import { toast } from "./toast-store";
import { restoreInactiveDraft } from "./ui/drafts";
import { useUI } from "./ui-store";
import { refusalText } from "./work-actions";

/** What the user starts. */
export type Start = Omit<DraftLaunch, "requestId">;

export interface Launch {
  busy: boolean;
  /** What is being started, or could not be. */
  start?: Start;
  /** Why it could not be; `worktrees` when the list of Worktrees may help. */
  problem?: { text: string; worktrees: boolean };
}

const NONE: Launch = { busy: false };
const useLaunches = create<Record<string, Launch>>(() => ({}));

/** The launch from the new-session screen that has a draft. */
export const useLaunch = (draftKey: string): Launch => useLaunches((s) => s[draftKey] ?? NONE);
export const launchOf = (draftKey: string): Launch => useLaunches.getState()[draftKey] ?? NONE;

/** Requests whose outcome is not known, by draft: the same start again goes on with them. */
const open = new Map<string, { body: string; id: string }>();

/** As on a page that was just loaded. For tests. */
export function forgetLaunches() {
  open.clear();
  useLaunches.setState({}, true);
}

/**
 * Starts a session from the screen that was opened for a Project ("" for
 * none), and opens it if the user is still there. What comes of it is shown:
 * nothing is thrown.
 */
export async function startSession(opened: string, start: Start): Promise<void> {
  const draftKey = newSessionDraftKey(opened);
  if (launchOf(draftKey).busy) return;
  const put = (launch: Launch) => useLaunches.setState({ [draftKey]: launch });
  const here = () => {
    const ui = useUI.getState();
    return ui.mainView === "draft" && ui.draftProjectId === opened;
  };
  // A Provider that started again meanwhile does not make it another request.
  const body = JSON.stringify({ ...start, provider: { ...start.provider, epoch: "" } });
  const last = open.get(draftKey);
  const requestId = last?.body === body ? last.id : newRequestID();
  open.set(draftKey, { body, id: requestId });
  put({ busy: true, start });
  try {
    await launchDraft(launchDeps(draftKey, start, here), { ...start, requestId });
    open.delete(draftKey);
    rememberChoice(start.project, { provider: start.provider.id, workspace: start.workspace, model: start.model, agent: start.agent, variant: start.variant });
    put(NONE);
  } catch (err) {
    if (err instanceof ApiError && err.status >= 400 && err.status < 500) open.delete(draftKey);
    const text = refusalText(err, "응답을 받지 못했습니다. 그대로 다시 시작하면 하던 일을 이어받고, 세션을 두 번 만들지 않습니다.");
    put({ busy: false, start, problem: { text, worktrees: isRefusal(err) && Boolean(start.worktree) } });
    if (!here()) {
      // The screen knows by the folder that it is opened for this start.
      toast("세션을 시작하지 못했습니다", "error", text, { label: "새 세션 화면 열기", run: () => useUI.getState().openDraftSession(opened, start.workspace) });
    }
  }
}

function launchDeps(draftKey: string, start: Start, here: () => boolean): DraftLaunchDeps {
  const scope = start.provider.storageScope ?? "";
  return {
    request: api,
    session: (key) => useAppStore.getState().sessionsByKey[key],
    generation: () => useAppStore.getState().generation,
    refreshState: () => useAppStore.getState().refreshState(),
    upsertSession: (row) => useAppStore.getState().upsertSession(row),
    beginPrompt,
    submitPrompt,
    openSession: (key) => {
      const show = () => useUI.getState().openSession(key);
      // Whoever looks at something else by now is told, not taken away from it.
      if (here()) replacing(show);
      else toast("새 세션을 만들었습니다", "success", useAppStore.getState().sessionsByKey[key]?.title, { label: "세션 열기", run: show });
    },
    holdPrompt: (key, held, pendingKey) => {
      if (restoreInactiveDraft(key, scope, held)) {
        if (pendingKey) retainInactiveFirstPrompt(key, scope, pendingKey, held);
        return;
      }
      holdPrompt(
        {
          draft: (k) => useUI.getState().drafts[k] ?? "",
          setDraft: (k, t) => writeDraft(useUI, k, t),
          memory: (k) => readMemory(k),
          remember: (k, restored) => writeMemory(k, { restored }),
        },
        key,
        held,
        pendingKey,
      );
      // Linked to its failed bubble: the request ID is stored with the
      // draft, so a reload cannot send the prompt a second time.
      const restored = readMemory(key).restored;
      if (pendingKey && restored?.key === pendingKey) {
        followHeldRequest(key, pendingKey, restored.draft, useUI.getState().drafts[key] ?? "");
      }
    },
    delivered: (key, pending) => wasResolved(key, pending, scope),
    releaseDraft: () => writeDraft(useUI, draftKey, withoutSent(useUI.getState().drafts[draftKey] ?? "", start.prompt)),
    notify: toast,
  };
}
