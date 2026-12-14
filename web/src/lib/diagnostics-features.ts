// Feature tokens of the diagnostics screen, kept apart from lib/diagnostics.ts
// so the sidebar and the palette can check them without pulling the screen's
// helpers into the main bundle.

/** `GET /api/diagnostics`: without it there is no diagnostics screen at all. */
export const DIAGNOSTICS_FEATURE = "diagnostics-v1";
/** `GET`/`PUT /api/telemetry`: the experimental usage export. */
export const TELEMETRY_FEATURE = "telemetry-otlp-v1";
/** The export's second stage: a turn span, a response span and tool call spans (without it, one span per response). */
export const TELEMETRY_SPANS_FEATURE = "telemetry-otlp-v2";

export function hasDiagnostics(features: readonly string[]): boolean {
  return features.includes(DIAGNOSTICS_FEATURE);
}

export function hasTelemetry(features: readonly string[]): boolean {
  return features.includes(TELEMETRY_FEATURE);
}

export function hasTelemetrySpans(features: readonly string[]): boolean {
  return features.includes(TELEMETRY_SPANS_FEATURE);
}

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
