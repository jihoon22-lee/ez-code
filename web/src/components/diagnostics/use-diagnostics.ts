import { useEffect, useState, useSyncExternalStore } from "react";
import { fetchDiagnostics, fetchTelemetrySettings } from "../../lib/diagnostics";
import {
  DiagnosticsLoader,
  pollDiagnostics,
  TelemetrySettingsLoader,
  type DiagnosticsSnapshot,
  type TelemetrySettingsSnapshot,
} from "../../lib/diagnostics-loader";

/** One loader for the page: the screen shows its last data at once when opened again. */
export const diagnosticsLoader = new DiagnosticsLoader((signal) => fetchDiagnostics(signal));

/** One loader for the export settings; the form reads it once when it opens. */
export const telemetrySettingsLoader = new TelemetrySettingsLoader((signal) => fetchTelemetrySettings(signal));

/** The stored export settings, read when the component mounts (not on the diagnostics poll). */
export function useTelemetrySettings(): TelemetrySettingsSnapshot {
  const snapshot = useSyncExternalStore(telemetrySettingsLoader.subscribe, telemetrySettingsLoader.getSnapshot, telemetrySettingsLoader.getSnapshot);
  useEffect(() => {
    void telemetrySettingsLoader.load();
    return () => telemetrySettingsLoader.stop();
  }, []);
  return snapshot;
}

/**
 * The diagnostics snapshot, polled while the screen is mounted (see
 * pollDiagnostics). `enabled` false (no diagnostics on this Daemon) polls nothing.
 */
export function useDiagnostics(enabled: boolean): DiagnosticsSnapshot {
  // The server snapshot is the current one too: a static render (the tests)
  // shows what the loader holds.
  const snapshot = useSyncExternalStore(diagnosticsLoader.subscribe, diagnosticsLoader.getSnapshot, diagnosticsLoader.getSnapshot);
  useEffect(() => {
    if (!enabled) return;
    return pollDiagnostics(diagnosticsLoader, document);
  }, [enabled]);
  return snapshot;
}

/** This browser's clock, advanced every `interval` ms while the page is visible (countdowns). */
export function useNow(interval = 1000): number {
  const [now, setNow] = useState(() => Date.now());
  useEffect(() => {
    const timer = window.setInterval(() => {
      if (document.visibilityState === "visible") setNow(Date.now());
    }, interval);
    return () => window.clearInterval(timer);
  }, [interval]);
  return now;
}
