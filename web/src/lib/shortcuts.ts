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
