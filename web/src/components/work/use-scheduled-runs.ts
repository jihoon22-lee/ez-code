// The runs of the schedules that are to come, for the days a calendar shows.
// The Daemon counts them by its own days; `zone` is its time zone.
import { useEffect, useMemo, useState } from "react";
import { browserZone, clockText, daemonZone, daemonZoneLabel, fetchSchedules, wallTime, zonesDiffer, type Schedule, type ZoneSpec } from "../../lib/schedules";
import { fetchCalendar, type ScheduleCalendar } from "../../lib/work";
import { streamBus } from "../../store/app-store";
import { useUI } from "../../store/ui-store";
import { refusalText } from "../../store/work-actions";

/** As the 예약 screen: the Daemon tells of a schedule that lost its target, not of every edit and run. */
const REFRESH_MS = 15_000;

export interface ScheduledRuns {
  days: ScheduleCalendar["days"];
  schedules: ReadonlyMap<string, Schedule>;
  /** `undefined` until it is known. */
  zone?: ZoneSpec;
  /** The name of the zone when its clock is not this browser's. */
  otherZone: string;
  /** Why the runs could not be read; what is shown may be old. */
  error: string;
  retry: () => void;
}

/** When a schedule runs first on a day, on the Daemon's clock. */
export function runTime(run: { at: number }, zone: ZoneSpec): string {
  const at = wallTime(run.at, zone);
  return clockText(at.hour * 60 + at.minute);
}

interface Read {
  calendar: ScheduleCalendar;
  schedules: Schedule[];
}

function sameRuns(a: Read, b: Read): boolean {
  const told = ({ calendar: { days, timezone, offset }, schedules }: Read) => JSON.stringify([days, timezone, offset, schedules]);
  return told(a) === told(b);
}

const NONE: ScheduleCalendar["days"] = [];

export function useScheduledRuns(from: string, to: string): ScheduledRuns {
  const [read, setRead] = useState<Read>();
  const [error, setError] = useState("");
  const [attempt, setAttempt] = useState(0);
  // A task can be scheduled in a dialog over the calendar: read again when it closes.
  const dialog = useUI((s) => s.workDialog === null);
  useEffect(() => {
    let abort = new AbortController();
    const load = () => {
      abort.abort();
      const mine = (abort = new AbortController());
      Promise.all([fetchCalendar(from, to, mine.signal), fetchSchedules(mine.signal)]).then(
        ([calendar, { schedules }]) => {
          if (mine.signal.aborted) return;
          // Mostly the same again; then nothing is drawn again.
          setRead((was) => (was && sameRuns(was, { calendar, schedules }) ? was : { calendar, schedules }));
          setError("");
        },
        (err) => {
          if (!mine.signal.aborted) setError(refusalText(err));
        },
      );
    };
    load();
    const timer = setInterval(() => document.visibilityState === "visible" && load(), REFRESH_MS);
    const stops = [streamBus.onSchedules(load), streamBus.onResync(load)];
    return () => {
      clearInterval(timer);
      for (const stop of stops) stop();
      abort.abort();
    };
  }, [from, to, attempt, dialog]);

  const calendar = read?.calendar;
  return useMemo(() => {
    const zone = calendar && daemonZone(calendar);
    return {
      days: calendar?.days ?? NONE,
      schedules: new Map(read?.schedules.map((sc) => [sc.id, sc])),
      zone,
      otherZone: zone && zonesDiffer(browserZone(), zone, calendar.now) ? daemonZoneLabel(zone) : "",
      error,
      retry: () => setAttempt((n) => n + 1),
    };
  }, [read, calendar, error]);
}

