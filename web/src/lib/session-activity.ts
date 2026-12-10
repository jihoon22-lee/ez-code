// What a session shows besides its run, from the fields the Daemon keeps on
// a session row while the Native stream reports them (in its memory only):
// the next retry of a failed model request and the latest conversation
// compaction. Also which ended runs the open tab announces.

import { getSessionForest } from "./session-forest";
import type { Session, SessionCompaction, SessionRetry } from "./types";
import { isRunningStatus } from "./utils";

export const ACTIVITY_TERMS = {
  retryWaiting: "다시 시도 예정",
  retrying: "다시 시도하는 중…",
  rateLimited: "요청 제한",
  serverError: "서버 오류",
  compacting: "대화를 압축하는 중…",
  compacted: "대화를 압축했습니다. 다음 요청부터 요약을 사용합니다.",
  compactionFailed: "대화를 압축하지 못했습니다.",
} as const;

/** Longest Native message shown as the reason of a retry. */
export const RETRY_REASON_MAX = 80;

/** Whole seconds until `at`, rounded up and never negative. */
export function secondsUntil(at: number, now: number): number {
  return Math.max(0, Math.ceil((at - now) / 1000));
}

/** Why the request is tried again: a rate limit (429), a server error (5xx), or else the Native's message or error type. */
export function retryReason(retry: SessionRetry): string {
  const status = retry.status ?? 0;
  if (status === 429) return ACTIVITY_TERMS.rateLimited;
  if (status >= 500) return ACTIVITY_TERMS.serverError;
  const message = (retry.message ?? "").replace(/\s+/g, " ").trim();
  if (message) return message.length > RETRY_REASON_MAX ? `${message.slice(0, RETRY_REASON_MAX - 1).trimEnd()}…` : message;
  return (retry.kind ?? "").trim();
}

export interface RetryView {
  /** The attempt is still ahead. */
  waiting: boolean;
  seconds: number;
  /** "다시 시도 예정 · 2번째 시도" while waiting, "다시 시도하는 중…" once the time has come. */
  label: string;
  /** " · 6초 후" while waiting. It changes every second, so it stays out of the live region. */
  countdown: string;
  reason: string;
}

export function retryView(retry: SessionRetry, now: number): RetryView {
  const seconds = secondsUntil(retry.at, now);
  const waiting = seconds > 0;
  const attempt = retry.attempt > 0 ? ` · ${retry.attempt}번째 시도` : "";
  return {
    waiting,
    seconds,
    label: waiting ? `${ACTIVITY_TERMS.retryWaiting}${attempt}` : ACTIVITY_TERMS.retrying,
    countdown: waiting ? ` · ${seconds}초 후` : "",
    reason: retryReason(retry),
  };
}

/**
 * Calls `onTick` with the seconds left until `at`, now and whenever the
 * number changes, down to 0. Returns the function that stops it.
 */
export function startCountdown(at: number, onTick: (seconds: number) => void, now: () => number = () => Date.now()): () => void {
  let timer: ReturnType<typeof setTimeout> | undefined;
  const tick = () => {
    timer = undefined;
    const current = now();
    const left = at - current;
    onTick(secondsUntil(at, current));
    // The rounded-up count drops when `left` crosses the next whole second.
    if (left > 0) timer = setTimeout(tick, left % 1000 || 1000);
  };
  tick();
  return () => {
    if (timer !== undefined) clearTimeout(timer);
    timer = undefined;
  };
}

export interface CompactionNotice {
  tone: "running" | "done" | "error";
  text: string;
  /** The Native's message of a failure. */
  detail?: string;
}

/** What the conversation pane says about the latest compaction; null when there is nothing to say. */
export function compactionNotice(compaction: SessionCompaction | undefined): CompactionNotice | null {
  switch (compaction?.state) {
    case "running":
      return { tone: "running", text: ACTIVITY_TERMS.compacting };
    case "ended":
      return { tone: "done", text: ACTIVITY_TERMS.compacted };
    case "failed": {
      const detail = compaction.message?.trim();
      return detail ? { tone: "error", text: ACTIVITY_TERMS.compactionFailed, detail } : { tone: "error", text: ACTIVITY_TERMS.compactionFailed };
    }
    default:
      return null;
  }
}

/** A run that only compacted the conversation because the user asked: it finished no task. */
export function manualCompactionRun(session: Pick<Session, "compaction">): boolean {
  const compaction = session.compaction;
  return compaction?.reason === "manual" && (compaction.state === "ended" || compaction.state === "failed");
}

/**
 * The root sessions running now, and those of `before` (the roots that ran at
 * the previous look) whose run has ended since and is announced. A sub-agent
 * finishing is part of its root's run; a run that only compacted the
 * conversation on request is not announced.
 */
export function finishedRuns(before: ReadonlySet<string> | null, sessions: Session[]): { running: Set<string>; finished: Session[] } {
  const forest = getSessionForest(sessions);
  const running = new Set(sessions.filter((s) => isRunningStatus(s.status) && forest.rootOf(s.key) === s.key).map((s) => s.key));
  const finished: Session[] = [];
  for (const key of before ?? []) {
    if (running.has(key)) continue;
    const done = sessions.find((s) => s.key === key);
    if (done && !manualCompactionRun(done)) finished.push(done);
  }
  return { running, finished };
}
