// Stage, unstage and throw away: files, everything, or one hunk.
import { useCallback, useState } from "react";
import { api } from "../../../lib/api";
import type { DiffSide } from "../../../lib/review-comments";
import { reportFailure } from "../../../lib/refusal";
import type { DiffHunk } from "../../../lib/turn-grouping";
import { toast } from "../../../store/toast-store";
import { workspaceGit } from "../../../store/workspace-git";
import { HUNK_DONE, hunkRefusal, type HunkAction } from "./hunk-actions";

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
      if (refusal) toast("블록을 그대로 두었습니다", "error", refusal);
      else if (await run("git/hunk", { action, patch: hunk.patch }, "블록 적용 실패")) toast(HUNK_DONE[action], "success");
    },
    [run],
  );

  return { busy, stageFile, stageAll, applyHunk };
}

export type Staging = ReturnType<typeof useStaging>;
