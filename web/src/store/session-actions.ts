// Session management commands shared by the sidebar, tabs and the context
// bar (and later the context menus). Each command reports its own result.

import { api, ApiError } from "../lib/api";
import type { Session } from "../lib/types";
import { useAppStore } from "./app-store";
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

function manage<T>(s: Session, body: Record<string, unknown>) {
  return api<T>(`/api/sessions/${encodeURIComponent(s.key)}/manage`, { method: "POST", body: { ...owner(s), ...body } });
}

function fail(title: string, err: unknown) {
  toast(title, "error", err instanceof ApiError ? err.message : undefined);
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

export async function forkSession(s: Session): Promise<void> {
  try {
    const res = await manage<Session & { key?: string }>(s, { action: "fork" });
    if (res?.key) {
      useAppStore.getState().upsertSession({ ...s, ...res, key: res.key, parentNative: res.parentNative, updated: Date.now() });
      useUI.getState().openSession(res.key);
    }
    toast("세션을 분기했습니다", "success");
  } catch (err) {
    fail("세션 작업 실패", err);
  }
}

export async function setSessionArchived(s: Session, archived: boolean): Promise<void> {
  try {
    await manage(s, { action: archived ? "archive" : "restore" });
    if (archived) {
      useUI.getState().closeTab(s.key);
      toast("세션을 보관함으로 이동했습니다", "info");
    } else {
      toast("세션을 복원했습니다", "success");
    }
  } catch (err) {
    fail("세션 작업 실패", err);
  }
}

export async function deleteSession(s: Session): Promise<void> {
  try {
    await manage(s, { action: "delete", title: s.title });
    useUI.getState().closeTab(s.key);
    toast("세션을 영구 삭제했습니다", "info");
  } catch (err) {
    fail("세션 삭제 실패", err);
  }
}
