import type { Session } from "../../lib/types";
import { useUI } from "../../store/ui-store";
import { useChangeCount } from "../../store/workspace-git";
import { TITLE_CHIP } from "../title-chip";

/**
 * What is not committed where the session works, and the way to it. It is
 * told of the Workspace: two sessions in one folder have the same.
 */
export function ChangeChip({ session }: { session: Pick<Session, "project" | "workspace"> }) {
  const changes = useChangeCount(session.workspace);
  if (!changes) return null;
  return (
    <button
      type="button"
      data-change-chip
      title={`커밋하지 않은 파일 ${changes.says}\n변경 도구에서 보기`}
      onClick={() => useUI.getState().openToolFor(session.project, session.workspace, "git")}
      className={`${TITLE_CHIP} shrink-0 gap-1 px-2`}
    >
      변경 <span className="tabular-nums">{changes.count}</span>
    </button>
  );
}
