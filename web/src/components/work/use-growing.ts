import { useEffect, useState } from "react";

const STEP = 12;

/**
 * How many of `total` rows to draw now. Hundreds at once would hold the page
 * for a moment: the first ones fill the screen and the rest follows a few at a
 * time. All of them are there in the end, so searching the page and a screen
 * reader find each.
 */
export function useGrowing(total: number): number {
  const [shown, setShown] = useState(STEP);
  useEffect(() => {
    if (shown === Infinity) return;
    const timer = setTimeout(() => setShown(shown + STEP >= total ? Infinity : shown + STEP), 0);
    return () => clearTimeout(timer);
  }, [shown, total]);
  return shown;
}
