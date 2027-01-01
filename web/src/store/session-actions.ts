// Session management commands shared by the sidebar, tabs and the context
// bar (and later the context menus). Each command reports its own result.

import { api, ApiError } from "../lib/api";
import { getSessionForest } from "../lib/session-forest";
import type { Session } from "../lib/types";
import { useAppStore } from "./app-store";
import { sessionScope } from "./session-storage";
import { toast } from "./toast-store";
import { useUI } from "./ui-store";

export type SessionAction = "pin" | "rename" | "fork" | "archive" | "delete";

/**
 * What makes sense for a session. Sub-agent sessions belong to their parent:
 * they can be renamed, branched into a new root session or deleted, but are
 * not pinned or archived on their own (archiving would detach them from the
 * parent's tree).
 */
export function allowedSessionActions(isSubAgent: boolean): SessionAction[] {
  return isSubAgent ? ["rename", "fork", "delete"] : ["pin", "rename", "fork", "archive", "delete"];
}

function owner(s: Session) {
  const { providers, generation } = useAppStore.getState();
  const epoch = providers.find((p) => p.id === s.provider)?.epoch ?? "";
  return { project: s.project, workspace: s.workspace, epoch, generation };
}

async function manage<T>(s: Session, body: Record<string, unknown>) {
  // A confirmation dialog can outlive the row that opened it.
  const scope = s.storageScope ?? "";
  const check = () => {
    if (sessionScope(s.key) !== scope) throw new ApiError(409, "세션 저장소가 변경되었습니다.", undefined, "session-store-changed");
  };
  check();
  const answer = await api<T>(`/api/sessions/${encodeURIComponent(s.key)}/manage`, {
    method: "POST", sessionStore: scope, body: { ...owner(s), ...body },
  });
  check();
  return answer;
}

function fail(title: string, err: unknown) {
  toast(title, "error", err instanceof ApiError ? err.message : undefined);
}

/** Sets what answers in a session from its next message on. */
export async function chooseForSession(s: Session, field: "model" | "agent", value: string, variant = ""): Promise<void> {
  try {
    await api(`/api/sessions/${encodeURIComponent(s.key)}/composer`, { method: "PATCH", body: { ...owner(s), field, value, variant } });
  } catch (err) {
    fail("설정 변경 실패", err);
  }
}

export async function renameSession(s: Session, title: string): Promise<boolean> {
  const next = title.trim();
  if (!next || next === s.title) return true;
  try {
    await manage(s, { action: "rename", title: next });
    toast("세션 이름을 변경했습니다", "success");
    return true;
  } catch (err) {
    fail("이름 변경 실패", err);
    return false;
  }
}

export async function forkSession(s: Session): Promise<boolean> {
  try {
    const res = await manage<Session & { key?: string }>(s, { action: "fork" });
    if (res?.key) {
      // What the stream showed of the parent (a retry, a compaction) is not the branch's.
      const { retry: _retry, compaction: _compaction, ...parent } = s;
      useAppStore.getState().upsertSession({ ...parent, ...res, key: res.key, parentNative: res.parentNative, updated: Date.now() });
      useUI.getState().openSession(res.key);
    }
    toast("세션을 분기했습니다", "success");
    return true;
  } catch (err) {
    fail("세션 작업 실패", err);
    return false;
  }
}

/**
 * Archives or restores a root together with its sub-agent sessions, so the
 * children do not fall out of the tree into the other list. Children are
 * archived before the root and restored after it.
 */
export async function setSessionArchived(s: Session, archived: boolean): Promise<boolean> {
  const { listed, sessionsByKey } = useAppStore.getState();
  const descendants = getSessionForest(listed)
    .descendants(s.key)
    .map((d) => sessionsByKey[d.session.key])
    .filter((d) => d && Boolean(d.archived) !== archived);
  const order = archived ? [...descendants].reverse() : descendants;
  try {
    if (!archived) await manage(s, { action: "restore" });
    for (const d of order) await manage(d, { action: archived ? "archive" : "restore" });
    if (archived) await manage(s, { action: "archive" });
    if (archived) {
      useUI.getState().closeTab(s.key);
      toast("세션을 보관함으로 이동했습니다", "info");
    } else {
      toast("세션을 복원했습니다", "success");
    }
    return true;
  } catch (err) {
    fail("세션 작업 실패", err);
    return false;
  }
}

export async function deleteSession(s: Session): Promise<boolean> {
  try {
    await manage(s, { action: "delete", title: s.title });
    useUI.getState().closeTab(s.key);
    toast("세션을 영구 삭제했습니다", "info");
    return true;
  } catch (err) {
    fail("세션 삭제 실패", err);
    return false;
  }
}
