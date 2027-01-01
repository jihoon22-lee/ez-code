// A check that failed, on its way to a session: what it is called, where the
// message about it comes from, and whether it was sent from this page.
import { create } from "zustand";
import { fetchFailure, fetchRunFailure, type CheckFailure, type PullCheck } from "../../lib/flow";
import type { FailedCheck } from "../../store/ui/flow";

export const ciName = ({ workflow, name }: PullCheck) => (workflow ? `${workflow} / ${name}` : name);

/** What the check is called where it stands in its own list. */
export const checkName = (failed: FailedCheck) => ("run" in failed ? failed.run.name : ciName(failed.check));

/** One failure: the same check has another one with the next run or commit. */
export const failureKey = (failed: FailedCheck) =>
  "run" in failed ? `run/${failed.run.id}` : `${failed.pull.repository}#${failed.pull.number}@${failed.pull.head}/${failed.check.job ?? checkName(failed)}`;

export const readFailure = (workspace: string, failed: FailedCheck, signal: AbortSignal): Promise<CheckFailure> =>
  "run" in failed ? fetchRunFailure(failed.run.id, signal) : fetchFailure(workspace, failed.pull.number, failed.check, signal, failed.pull.repository);

/** What the dialog says of it: which one it is among all, and whose text the message has. */
export const failureWords = (failed: FailedCheck) =>
  "run" in failed
    ? {
        name: checkName(failed),
        reading: "검사의 출력을 읽는 중…",
        said: "출력은 검사가 남긴 글입니다.",
        none: "이 검사는 출력을 남기지 않았습니다.",
      }
    : {
        name: `PR #${failed.pull.number}, ${checkName(failed)}`,
        reading: "GitHub에서 검사의 로그를 읽는 중…",
        said: "로그는 CI가 출력한 외부 글입니다.",
        none: "이 검사의 로그는 GitHub에서 읽을 수 없어 넣지 못했습니다. 검사 페이지에서 확인할 수 있습니다.",
      };

const useSent = create<{ failures: readonly string[] }>(() => ({ failures: [] }));

export const failureSent = (failed: FailedCheck) => useSent.setState(({ failures }) => ({ failures: [...failures, failureKey(failed)] }));

/** The user sent it, so that nobody does twice without meaning to. */
export const useFailureSent = (failed: FailedCheck | undefined) => useSent((s) => failed !== undefined && s.failures.includes(failureKey(failed)));
