// What is said about a Provider's process: its badge, and the toast shown after it was started, restarted or stopped.

/** The tone of the badge that says whether a Provider runs. */
export function lifecycleTone(lifecycle?: string): "ok" | "danger" | "running" | "neutral" {
  switch (lifecycle) {
    case "running":
      return "ok";
    case "failed":
      return "danger";
    case "starting":
    case "restarting":
      return "running";
    default:
      return "neutral";
  }
}

export type LifecycleAction = "start" | "restart" | "stop";

export interface LifecycleToast {
  title: string;
  kind: "success" | "error";
  detail?: string;
}

const DONE: Record<LifecycleAction, string> = { start: "시작", restart: "재시작", stop: "종료" };

/**
 * What to tell the user about a lifecycle request the Daemon answered with
 * 200. A stop whose decision the store did not take still stopped the
 * Provider, but it may start again with the Daemon: the Daemon's sentence is
 * shown and stays as long as an error does.
 */
export function lifecycleToast(name: string, action: LifecycleAction, answer: unknown): LifecycleToast {
  const a = answer && typeof answer === "object" ? (answer as { unsaved?: unknown; message?: unknown }) : {};
  if (action === "stop" && a.unsaved === true) {
    return {
      title: `${name} 종료됨 · 저장소에 기록하지 못함`,
      kind: "error",
      detail: typeof a.message === "string" && a.message ? a.message : "종료 결정을 저장소에 기록하지 못했습니다.",
    };
  }
  return { title: `${name} ${DONE[action]} 완료`, kind: "success" };
}
