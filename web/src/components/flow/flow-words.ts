// What the parts of a flow are at, in words. Plain functions: what a view
// offers follows from what they say.
import { isActive, type CommandRun, type FlowCheck, type FlowNumbers, type FlowRetry, type PullCheck, type PullRepository, type PullRequest, type PullView, type WorkspaceFlow } from "../../lib/flow";
import { githubHost, githubLoginCommand } from "../../lib/github-host";
import { formatClockTime } from "../../lib/utils";

/** How a part stands. Each has a shape of its own (FlowRow). */
export type Mark = "none" | "run" | "ok" | "bad" | "look";

// ---- changes ----

const count = (n: number, more?: boolean) => `${n.toLocaleString("ko-KR")}개${more ? " 이상" : ""}`;

export const filesText = (numbers: FlowNumbers) => `파일 ${count(numbers.files ?? 0, numbers.more)}`;

/** The branch that work goes back to: from here no pull request is made. */
export const onDefault = (flow: Pick<WorkspaceFlow, "branch" | "default">) => Boolean(flow.branch) && flow.branch === flow.default;

// ---- checks ----

export function runState(run: CommandRun | undefined): { mark: Mark; text: string } {
  switch (run?.state) {
    case undefined:
      return { mark: "none", text: "아직 실행하지 않음" };
    case "waiting":
      return { mark: "run", text: "순서를 기다리는 중" };
    case "running":
      return { mark: "run", text: "실행 중" };
    case "passed":
      return { mark: "ok", text: "통과" };
    case "failed":
      return { mark: "bad", text: run.exit ? `실패, 종료 코드 ${run.exit}` : "실패" };
    case "timeout":
      return { mark: "bad", text: "제한 시간을 넘겨 멈춤" };
    case "cancelled":
      return { mark: "none", text: "멈춤" };
    case "interrupted":
      return { mark: "none", text: "중단됨" };
    case "skipped":
      return { mark: "none", text: "건너뜀" };
  }
}

/** "2개 모두 통과", "3개 중 1개 실패, 1개 실행 중". */
export function checksText(checks: readonly FlowCheck[]): string {
  const marks = checks.map((c) => runState(c.run).mark);
  const has = (mark: Mark) => marks.filter((m) => m === mark).length;
  if (has("ok") === checks.length) return checks.length > 1 ? `${checks.length}개 모두 통과` : "통과";
  const parts = [has("bad") && `${has("bad")}개 실패`, has("run") && `${has("run")}개 실행 중`, has("none") && `${has("none")}개 결과 없음`].filter(Boolean);
  return `${checks.length}개 중 ${parts.join(", ")}`;
}

/** What the automatic retry does about a check that failed (TaskRetry). */
export const retryText = ({ state, try: at, of }: FlowRetry) => `${state === "sent" ? "맡은 세션에 돌려보냈습니다" : "검사가 모두 끝나면 맡은 세션에 돌려보냅니다"} (${of}번 중 ${at}번째).`;

/** What to know of the checks before the changes go on; nothing when all passed on these files. */
export function checkWarnings(checks: readonly FlowCheck[]): string[] {
  return checks.flatMap(({ name, run, stale }) => {
    if (!run) return [`‘${name}’ 검사를 아직 실행하지 않았습니다.`];
    if (isActive(run)) return [`‘${name}’ 검사가 아직 끝나지 않았습니다.`];
    if (run.state !== "passed") return [`‘${name}’ 검사가 통과하지 못했습니다.`];
    return stale ? [`‘${name}’ 검사를 통과한 뒤로 파일이 바뀌었습니다.`] : [];
  });
}

// ---- GitHub ----

/** What keeps ez-code from reading a repository, and what to do. */
export function problemText({ name, problem, message, until }: Pick<PullRepository, "problem" | "message" | "until"> & { name?: string }): string {
  const login = githubLoginCommand(githubHost(name));
  switch (problem) {
    case undefined:
      return "";
    case "missing":
      return `이 호스트에 GitHub CLI(gh)가 없습니다. 설치하고 ${login}으로 로그인한 뒤 새로고침하세요.`;
    case "signed-out":
      return `이 호스트의 gh가 로그인되어 있지 않습니다. 터미널에서 ${login}을 실행한 뒤 새로고침하세요.`;
    case "limited":
      return `GitHub 요청 한도에 걸렸습니다. ${until ? `${formatClockTime(until)} 이후에` : "잠시 뒤"} 다시 확인하세요.`;
    case "unreachable":
      return "GitHub에 연결하지 못했습니다. 네트워크를 확인한 뒤 새로고침하세요.";
    case "not-found":
      return "GitHub에서 이 저장소를 찾을 수 없습니다. gh에 로그인한 계정에 권한이 있는지 확인하세요.";
    case "refused":
      return `GitHub가 요청을 거절했습니다${message ? `: ${message}` : "."}`;
  }
}

type CIState = "none" | "running" | "passed" | "failed";

export const ciState = (pull: PullRequest): CIState => pull.checks ?? "none";

/** The checks to look at first, in the order they need the user. */
export function sortedChecks(runs: readonly PullCheck[]): PullCheck[] {
  const rank: Record<PullCheck["state"], number> = { failed: 0, cancelled: 1, running: 2, waiting: 3, passed: 4, skipped: 5 };
  return [...runs].sort((a, b) => rank[a.state] - rank[b.state]);
}

/** "4개 중 1개 실패, 1개 진행 중", "4개 모두 통과". */
export function ciText({ runs, more = 0 }: Pick<PullRequest, "runs" | "more">): string {
  const all = runs.length + more;
  if (!all) return "이 PR에는 CI 검사가 없습니다.";
  const has = (...states: PullCheck["state"][]) => runs.filter((r) => states.includes(r.state)).length;
  const parts = [
    [has("failed"), "실패"],
    [has("cancelled"), "취소"],
    [has("running", "waiting"), "진행 중"],
  ].flatMap(([n, word]) => (n ? [`${n}개 ${word}`] : []));
  if (parts.length) return `검사 ${all}개 중 ${parts.join(", ")}`;
  return more ? `검사 ${all}개 가운데 확인한 ${runs.length}개 모두 통과` : `검사 ${all}개 모두 통과`;
}

export interface MergeState {
  /** GitHub would merge it now. */
  can: boolean;
  mark: Mark;
  text: string;
}

/** Whether an open pull request can be merged, and what is to be done first. */
export function mergeState(pull: PullRequest, repository: Pick<PullRepository, "writes"> | undefined): MergeState {
  const no = (text: string, mark: Mark = "look"): MergeState => ({ can: false, mark, text });
  const ci = ciState(pull);
  if (pull.draft) return no("초안입니다. 검토 준비를 마치면 병합할 수 있습니다.", "none");
  if (pull.conflict) return no(`${pull.base} 브랜치와 충돌합니다. 충돌을 풀고 푸시해야 병합할 수 있습니다.`, "bad");
  if (pull.merge === "behind") return no(`${pull.base} 브랜치에 새 커밋이 있습니다. 그 커밋을 받아 푸시해야 병합할 수 있습니다.`);
  if (pull.merge !== "ready") {
    if (ci === "failed") return no("실패한 CI 검사를 고쳐야 병합할 수 있습니다.", "bad");
    if (ci === "running") return no("CI가 끝나기를 기다립니다.", "none");
    if (pull.review === "changes") return no("검토한 사람이 변경을 요청했습니다.");
    if (pull.review === "required") return no("검토 필요: GitHub에서 다른 사람이 승인해야 병합할 수 있습니다.");
    if (pull.merge === "blocked") return no("저장소의 규칙이 병합을 막고 있습니다. GitHub에서 이유를 확인하세요.");
    return no("병합할 수 있는지 GitHub가 확인하고 있습니다. 잠시 뒤 새로고침하세요.", "none");
  }
  if (repository && !repository.writes) return no("gh에 로그인한 계정에 이 저장소에 병합할 권한이 없습니다.");
  const notes = [ci === "failed" && "실패한 CI 검사가 있습니다.", ci === "running" && "CI가 아직 끝나지 않았습니다.", pull.review === "changes" && "검토한 사람이 변경을 요청했습니다."].filter(Boolean);
  if (notes.length) return { can: true, mark: "look", text: `병합할 수 있지만, ${notes.join(" ")}` };
  return { can: true, mark: "ok", text: `${pull.base} 브랜치에 병합할 수 있습니다.` };
}

/** What to know before a merge: where the pull request is not what is in this Workspace. */
export function mergeWarnings(flow: Pick<WorkspaceFlow, "head" | "open" | "unpushed">, pull: Pick<PullRequest, "head">): string[] {
  const only = [flow.unpushed && `푸시하지 않은 커밋 ${flow.unpushed}개`, flow.open.files && `커밋하지 않은 ${filesText(flow.open)}`].filter(Boolean);
  const out = only.length ? [`이 작업 경로에만 있어 병합에 들어가지 않는 내용: ${only.join(", ")}`] : [];
  if (!flow.unpushed && flow.head !== pull.head) out.push("PR에 이 작업 경로에 없는 커밋이 있습니다. 그 커밋도 함께 병합됩니다.");
  return out;
}

type Over = Pick<PullRequest, "head">;

/**
 * How many commits of the Workspace a pull request that is over did not have;
 * nothing when that cannot be told.
 */
export function newCommits(flow: Pick<WorkspaceFlow, "head" | "commits" | "pushed" | "unpushed">, pull: Over): number | undefined {
  if (flow.head === pull.head) return 0;
  const at = flow.commits?.findIndex((c) => c.hash === pull.head) ?? -1;
  if (at > 0) return at;
  // GitHub added to the pull request, and all that is here went there before.
  // Origin has nothing of a branch that was deleted after the merge.
  return flow.pushed && !flow.unpushed ? 0 : undefined;
}

/** The Workspace has something a pull request that is over did not have, or may have. */
export const goneOn = (flow: Parameters<typeof newCommits>[0] & Pick<WorkspaceFlow, "open">, pull: Over) => Boolean(flow.open.files) || newCommits(flow, pull) !== 0;

/** All of it in one line, where the parts are folded. */
export function flowLine(flow: WorkspaceFlow, view: PullView | undefined): string {
  const parts: string[] = [];
  const pull = view?.pull;
  if (flow.git) parts.push(flow.changed.files ? `${filesText(flow.changed)} 변경` : "변경 없음");
  const failed = flow.checks.filter((c) => runState(c.run).mark === "bad").length;
  const running = flow.checks.filter((c) => c.run && isActive(c.run)).length;
  if (failed) parts.push(`검사 ${failed}개 실패`);
  else if (running) parts.push(`검사 ${running}개 실행 중`);
  else if (flow.checks.length && flow.checks.every((c) => c.run?.state === "passed" && !c.stale)) parts.push("검사 통과");
  if (pull && !onDefault(flow)) {
    const ci = { none: "", running: ", CI 실행 중", passed: ", CI 통과", failed: ", CI 실패" }[ciState(pull)];
    parts.push(`PR #${pull.number}${pull.state === "merged" ? " 병합됨" : pull.state === "closed" ? " 닫힘" : ci}`);
  }
  return parts.join(", ");
}
