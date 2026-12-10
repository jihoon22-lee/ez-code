// Feature tokens of the diagnostics screen, kept apart from lib/diagnostics.ts
// so the sidebar and the palette can check them without pulling the screen's
// helpers into the main bundle.

/** `GET /api/diagnostics`: without it there is no diagnostics screen at all. */
export const DIAGNOSTICS_FEATURE = "diagnostics-v1";
/** `GET`/`PUT /api/telemetry`: the experimental usage export. */
export const TELEMETRY_FEATURE = "telemetry-otlp-v1";

export function hasDiagnostics(features: readonly string[]): boolean {
  return features.includes(DIAGNOSTICS_FEATURE);
}

export function hasTelemetry(features: readonly string[]): boolean {
  return features.includes(TELEMETRY_FEATURE);
}
