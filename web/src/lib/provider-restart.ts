import type { Provider } from "./types";

type RestartFields = Pick<Provider, "lifecycle" | "restarts" | "nextRestartAt">;

function clock(ms: number): string {
  return new Date(ms).toLocaleTimeString("ko-KR", { hour: "2-digit", minute: "2-digit", second: "2-digit" });
}

// The Daemon restarts a Provider whose process ended on its own. Between
// attempts it reports the next attempt time; during one, only the count.
// A manual restart clears the count, so "restarting" with neither field is
// the user's own restart.
export function autoRestartWaiting(p: RestartFields): boolean {
  return p.lifecycle === "restarting" && typeof p.nextRestartAt === "number" && p.nextRestartAt > 0;
}

export function autoRestartNotice(p: RestartFields, format: (ms: number) => string = clock): string | null {
  if (p.lifecycle !== "restarting") return null;
  const done = p.restarts ?? 0;
  if (autoRestartWaiting(p)) return `예기치 않게 종료되어 자동으로 다시 시작합니다 · ${done + 1}번째 시도 ${format(p.nextRestartAt!)}`;
  if (done > 0) return `자동 재시작 중 · ${done}번째 시도`;
  return null;
}
