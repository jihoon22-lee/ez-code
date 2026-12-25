import { startTransition, useEffect, useState } from "react";

const STEP = 12;

/**
 * Draw enough rows for the first screen and let it paint. The rest
 * follows in interruptible batches, so switching tabs or typing takes
 * priority. Add at most one batch per frame. A screen reader and page
 * search can still reach every row.
 */
export function useGrowing(total: number, first = STEP): number {
  const [shown, setShown] = useState(first);
  useEffect(() => {
    if (shown >= total) return;
    let timer: ReturnType<typeof setTimeout>;
    const frame = requestAnimationFrame(() => {
      timer = setTimeout(() => startTransition(() => setShown(shown + STEP)), 0);
    });
    return () => {
      cancelAnimationFrame(frame);
      clearTimeout(timer);
    };
  }, [shown, total]);
  return shown;
}
