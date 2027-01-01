// Where the work in a Workspace is and what comes next, as one thing: what the
// title line says, and the button that goes on. It is told of the folder, so
// that two sessions in one have the same. What nobody has said yet is left out.
import type { FlowNumbers, PullRepository, PullRequest, PullView, WorkspaceFlow } from "../../lib/flow";
import type { ChangeCount } from "../../store/workspace-git";
import { ciState, ciText, mergeState, newCommits, onDefault } from "./flow-words";

/** The rows of the card that have more of it. */
export type FlowRowName = "변경" | "PR" | "CI" | "병합" | "정리";

/** What takes the work on. Its label is the same wherever it is offered. */
export type FlowAct = "push" | "pull" | "merge" | "clean";
export const ACT_LABEL: Record<FlowAct, string> = { push: "푸시", pull: "PR 만들기", merge: "병합", clean: "Worktree 정리" };

export interface FlowStep {
  /** The row that has more of it. Files that are not committed have a list of their own. */
  row?: FlowRowName;
  /** The open pull request it belongs to. */
  pull?: number;
  /** "변경 2", "CI 실패"; "" when the number of the pull request says all there is. */
  text: string;
  lines?: { added: number; deleted: number };
  act?: FlowAct;
  tone?: "ok" | "bad" | "run";
  /** The same in a sentence. */
  says: string;
}

const number = (n: number) => n.toLocaleString("ko-KR");

/** What the title line says behind the state: the step that is left to the user. The state says by itself that a merge can be made. */
export const actLabel = ({ act }: FlowStep) => (act && act !== "merge" ? ACT_LABEL[act] : "");

/** In one line of words, without the lines. */
export const stepWords = (step: FlowStep) => [step.pull && `PR #${step.pull}`, step.text, actLabel(step)].filter(Boolean).join(" · ");

/** The lines, as far as both readings are of the same files. */
function linesOf(changes: ChangeCount, open: FlowNumbers): FlowStep["lines"] {
  if (changes.more || open.more || changes.files !== open.files) return undefined;
  const { added = 0, deleted = 0 } = open;
  return added || deleted ? { added, deleted } : undefined;
}

/** `changes` are the files Git says are not committed: its list is there before the rest is known. */
export function flowStep(changes: ChangeCount | undefined, flow: WorkspaceFlow | undefined, view: PullView | undefined, repository: PullRepository | undefined): FlowStep | undefined {
  const known = flow?.login && flow.branch && !onDefault(flow) ? view : undefined;
  const pull = known?.pull;
  const open = pull?.state === "open" ? pull : undefined;
  if (changes) {
    const lines = flow && linesOf(changes, flow.open);
    const says = [`커밋하지 않은 파일 ${changes.says}`, lines?.added && `${number(lines.added)}줄 추가`, lines?.deleted && `${number(lines.deleted)}줄 삭제`].filter(Boolean).join(", ");
    return { pull: open?.number, text: `변경 ${changes.count}`, lines, says };
  }
  if (!flow?.git) return undefined;
  if (open) return { pull: open.number, ...openStep(flow, open, repository) };
  if (pull?.state === "merged") {
    const since = newCommits(flow, pull);
    if (since === 0 && flow.worktree) return { row: "정리", text: "병합됨", act: "clean", tone: "ok", says: `병합한 PR #${pull.number}의 Worktree가 남아 있습니다.` };
    return since ? commitStep(flow, since, true) : undefined;
  }
  // A pull request the user closed is not offered again.
  return flow.ahead ? commitStep(flow, flow.ahead, Boolean(known?.read) && !pull) : undefined;
}

function openStep(flow: WorkspaceFlow, pull: PullRequest, repository: PullRepository | undefined): Omit<FlowStep, "pull"> {
  const merge = mergeState(pull, repository);
  const ci = ciState(pull);
  if (flow.unpushed) return { row: "PR", text: `커밋 ${number(flow.unpushed)}`, act: "push", says: `PR에 푸시하지 않은 커밋 ${number(flow.unpushed)}개` };
  if (pull.conflict) return { row: "병합", text: "충돌", tone: "bad", says: merge.text };
  if (ci === "failed") return { row: "CI", text: "CI 실패", tone: "bad", says: ciText(pull) };
  if (ci === "running") return { row: "CI", text: "CI 실행 중", tone: "run", says: ciText(pull) };
  if (pull.draft) return { row: "PR", text: "초안", says: merge.text };
  if (pull.merge === "behind") return { row: "병합", text: "업데이트 필요", says: merge.text };
  if (pull.review === "changes") return { row: "병합", text: "변경 요청", says: merge.text };
  if (pull.review === "required") return { row: "병합", text: "검토 필요", says: merge.text };
  if (merge.can) return { row: "병합", text: "병합 가능", act: "merge", tone: "ok", says: merge.text };
  if (ci === "passed") return { row: "CI", text: "CI 통과", tone: "ok", says: merge.text };
  return { row: "PR", text: "", says: merge.text };
}

/** Commits that are only here, or in no pull request. `offer` when GitHub is known to have none of the branch. */
function commitStep(flow: WorkspaceFlow, commits: number, offer: boolean): FlowStep {
  const text = `커밋 ${number(commits)}`;
  if (onDefault(flow)) {
    return { row: "변경", text, act: flow.pushed && flow.unpushed ? "push" : undefined, says: `origin에 푸시하지 않은 커밋 ${number(commits)}개` };
  }
  const says = flow.baseBranch ? `${flow.baseBranch} 브랜치에 없는 커밋 ${number(commits)}개` : `커밋 ${number(commits)}개`;
  return offer ? { row: "PR", text, act: "pull", says } : { row: "변경", text, says };
}
