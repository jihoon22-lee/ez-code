// Stage, unstage and throw away: files, everything, or one hunk.
import { useCallback, useState } from "react";
import { api } from "../../../lib/api";
import type { DiffSide } from "../../../lib/review-comments";
import { reportFailure } from "../../../lib/refusal";
import type { DiffHunk } from "../../../lib/turn-grouping";
import { toast } from "../../../store/toast-store";
import { workspaceGit } from "../../../store/workspace-git";
import { hunkRefusal, type HunkAction } from "./hunk-actions";

const HUNK_DONE: Record<HunkAction, string> = {
  stage: "Hunk를 스테이징했습니다",
  unstage: "Hunk 스테이징을 해제했습니다",
  discard: "Hunk 변경을 되돌렸습니다",
};

export function useStaging(workspace: string) {
  const [busy, setBusy] = useState(false);

  /** One change at a time; the status that is read after it brings the diff along. */
  const run = useCallback(
    async (path: string, body: unknown, failed: string): Promise<boolean> => {
      setBusy(true);
      try {
        await api(`/api/workspaces/${encodeURIComponent(workspace)}/${path}`, { method: "POST", body });
        return true;
      } catch (err) {
        reportFailure(failed, err);
        return false;
      } finally {
        await workspaceGit.reload(workspace);
        setBusy(false);
      }
    },
    [workspace],
  );

  const stageFile = useCallback((path: string, action: "stage" | "unstage") => void run("diff", { path, action }, "스테이징 변경 실패"), [run]);
  const stageAll = useCallback((action: "stage" | "unstage") => void run("git/stage-all", { action }, "전체 스테이징 변경 실패"), [run]);

  const applyHunk = useCallback(
    async (hunk: DiffHunk, action: HunkAction, side: DiffSide, shown: readonly DiffHunk[]) => {
      const refusal = hunkRefusal(action, hunk.patch, side, shown);
      if (refusal) toast("Hunk를 적용하지 않았습니다", "error", refusal);
      else if (await run("git/hunk", { action, patch: hunk.patch }, "Hunk 적용 실패")) toast(HUNK_DONE[action], "success");
    },
    [run],
  );

  return { busy, stageFile, stageAll, applyHunk };
}

export type Staging = ReturnType<typeof useStaging>;
