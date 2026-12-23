// How the user merges into a repository, remembered in this browser: the last
// way is what the next merge begins with.
import type { PullMerge } from "../../lib/flow";
import { safeStorage, trySetItem } from "../../lib/safe-storage";

export type MergeMethod = PullMerge["method"];

export const METHODS: Readonly<Record<MergeMethod, { name: string; does: string }>> = {
  squash: { name: "커밋 하나로", does: "PR의 커밋을 하나로 합쳐 기준 브랜치에 넣습니다 (squash)." },
  merge: { name: "병합 커밋", does: "PR의 커밋을 그대로 두고 병합 커밋을 더합니다 (merge)." },
  rebase: { name: "커밋 옮기기", does: "PR의 커밋을 기준 브랜치 끝에 하나씩 옮깁니다 (rebase). 각 커밋의 메시지를 그대로 씁니다." },
};

export interface MergeChoice {
  method: MergeMethod;
  deleteBranch: boolean;
}

const storageKey = (repository: string) => `ez-code-merge:${repository}`;

/** Of the methods the repository allows, the last one used first. */
export function mergeChoice(repository: string, allowed: readonly string[]): { methods: MergeMethod[]; deleteBranch: boolean } {
  let last: Partial<MergeChoice> = {};
  try {
    last = (JSON.parse(safeStorage()?.getItem(storageKey(repository)) ?? "{}") ?? {}) as Partial<MergeChoice>;
  } catch {
    // Somebody else's text: begin anew.
  }
  const methods = (Object.keys(METHODS) as MergeMethod[]).filter((m) => allowed.includes(m));
  return { methods: methods.sort((a, b) => Number(b === last.method) - Number(a === last.method)), deleteBranch: last.deleteBranch === true };
}

export const keepMergeChoice = (repository: string, choice: MergeChoice) => void trySetItem(safeStorage(), storageKey(repository), JSON.stringify(choice));
