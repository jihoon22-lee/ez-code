// Feature tokens of the diagnostics screen's newer parts, kept apart from
// lib/diagnostics.ts so they can be checked without pulling the screen's
// helpers into the main bundle. The screen itself and the usage export
// (diagnostics-v1, telemetry-otlp-v1 and v2) are not checked: the Gateway
// requires them of its Daemon.

/** The `store` part of GET /api/diagnostics and the backup requests under /api/diagnostics/store. */
export const STORE_STATUS_FEATURE = "store-status-v1";

export function hasStoreStatus(features: readonly string[]): boolean {
  return features.includes(STORE_STATUS_FEATURE);
}

/** The `nativeEvents` part of GET /api/diagnostics: each Provider's Native events counted by type. */
export const NATIVE_EVENT_COUNTS_FEATURE = "native-event-counts-v1";

export function hasNativeEventCounts(features: readonly string[]): boolean {
  return features.includes(NATIVE_EVENT_COUNTS_FEATURE);
}
