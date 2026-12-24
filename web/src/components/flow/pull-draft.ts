// What a new pull request starts from, and what making it does.
import type { WorkspaceFlow } from "../../lib/flow";
import type { Task } from "../../lib/work";
import { citedItem } from "../tools/github-item";
import { onDefault } from "./flow-words";

/** What the task says, with its criteria as a list that GitHub shows with boxes. */
export function bodyOfTask({ body, criteria }: Pick<Task, "body" | "criteria">): string {
  const list = (criteria ?? []).map((c) => `- [${c.met ? "x" : " "}] ${c.text.replace(/\s*\n\s*/g, " ")}`).join("\n");
  return [citedItem(body ?? "").trim(), list && `## 완료 조건\n\n${list}`].filter(Boolean).join("\n\n");
}

/** The branches it can go into: the one the work began from first, never its own. */
export function basesOf(flow: Pick<WorkspaceFlow, "branch" | "baseBranch" | "default">, branches: readonly string[] = []): string[] {
  const all = [flow.baseBranch, flow.default, ...branches].filter((b): b is string => Boolean(b) && b !== flow.branch);
  return [...new Set(all)];
}

/** Why there can be no pull request. The Daemon would refuse it; saying so first spares the user the form. */
export function noPull(flow: WorkspaceFlow): string {
  if (!flow.repository) return "origin이 GitHub 저장소가 아니어서 PR을 만들 수 없습니다.";
  if (!flow.branch) return "체크아웃한 브랜치가 없습니다. 브랜치를 만든 뒤 PR을 만드세요.";
  if (onDefault(flow)) return `${flow.branch} 브랜치에서는 PR을 만들 수 없습니다. 작업 브랜치를 만든 뒤 다시 시도하세요.`;
  if (!flow.ahead && !flow.open.files) return "PR로 올릴 변경이 없습니다.";
  return "";
}

/** "커밋하고 origin에 올린 뒤 PR을 만듭니다." */
export function stepsText(flow: Pick<WorkspaceFlow, "unpushed">, { commit, draft }: { commit: boolean; draft: boolean }): string {
  const pull = draft ? "초안 PR을" : "PR을";
  if (commit) return `커밋하고 origin에 올린 뒤 ${pull} 만듭니다.`;
  return flow.unpushed ? `커밋 ${flow.unpushed}개를 origin에 올린 뒤 ${pull} 만듭니다.` : `${pull} 만듭니다.`;
}
