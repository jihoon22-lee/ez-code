// An answer that arrives late must not replace a newer one: a slow request
// for the previous workspace, or an earlier refresh, lands after the request
// that followed it. Only the newest request of a scope may apply its answer.

export function latestRequests(): { begin: () => number; isLatest: (request: number) => boolean } {
  let latest = 0;
  return { begin: () => ++latest, isLatest: (request) => request === latest };
}

/** The same, one counter per key (a session, a workspace). */
export function latestRequestsByKey(): { begin: (key: string) => number; isLatest: (key: string, request: number) => boolean } {
  const latest = new Map<string, number>();
  return {
    begin: (key) => {
      const next = (latest.get(key) ?? 0) + 1;
      latest.set(key, next);
      return next;
    },
    isLatest: (key, request) => latest.get(key) === request,
  };
}
