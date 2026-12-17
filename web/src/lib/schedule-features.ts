// The scheduled-prompt feature tokens, kept apart from lib/schedules.ts so the
// store can check them without pulling the screen's helpers into the main
// bundle. The scheduled prompts themselves (schedule-v1) are not checked: the
// Gateway requires them of its Daemon.

/**
 * GET /api/schedules marks a schedule whose target is gone (`attention`), and
 * the Daemon sends a `schedules` event when the marks change.
 */
export const SCHEDULE_ATTENTION_FEATURE = "schedule-attention-v1";

export function hasScheduleNotices(features: readonly string[]): boolean {
  return features.includes(SCHEDULE_ATTENTION_FEATURE);
}
