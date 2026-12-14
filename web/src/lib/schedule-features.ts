// The scheduled-prompt feature token, kept apart from lib/schedules.ts so the
// sidebar, the palette and the session menu can check it without pulling the
// screen's helpers into the main bundle.

/** `GET`/`POST /api/schedules` and the schedule routes: the Daemon runs scheduled prompts. */
export const SCHEDULE_FEATURE = "schedule-v1";

export function hasSchedules(features: readonly string[]): boolean {
  return features.includes(SCHEDULE_FEATURE);
}

/**
 * GET /api/schedules marks a schedule whose target is gone (`attention`), and
 * the Daemon sends a `schedules` event when the marks change.
 */
export const SCHEDULE_ATTENTION_FEATURE = "schedule-attention-v1";

export function hasScheduleNotices(features: readonly string[]): boolean {
  return features.includes(SCHEDULE_ATTENTION_FEATURE);
}
