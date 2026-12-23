// A message to a session from outside its conversation: comments of a review, a
// failed check. It goes through the session's queue, as what the composer sends
// while the session works: a session that rests, works or waits for its
// Worktree takes it when it can.
import { api, ApiError } from "../lib/api";
import { buildQueueMutation } from "../lib/contracts";
import { atWork } from "../lib/progress";
import { newRequestID } from "../request-id";
import { useAppStore } from "./app-store";
import { progressOf } from "./progress";
import { sessionScope } from "./session-storage";
import { toast } from "./toast-store";
import { useUI } from "./ui-store";

/** What to say of a send that failed without an answer (refusalText). */
export const SEND_LOST = "응답을 받지 못했습니다. 다시 누르면 전달됐는지 확인하고, 두 번 보내지 않습니다.";

/**
 * One for each message that is being written: `const [send] = useState(createSender)`.
 * The same text sent to the same session again is the same request, which the
 * Daemon takes once. Throws what it was refused with; when it was taken, a
 * toast with `said` leads to the session.
 */
export function createSender() {
  let last = { what: "", id: "" };
  return async (key: string, text: string, said: string): Promise<void> => {
    const { sessionsByKey, providers, generation } = useAppStore.getState();
    const session = sessionsByKey[key];
    const provider = providers.find((p) => p.id === session?.provider);
    if (!session || !provider) throw new ApiError(409, "세션이 목록에 없습니다. 다른 세션을 고르세요.");
    const what = JSON.stringify([key, text]);
    if (last.what !== what) last = { what, id: newRequestID() };
    await api(`/api/sessions/${encodeURIComponent(key)}/queue`, {
      sessionStore: sessionScope(key),
      body: buildQueueMutation({ id: last.id, session, epoch: provider.epoch, generation, action: "add", text }),
    });
    last = { what: "", id: "" };
    toast(said, "success", atWork(progressOf(key)) ? "지금 하는 일이 끝나면 이어서 전합니다." : undefined, {
      label: "세션 열기",
      run: () => useUI.getState().openSession(key),
    });
  };
}
