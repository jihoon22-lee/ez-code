import { ApiError, assertSessionStore, type api } from "../lib/api";
import type { Session } from "../lib/types";
import type { beginPrompt, submitPrompt } from "./pending-prompts";

/** What the draft pane asks for: a session, optionally a variant and a first prompt. */
export interface DraftLaunch {
  project: string;
  workspace: string;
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
   * Clears the text kept on the new-session screen. Called only once the
   * session holds the first prompt: sent, or put into its composer.
   */
  releaseDraft: () => void;
  notify: (title: string, kind: "info" | "success" | "error", detail?: string) => void;
}

function reason(err: unknown): string {
  return err instanceof ApiError ? err.message : "";
}

/**
 * The session's row after the create call answered. The call returns only the
 * key: the row itself comes from the Daemon, over the stream or a state read.
 * The page writes one only when neither has it yet, and then only what the
 * Daemon accepted in the request. A run and a variant are the Daemon's to
 * report, so the row is idle and carries no variant.
 */
async function createdRow(deps: DraftLaunchDeps, key: string, readOnlyReview: boolean | undefined, draft: DraftLaunch): Promise<Session> {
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
    workspace: draft.workspace,
    title: draft.prompt ? draft.prompt.slice(0, 60) : "새 세션",
    status: "idle",
    model: draft.model,
    agent: draft.agent,
    updated: Date.now(),
    attention: { known: true, permissions: 0, questions: 0 },
  };
  deps.upsertSession(row);
  return row;
}

/**
 * Creates the session of a draft and opens it. Resolves with its key; throws
 * when the session could not be created. Everything after that is reported
 * here, because the session exists and is opened either way:
 *
 * - a variant the Daemon did not take is reported and the first prompt is
 *   left in the composer, not sent with a setting the user did not choose;
 * - a first prompt that failed shows as a failed bubble in the session and
 *   waits in its composer, which survives a reload (the bubble does not).
 *
 * The text on the new-session screen is cleared only after one of these; a
 * create call that failed leaves it there for another try.
 */
export async function launchDraft(deps: DraftLaunchDeps, draft: DraftLaunch): Promise<string> {
  const { prompt, variant, model } = draft;
  const scope = draft.provider.storageScope ?? "";
  const created = await deps.request<{ key: string; readOnlyReview?: boolean }>("/api/sessions", {
    method: "POST",
    sessionStore: scope,
    body: {
      project: draft.project,
      workspace: draft.workspace,
      provider: draft.provider.id,
      model,
      agent: draft.agent,
      ...(draft.preset ? { preset: draft.preset } : {}),
      title: prompt ? prompt.slice(0, 60) : "",
    },
  });
  const key = created.key;
  const session = await createdRow(deps, key, created.readOnlyReview, draft);
  assertSessionStore(key, scope);
  if ((session.storageScope ?? "") !== scope) throw new ApiError(409, "세션 저장소가 변경되었습니다.");
  const generation = deps.generation();
  const epoch = draft.provider.epoch;

  if (variant && model) {
    try {
      await deps.request(`/api/sessions/${encodeURIComponent(key)}/composer`, {
        method: "PATCH",
        sessionStore: scope,
        body: { project: session.project, workspace: session.workspace, epoch, generation, field: "model", value: model, variant },
      });
    } catch (err) {
      assertSessionStore(key, scope);
      const kept = prompt
        ? `"${variant}" 설정이 적용되지 않아 첫 프롬프트를 보내지 않았습니다. 입력창에 남겨 두었으니 설정을 확인한 뒤 전송하세요.`
        : `"${variant}" 설정이 적용되지 않았습니다. 세션에서 다시 선택하세요.`;
      deps.notify("추론 강도 적용 실패", "error", [reason(err), kept].filter(Boolean).join(" "));
      if (prompt) {
        deps.holdPrompt(key, prompt);
        deps.releaseDraft();
      }
      deps.openSession(key);
      return key;
    }
    assertSessionStore(key, scope);
  }

  if (!prompt) {
    deps.openSession(key);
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
