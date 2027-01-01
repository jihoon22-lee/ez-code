// The Worktrees ez-code made, in words, and what can be done with one.
import type { ProjectWorktree, PullRequest, WorkspaceFlow } from "../../lib/flow";
import { filesText } from "./flow-words";

export const worktreeName = (tree: Pick<ProjectWorktree, "branch" | "id">) => tree.branch || `Worktree ${tree.id.slice(0, 8)}`;

interface WorktreeState {
  text: string;
  /** It can be put away now. */
  can: boolean;
  /** What to know when it cannot. */
  why?: string;
}

export function worktreeState({ status, workspace }: Pick<ProjectWorktree, "status" | "workspace">): WorktreeState {
  if (status === "archived") return { text: "정리함", can: false };
  if (status === "creating") return { text: "만드는 중", can: false };
  if (status === "reclaiming") return { text: "정리가 끝나지 않음", can: true, why: "정리하다가 멈췄습니다. 폴더의 내용은 지우지 않았으니 다시 정리하세요." };
  if (!workspace) return { text: "등록 해제됨", can: false, why: "프로젝트 설정에서 이 폴더를 작업 경로로 다시 추가하면 정리할 수 있습니다." };
  return { text: status === "applied" ? "원본에 적용함" : status === "applying" ? "원본에 적용하는 중" : "사용 중", can: true };
}

/** So many of one source can be open; the Daemon makes no further one. */
export const WORKTREES_OPEN = 8;

/** The sources that take no further Worktree before one is put away. */
export function fullSources(trees: readonly Pick<ProjectWorktree, "source" | "status">[]): string[] {
  const open = new Map<string, number>();
  for (const { source, status } of trees) if (status !== "archived") open.set(source, (open.get(source) ?? 0) + 1);
  return [...open].filter(([, n]) => n >= WORKTREES_OPEN).map(([source]) => source);
}

/** What is only in this folder. The commits of a merged pull request are not, though origin may have dropped its branch. */
export function onlyHere(flow: Pick<WorkspaceFlow, "head" | "open" | "unpushed">, pull: Pick<PullRequest, "state" | "head"> | undefined): string[] {
  const merged = pull?.state === "merged" && pull.head === flow.head;
  return [flow.open.files ? `커밋하지 않은 ${filesText(flow.open)}` : "", flow.unpushed && !merged ? `푸시하지 않은 커밋 ${flow.unpushed}개` : ""].filter(Boolean);
}
