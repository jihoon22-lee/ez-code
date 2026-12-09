// The terminal's font. xterm measures one cell from the font the moment it
// opens and sizes every glyph slot from it. The bundled JetBrains Mono is a web
// font that the browser fetches on first use, so a measurement taken before it
// arrives uses a wider fallback and every letter ends up in a slot too wide for
// it (letter-spaced text, Korean spread out). Hence: resolve the real family
// from the CSS variable, wait for the face, and measure again if one finishes
// loading later.

export const TERMINAL_FONT_SIZE = 12.5;

const DEFAULT_FAMILY = '"JetBrains Mono Variable", "JetBrains Mono", ui-monospace, SFMono-Regular, Menlo, Consolas, monospace';

/** The concrete font-family list behind `--font-mono` (xterm cannot resolve `var()` itself). */
export function terminalFontFamily(root: Element = document.documentElement): string {
  const value = getComputedStyle(root).getPropertyValue("--font-mono").trim();
  return value || DEFAULT_FAMILY;
}

/** The first family of a font-family list, as CSS accepts it in the `font` shorthand. */
export function primaryFamily(list: string): string {
  const first = list.split(",")[0]?.trim() ?? "";
  return first || "monospace";
}

/**
 * Resolves once the terminal's primary face (the Latin subset it draws prompts
 * and file names with) is usable, or after `timeoutMs`. An already loaded face
 * resolves on the next microtask, so there is no delay or layout jump for it.
 */
export async function ensureTerminalFont(family: string, timeoutMs = 2500): Promise<void> {
  if (typeof document === "undefined" || !document.fonts?.load) return;
  const primary = primaryFamily(family);
  const font = `${TERMINAL_FONT_SIZE}px ${primary}`;
  try {
    if (document.fonts.check(font, "M0~/")) return;
    await Promise.race([document.fonts.load(font, "M0~/"), new Promise<void>((resolve) => window.setTimeout(resolve, timeoutMs))]);
  } catch {
    /* a failed font load leaves the fallback, which still measures consistently */
  }
}
