// Shortcut labels. Every key hint the app shows goes through here, so a Mac
// reads "⌘\" and everything else "Ctrl+\" (the app's handlers accept both).

export function isApplePlatform(platform?: string): boolean {
  const p = platform ?? (typeof navigator === "undefined" ? "" : (navigator.platform || navigator.userAgent || ""));
  return /Mac|iPhone|iPad|iPod/i.test(p);
}

/** "⌘K" on Apple platforms, "Ctrl+K" elsewhere. */
export function shortcutLabel(key: string, platform?: string): string {
  return isApplePlatform(platform) ? `⌘${key}` : `Ctrl+${key}`;
}

/** The modifier-click hint: "⌘클릭" or "Ctrl+클릭". */
export function clickShortcutLabel(platform?: string): string {
  return isApplePlatform(platform) ? "⌘클릭" : "Ctrl+클릭";
}

/**
 * True for a key pressed while an IME composes text (Korean, Japanese,
 * Chinese). Enter then commits the syllable and must not send or submit.
 * Safari reports that Enter with isComposing false but keyCode 229, so both
 * are checked; React's synthetic event carries the flag on nativeEvent.
 */
export function isImeEnter(e: { isComposing?: boolean; keyCode?: number; nativeEvent?: { isComposing?: boolean } }): boolean {
  return Boolean(e.isComposing || e.nativeEvent?.isComposing || e.keyCode === 229);
}
