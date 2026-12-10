// The Web Push feature token, kept apart from lib/push.ts so the settings can
// check it without pulling the push client into the main bundle.

/** `GET /api/push` and the device routes: the Daemon sends Web Push notifications. */
export const PUSH_FEATURE = "push-v1";

export function hasPush(features: readonly string[]): boolean {
  return features.includes(PUSH_FEATURE);
}
