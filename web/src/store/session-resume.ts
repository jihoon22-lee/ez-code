// How a session stands with the usage limit of its account: whether it goes on
// by itself once that is over, and the message that is planned for it. The
// message is a schedule like any other (internal/ade/session_resume.go).
import { useCallback, useEffect, useSyncExternalStore } from "react";
import { api } from "../lib/api";
import { createKeyedQuery, type QueryState } from "../lib/keyed-query";
import { deleteSchedule } from "../lib/schedules";
import type { SessionResume } from "../lib/wire.gen";
import { streamBus } from "./app-store";
import { useProgress } from "./progress";

const path = (key: string) => `/api/sessions/${encodeURIComponent(key)}/resume`;

const resumes = createKeyedQuery<SessionResume>((key, signal) => api(path(key), { signal }));
streamBus.onResync(() => resumes.invalidateAll());

/** Read again whenever the session's progress says another end of the limit or another time to go on. */
export function useSessionResume(key: string): QueryState<SessionResume> {
  const subscribe = useCallback((listener: () => void) => resumes.subscribe(key, listener), [key]);
  const { limit, wait } = useProgress(key);
  const until = wait?.kind === "limit" ? wait.until : undefined;
  useEffect(() => {
    if (resumes.get(key).data) resumes.invalidate(key);
  }, [key, limit, until]);
  return useSyncExternalStore(subscribe, () => resumes.get(key));
}

async function step(key: string, change: () => Promise<unknown>) {
  try {
    await change();
  } finally {
    await resumes.reload(key);
  }
}

/** Has the session go on once, when the limit is over. */
export const resumeAfterLimit = (key: string) => step(key, () => api(path(key), { method: "POST", body: {} }));
export const resumeAlways = (key: string, auto: boolean) => step(key, () => api(path(key), { method: "PUT", body: { auto } }));
export const cancelResume = (key: string, schedule: string) => step(key, () => deleteSchedule(schedule));
