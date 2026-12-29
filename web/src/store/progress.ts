// What each session is at, as the Daemon tells it: the `progress` events of the
// stream and the `progress` of a whole state.
//
// A store of its own. With twenty sessions at work it changes many times a
// second, and only what shows the one session may draw again. `places` says
// which group each session belongs to and where in it. It is a new object only
// when that changes for one of them, so a list can be made from it.
import { useMemo } from "react";
import { create } from "zustand";
import { groupsOf, IDLE, placeOf, unprepared, type ProgressPlace } from "../lib/progress";
import type { ProgressSummary } from "../lib/types";
import { keepsSessionState } from "./session-lifecycle";

type Summaries = Readonly<Record<string, ProgressSummary>>;
type Places = Readonly<Record<string, ProgressPlace>>;

export const useProgressStore = create<{ summaries: Summaries; places: Places }>(() => ({ summaries: {}, places: {} }));

// An end the user is looking at is no news. Who can tell that says so here
// (progress-seen.ts), and then the session never shows as one to look at.
let looking: (key: string, ended: number) => boolean = () => false;

export function endsAreSeenWhen(check: typeof looking) {
  looking = check;
}

/** An end that is told until the user has looked at it. A preparation that failed stays until they decide. */
export function isNews(summary: ProgressSummary): boolean {
  return summary.state === "done" || (summary.state === "failed" && !unprepared(summary));
}

function read(key: string, summary: ProgressSummary): ProgressSummary {
  return isNews(summary) && looking(key, summary.ended ?? 0) ? { ...summary, state: "idle" } : summary;
}

function samePlace(a: ProgressPlace | undefined, b: ProgressPlace | undefined): boolean {
  return a?.group === b?.group && a?.at === b?.at && a?.form === b?.form && a?.unconfirmed === b?.unconfirmed;
}

function sameSummary(a: ProgressSummary | undefined, b: ProgressSummary): boolean {
  if (a === b) return true;
  if (!a) return false;
  if (
    a.state !== b.state ||
    a.since !== b.since ||
    a.started !== b.started ||
    a.ended !== b.ended ||
    a.outcome !== b.outcome ||
    a.signal !== b.signal ||
    a.phase !== b.phase ||
    a.tools !== b.tools ||
    a.calls !== b.calls ||
    a.files !== b.files ||
    a.repeat !== b.repeat ||
    a.jobs !== b.jobs ||
    a.queued !== b.queued ||
    a.asks !== b.asks ||
    a.limit !== b.limit
  ) {
    return false;
  }
  if (
    a.plan?.done !== b.plan?.done ||
    a.plan?.total !== b.plan?.total ||
    a.plan?.current !== b.plan?.current ||
    a.plan?.next !== b.plan?.next
  ) {
    return false;
  }
  if (
    a.tool?.name !== b.tool?.name ||
    a.tool?.kind !== b.tool?.kind ||
    a.tool?.target !== b.tool?.target ||
    a.tool?.started !== b.tool?.started
  ) {
    return false;
  }
  if (
    a.agents?.running !== b.agents?.running ||
    a.agents?.waiting !== b.agents?.waiting ||
    a.agents?.failed !== b.agents?.failed ||
    a.agents?.done !== b.agents?.done
  ) {
    return false;
  }
  if (
    a.ask?.kind !== b.ask?.kind ||
    a.ask?.text !== b.ask?.text ||
    a.ask?.since !== b.ask?.since ||
    a.ask?.agent !== b.ask?.agent
  ) {
    return false;
  }
  if (
    a.wait?.kind !== b.wait?.kind ||
    a.wait?.until !== b.wait?.until ||
    a.wait?.attempt !== b.wait?.attempt ||
    a.wait?.text !== b.wait?.text
  ) {
    return false;
  }
  if (
    a.note?.level !== b.note?.level ||
    a.note?.text !== b.note?.text ||
    a.note?.at !== b.note?.at
  ) {
    return false;
  }
  return true;
}

/** The Daemon told what one session is at. */
export function progressArrived(key: string, told: ProgressSummary) {
  const summary = read(key, told);
  useProgressStore.setState((state) => {
    const { summaries } = state;
    let { places } = state;
    const was = summaries[key];
    if (sameSummary(was, summary)) return state;
    const place = placeOf(summary);
    if (!samePlace(places[key], place)) {
      places = { ...places };
      if (place) (places as Record<string, ProgressPlace>)[key] = place;
      else delete (places as Record<string, ProgressPlace>)[key];
    }
    return { summaries: { ...summaries, [key]: summary }, places };
  });
}

/** A whole state arrived. What it says again keeps its identity, so nothing draws again for it. */
export function progressReplaced(all: Summaries) {
  const before = useProgressStore.getState();
  const summaries: Record<string, ProgressSummary> = {};
  const places: Record<string, ProgressPlace> = {};
  let changed = Object.keys(all).length !== Object.keys(before.summaries).length;
  let moved = false;
  for (const [key, told] of Object.entries(all)) {
    const was = before.summaries[key];
    const summary = read(key, told);
    summaries[key] = sameSummary(was, summary) ? was : summary;
    changed ||= summaries[key] !== was;
    const place = placeOf(summary);
    moved ||= !samePlace(before.places[key], place);
    if (place) places[key] = place;
  }
  moved ||= Object.keys(places).length !== Object.keys(before.places).length;
  if (changed || moved) useProgressStore.setState({ summaries, places: moved ? places : before.places });
}

/** The user has looked at how the sessions ended. */
export function progressSeen(keys: Iterable<string>) {
  for (const key of keys) {
    const summary = useProgressStore.getState().summaries[key];
    if (summary && isNews(summary)) progressArrived(key, { ...summary, state: "idle" });
  }
}

function forget(key: string) {
  useProgressStore.setState(({ summaries, places }) => {
    const { [key]: _summary, ...rest } = summaries;
    const { [key]: place, ...others } = places;
    return { summaries: rest, places: place ? others : places };
  });
}

keepsSessionState({ name: "progress", drop: forget, sessions: () => Object.keys(useProgressStore.getState().summaries) });

export function progressOf(key: string): ProgressSummary {
  return useProgressStore.getState().summaries[key] ?? IDLE;
}

export function useProgress(key: string): ProgressSummary {
  return useProgressStore((s) => s.summaries[key]) ?? IDLE;
}

/** `sessions` in the groups of the overview. */
export function useProgressGroups<T extends { key: string }>(sessions: readonly T[]) {
  const places = useProgressStore((s) => s.places);
  return useMemo(() => groupsOf(sessions, places), [sessions, places]);
}
