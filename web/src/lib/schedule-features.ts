// The scheduled-prompt feature token, kept apart from lib/schedules.ts so the
// sidebar, the palette and the session menu can check it without pulling the
// screen's helpers into the main bundle.

/** `GET`/`POST /api/schedules` and the schedule routes: the Daemon runs scheduled prompts. */
export const SCHEDULE_FEATURE = "schedule-v1";

export function hasSchedules(features: readonly string[]): boolean {
  return features.includes(SCHEDULE_FEATURE);
}
