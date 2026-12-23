// The times in a session's progress are the Daemon's. Its clock and the
// browser's can differ (a WSL clock stands still while the computer sleeps),
// which would make every running time wrong by as much. Each whole state says
// what time it is there.

let ahead = 0;

/** The Daemon's time in an answer that has just arrived. */
export function daemonTimeIs(now: number, here = Date.now()) {
  ahead = now - here;
}

/** The time on the Daemon's clock. */
export function daemonNow(here = Date.now()): number {
  return here + ahead;
}
