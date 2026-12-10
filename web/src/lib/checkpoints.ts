import type { ToastItem } from "../store/toast-store";
import { ApiError } from "./api";

export interface SessionCheckpoint {
  unavailable?: string;
  id: string;
  messageId: string;
  label: string;
  treeOid: string;
  created: number;
}

/** A user turn as the checkpoint match needs it. */
export interface CheckpointTurn {
  id: string;
  messageId: string;
  text: string;
}

/**
 * A checkpoint the Daemon saved just before a restore, so that the restore
 * can be undone. It carries the label of the checkpoint it guards and belongs
 * to no turn.
 */
const PRE_RESTORE = "prerestore:";

function legacyMatch(label: string, text: string): boolean {
  if (!label || !text) return false;
  const stem = label.replace(/…$/, "");
  // Every text starts with "": a label that is only the ellipsis names the
  // turn that says exactly that, and no other.
  if (!stem.trim()) return text === label;
  return text.startsWith(stem);
}

/**
 * The checkpoint taken before each user turn, by turn ID. One checkpoint
 * serves one turn; the latest turn chooses first.
 */
export function matchCheckpoints(turns: CheckpointTurn[], checkpoints: SessionCheckpoint[]): Map<string, SessionCheckpoint> {
  const map = new Map<string, SessionCheckpoint>();
  const own = checkpoints.filter((cp) => !cp.messageId?.startsWith(PRE_RESTORE));
  if (own.length === 0) return map;
  const used = new Set<string>();
  for (let i = turns.length - 1; i >= 0; i--) {
    const turn = turns[i];
    const text = turn.text.trim();
    const match = own.find((cp) => {
      if (used.has(cp.id)) return false;
      if (cp.messageId?.startsWith("msg_")) return cp.messageId === turn.messageId;
      // v0.6.1 and earlier recorded the request ID instead of the Native message ID.
      return legacyMatch(cp.label, text);
    });
    if (match) {
      used.add(match.id);
      map.set(turn.id, match);
    }
  }
  return map;
}

export const RESTORE_TEXT = {
  restored: "체크포인트 시점으로 워크스페이스를 복원했습니다",
  restoredUndoable: "복원 전 상태를 저장해 두었습니다. 되돌리려면 복원 취소를 누르세요.",
  failed: "체크포인트 복원 실패",
  undo: "복원 취소",
  undone: "복원을 취소했습니다",
  undoneDetail: "복원하기 전의 파일 상태로 되돌렸습니다.",
  undoneRedoable: "복원하기 전의 파일 상태로 되돌렸습니다. 취소 직전 상태로 돌아가려면 다시 복원을 누르세요.",
  redo: "다시 복원",
  undoFailed: "복원 취소 실패",
  undoRetry: "복원 취소 다시 시도",
} as const;

/**
 * What the dialog says before a restore. The current state can come back only
 * when the Daemon saves it first (v0.7.1 on); the sentence holds on an older
 * one too, which answers without `undo` and so offers no "복원 취소".
 */
export function restoreConfirmText(label: string): string {
  return (
    `"${label || "선택한 턴"}" 직전에 저장된 파일 상태로 작업 디렉터리를 되돌립니다. ` +
    "현재 커밋되지 않은 변경과 이후 생성된 파일이 해당 시점으로 복원됩니다. " +
    `${RESTORE_TEXT.undo}를 쓸 수 있으면 현재 상태를 먼저 저장해 두며, 복원 직후 알림의 "${RESTORE_TEXT.undo}"로 다시 가져올 수 있습니다.`
  );
}

/** One restore report per session: a newer one replaces it, a new run withdraws it. */
export function restoreToastKey(sessionKey: string): string {
  return `restore:${sessionKey}`;
}

export interface RestoreDeps {
  /** POSTs the restore of one checkpoint and resolves with the Daemon's answer. */
  restore: (checkpointId: string) => Promise<unknown>;
  notify: (item: Omit<ToastItem, "id">, sticky?: boolean) => void;
  /** The working tree may have changed: reload what shows it. */
  changed: () => void;
}

/** The checkpoint that holds the state from before the restore, when the Daemon saved one. */
function undoOf(answer: unknown): string {
  const undo = (answer as { undo?: unknown } | null)?.undo;
  return typeof undo === "string" ? undo : "";
}

function reason(err: unknown): string | undefined {
  return err instanceof ApiError ? err.message : undefined;
}

async function undoRestore(deps: RestoreDeps, undoId: string, key: string): Promise<void> {
  let answer: unknown;
  try {
    answer = await deps.restore(undoId);
  } catch (err) {
    // An answer that never came may still have changed the tree.
    deps.changed();
    // The toast that offered the undo is gone once pressed: offer it again.
    deps.notify(
      {
        kind: "error",
        title: RESTORE_TEXT.undoFailed,
        detail: reason(err),
        key,
        action: { label: RESTORE_TEXT.undoRetry, run: () => void undoRestore(deps, undoId, key) },
      },
      true,
    );
    return;
  }
  deps.changed();
  // The offer can be pressed long after the restore, over work done since.
  // The Daemon saved that state too, so pressing it is never the last word.
  const redoId = undoOf(answer);
  if (!redoId) {
    deps.notify({ kind: "success", title: RESTORE_TEXT.undone, detail: RESTORE_TEXT.undoneDetail, key });
    return;
  }
  deps.notify(
    {
      kind: "success",
      title: RESTORE_TEXT.undone,
      detail: RESTORE_TEXT.undoneRedoable,
      key,
      action: { label: RESTORE_TEXT.redo, run: () => void undoRestore(deps, redoId, key) },
    },
    true,
  );
}

/**
 * Restores a checkpoint and reports the outcome. When the Daemon saved the
 * state from before the restore, the report offers to bring it back and stays
 * until it is used or closed. Toasts of one `key` replace each other.
 */
export async function restoreWithUndo(deps: RestoreDeps, checkpointId: string, key: string): Promise<boolean> {
  let answer: unknown;
  try {
    answer = await deps.restore(checkpointId);
  } catch (err) {
    deps.changed();
    // No key: an earlier restore's offer to undo is still good and stays.
    deps.notify({ kind: "error", title: RESTORE_TEXT.failed, detail: reason(err) });
    return false;
  }
  deps.changed();
  const undoId = undoOf(answer);
  if (!undoId) {
    deps.notify({ kind: "success", title: RESTORE_TEXT.restored, key });
    return true;
  }
  deps.notify(
    {
      kind: "success",
      title: RESTORE_TEXT.restored,
      detail: RESTORE_TEXT.restoredUndoable,
      key,
      action: { label: RESTORE_TEXT.undo, run: () => void undoRestore(deps, undoId, key) },
    },
    true,
  );
  return true;
}
