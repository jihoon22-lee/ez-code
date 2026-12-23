// Schedules whose target is gone (schedule-attention-v1). The Daemon marks
// them in GET /api/schedules as soon as it can prove it: the session was
// deleted or moved, the workspace was unregistered or its folder is missing,
// or the Provider was deleted. They count with the requests that wait for the
// user's answer. Kept apart from lib/schedules.ts, like schedule-features.ts,
// so the header and the overview do not pull in the 예약 screen's helpers.
import type { ScheduleNotice } from "./wire.gen";

export type { ScheduleNotice };

/** A schedule whose target is gone, as the attention surfaces show it. */
export interface ScheduleNoticeItem {
  id: string;
  /** The schedule's name as the 예약 screen shows it. */
  name: string;
  project: string;
  workspace: string;
  session: string;
  enabled: boolean;
  notice: ScheduleNotice;
}

/** What the user can do about a notice. */
export const SCHEDULE_NOTICE_HINT = "대상을 되돌리거나, 예약을 편집해 다른 대상을 고르거나, 예약을 삭제하세요.";

/** A schedule's name: its title, the task it gives (`task`, when the page knows it), or the first line of its text. */
export function scheduleName(sc: { title: string; text: string; task?: string }, task?: { number: number; title: string }): string {
  if (sc.title.trim()) return sc.title.trim();
  if (sc.task) return task ? `#${task.number} ${task.title}` : "작업 맡기기";
  const line = sc.text.split(/\r?\n/).find((l) => l.trim())?.trim() ?? "";
  return line.length > 80 ? `${line.slice(0, 80)}…` : line;
}

function text(value: unknown): string {
  return typeof value === "string" ? value : "";
}

/** The schedules of a GET /api/schedules answer that carry a notice, in its order. */
export function scheduleNoticesOf(list: unknown): ScheduleNoticeItem[] {
  const rows = list && typeof list === "object" ? (list as { schedules?: unknown }).schedules : undefined;
  if (!Array.isArray(rows)) return [];
  const out: ScheduleNoticeItem[] = [];
  for (const row of rows) {
    if (!row || typeof row !== "object") continue;
    const sc = row as Record<string, unknown>;
    const attention = sc.attention as Record<string, unknown> | null | undefined;
    if (!attention || typeof attention !== "object" || !text(attention.message) || !text(sc.id)) continue;
    out.push({
      id: text(sc.id),
      name: scheduleName({ title: text(sc.title), text: text(sc.text), task: text(sc.task) }),
      project: text(sc.project),
      workspace: text(sc.workspace),
      session: text(sc.session),
      enabled: sc.enabled === true,
      notice: { code: text(attention.code), message: text(attention.message) },
    });
  }
  return out;
}
