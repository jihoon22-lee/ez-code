// What a run of a registered command says in words.
import type { CommandRun } from "../../lib/flow";

export const RUN_STATE: Record<CommandRun["state"], string> = {
  waiting: "차례를 기다리는 중",
  running: "실행 중",
  passed: "통과",
  failed: "실패",
  timeout: "시간 초과",
  cancelled: "멈춤",
  interrupted: "중단됨",
  skipped: "건너뜀",
};

/** What there is to say beyond the state: the exit code, and why a run did not get to its end. */
export function runDetail(run: CommandRun): string {
  const own = {
    waiting: "앞서 시작한 명령이 끝나면 실행합니다.",
    failed: run.exit ? `종료 코드 ${run.exit}로 끝났습니다.` : "",
    timeout: "제한 시간 안에 끝나지 않아 멈췄습니다.",
    interrupted: "ez-code가 종료되어 끝까지 실행하지 못했습니다.",
    skipped: "준비하지 않고 세션을 시작했습니다.",
    running: "",
    passed: "",
    cancelled: "",
  }[run.state];
  return [own, run.reason].filter(Boolean).join(" ");
}
