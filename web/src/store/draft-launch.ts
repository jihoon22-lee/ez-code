import { ApiError, assertSessionStore, type api } from "../lib/api";
import { textUsage } from "../lib/prompt-limits";
import type { Session } from "../lib/types";
import type { beginPrompt, submitPrompt } from "./pending-prompts";

/** What the new-session screen asks for: a session, and usually a first prompt for it. */
export interface DraftLaunch {
  /** Asked again under the same ID, the Daemon goes on with what the first try made. */
  requestId: string;
  project: string;
  workspace: string;
  /** Makes a Worktree of the Workspace for the session. Without a name its branch gets the usual one. */
  worktree?: { branch?: string };
  provider: { id: string; epoch: string; storageScope?: string };
  model: string;
  agent: string;
  /** "" keeps the model's default. */
  variant: string;
  /** ID of the role preset whose instructions the session gets; "" for none. */
  preset?: string;
  /** Trimmed; "" opens the session without sending. */
  prompt: string;
}

export interface DraftLaunchDeps {
  request: typeof api;
  /** The session row the store holds now. */
  session: (key: string) => Session | undefined;
  generation: () => string;
  refreshState: () => Promise<void>;
  upsertSession: (row: Session) => void;
  beginPrompt: typeof beginPrompt;
  submitPrompt: (key: string, target: Parameters<typeof submitPrompt>[1]) => Promise<unknown>;
  openSession: (key: string) => void;
  /**
   * Leaves a prompt that was not sent in the session's composer; with the
   * key of its failed bubble when there is one (see lib/held-prompt.ts).
   */
  holdPrompt: (sessionKey: string, text: string, pendingKey?: string) => void;
  /** True when the bubble was replaced by its message in the conversation. */
  delivered: (sessionKey: string, pendingKey: string) => boolean;
  /**
   * Clears the prompt from the text kept on the new-session screen. Called
   * only once the session holds it: sent, or put into its composer.
   */
  releaseDraft: () => void;
  notify: (title: string, kind: "info" | "success" | "error", detail?: string) => void;
}

function reason(err: unknown): string {
  return err instanceof ApiError ? err.message : "";
}

/** Checking out a Worktree and opening a session in it has 2 minutes on the Daemon. */
const WORKTREE_LIMIT_MS = 150_000;

/** What the Daemon answers. */
interface Created {
  key: string;
  /** Where the session works: in the new Worktree, if it was to get one. */
  workspace?: string;
  /** The Daemon has the first prompt and sends it once the Workspace is prepared. */
  queued?: boolean;
  readOnlyReview?: boolean;
}

/**
 * The session's row after the create call answered. The row itself comes from
 * the Daemon, over the stream or a state read. The page writes one only when
 * neither has it yet, and then only what the Daemon accepted in the request.
 * A run is the Daemon's to report, so the row is idle.
 */
async function createdRow(deps: DraftLaunchDeps, { key, workspace, readOnlyReview }: Created, draft: DraftLaunch): Promise<Session> {
  const scope = draft.provider.storageScope ?? "";
  assertSessionStore(key, scope);
  let row = deps.session(key);
  if (row) return row;
  await deps.refreshState().catch(() => undefined);
  assertSessionStore(key, scope);
  row = deps.session(key);
  if (row) return row;
  row = {
    readOnlyReview,
    storageScope: scope,
    key,
    native: key.slice(key.indexOf("~") + 1),
    provider: draft.provider.id,
    project: draft.project,
    workspace: workspace ?? draft.workspace,
    title: draft.prompt ? draft.prompt.slice(0, 60) : "새 세션",
    status: "idle",
    model: draft.model,
    agent: draft.agent,
    ...(draft.variant ? { variant: draft.variant } : {}),
    updated: Date.now(),
    attention: { known: true, permissions: 0, questions: 0 },
  };
  deps.upsertSession(row);
  return row;
}

/**
 * Creates the session of a draft and opens it. Resolves with its key; throws
 * when the session could not be created, with everything that was chosen for
 * it. A first prompt that failed afterwards is reported here, because the
 * session exists and is opened either way: it shows as a failed bubble in the
 * session and waits in its composer, which survives a reload (the bubble does
 * not).
 *
 * The text on the new-session screen is cleared only once the session has it;
 * a create call that failed leaves it there for another try.
 */
export async function launchDraft(deps: DraftLaunchDeps, draft: DraftLaunch): Promise<string> {
  const { prompt } = draft;
  const scope = draft.provider.storageScope ?? "";
  const created = await deps.request<Created>("/api/sessions", {
    method: "POST",
    sessionStore: scope,
    timeoutMs: draft.worktree ? WORKTREE_LIMIT_MS : undefined,
    body: {
      requestId: draft.requestId,
      project: draft.project,
      workspace: draft.workspace,
      provider: draft.provider.id,
      model: draft.model,
      agent: draft.agent,
      ...(draft.variant ? { variant: draft.variant } : {}),
      ...(draft.preset ? { preset: draft.preset } : {}),
      ...(draft.worktree ? { worktree: draft.worktree } : {}),
      // For the queue, in case the Workspace is still being prepared. Another prompt is sent from here.
      ...(prompt && !textUsage(prompt, true).over ? { text: prompt } : {}),
      title: prompt ? prompt.slice(0, 60) : "",
    },
  });
  const key = created.key;
  const session = await createdRow(deps, created, draft);
  assertSessionStore(key, scope);
  if ((session.storageScope ?? "") !== scope) throw new ApiError(409, "세션 저장소가 변경되었습니다.");
  const generation = deps.generation();
  const epoch = draft.provider.epoch;

  if (!prompt || created.queued) {
    deps.openSession(key);
    if (created.queued) deps.releaseDraft();
    return key;
  }
  // Register the instant bubble before the session opens so its pane
  // shows the prompt instead of an empty conversation.
  const pending = deps.beginPrompt(key, {
    text: prompt,
    payload: { text: prompt, attachments: [], references: [] },
    parts: [],
    steer: false,
    command: false,
    baselineUserIds: [],
  });
  deps.openSession(key);
  try {
    await deps.submitPrompt(pending, { session, epoch, generation });
  } catch (err) {
    // The bubble carries the failure and its retry. Nothing here marked the
    // session as running, so a prompt that never started leaves it idle.
    // The composer keeps the text too, linked to the bubble so that sending
    // it retries the same request instead of sending the prompt twice. The
    // caller stores the request ID with the draft while the outcome is open,
    // so the link holds after a reload as well (store/held-requests.ts).
    //
    // An answer can be lost while the prompt itself arrived, and the
    // conversation may show its message before the failure is reported
    // here. Then there is nothing to hold: text left in the composer would
    // be sent a second time.
    if (!deps.delivered(key, pending)) {
      deps.holdPrompt(key, prompt, pending);
      deps.notify("프롬프트 전송 실패", "error", reason(err) || undefined);
    }
  }
  deps.releaseDraft();
  return key;
}
