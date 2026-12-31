// The lists of sessions every view counts the same way: which sessions there
// are to look at, which group each is in, and what waits for the user.
import { useMemo } from "react";
import { hasSecondLine, type ProgressGroup } from "../lib/progress";
import { getSessionForest } from "../lib/session-forest";
import type { ListedSession } from "../lib/session-list";
import { attentionCount, useAppStore } from "./app-store";
import { useProgressStore } from "./progress";

/** The sessions the lists are about. What its agents do is part of a session's own progress. */
export function useActiveRoots(): ListedSession[] {
  const listed = useAppStore((s) => s.listed);
  return useMemo(() => getSessionForest(listed).roots.filter((s) => !s.archived), [listed]);
}

/** Its OpenCode has no to-do tool, which the card of the Provider can turn on: no plan will ever show. */
export function useLacksTodoTool(key: string): boolean {
  return useAppStore((s) => {
    const provider = s.providers.find((p) => p.id === s.sessionsByKey[key]?.provider);
    // The Daemon gives a reason once it knows what the running process has.
    return Boolean(provider?.protocol === "v2" && !provider.capabilities.todoTool && provider.capabilities.reasons.todoTool);
  });
}

const tallRows = new WeakMap<object, string>();

/** The sessions whose row has a second line. It is another set only when one gets or loses it. */
export function useTallRows(): ReadonlySet<string> {
  const keys = useProgressStore(({ places }) => {
    let keys = tallRows.get(places);
    if (keys === undefined) {
      keys = Object.keys(places).filter((key) => hasSecondLine(places[key])).sort().join("\n");
      tallRows.set(places, keys);
    }
    return keys;
  });
  return useMemo(() => new Set(keys.split("\n")), [keys]);
}

/** How many sessions each group has. */
export function useGroupCounts(): Record<ProgressGroup, number> {
  const roots = useActiveRoots();
  const places = useProgressStore((s) => s.places);
  return useMemo(() => {
    const counts = { reply: 0, failed: 0, working: 0, done: 0, waiting: 0 };
    for (const { key } of roots) {
      const place = places[key];
      if (place) counts[place.group]++;
    }
    return counts;
  }, [roots, places]);
}

/**
 * Sessions whose next request is a form an agent drew in the conversation.
 * It is answered there, so it is known from the session's progress, not from
 * the list of requests.
 */
export function useWaitingForms(): string[] {
  const roots = useActiveRoots();
  const places = useProgressStore((s) => s.places);
  return useMemo(() => roots.filter(({ key }) => places[key]?.form).map((r) => r.key), [roots, places]);
}

/** What the user has to answer: requests on their cards, schedules without a target, forms in a conversation. */
export function useRequests() {
  const attention = useAppStore((s) => s.attention);
  const notices = useAppStore((s) => s.scheduleNotices);
  const transfers = useAppStore((s) => s.transfers);
  const forms = useWaitingForms();
  return { attention, notices, transfers, forms, count: attention.length + transfers.length + notices.length + forms.length };
}

/** The number at "응답 필요", the same everywhere, for a view that shows only the number. */
export function useReplyCount(): number {
  return useAppStore(attentionCount) + useWaitingForms().length;
}
