// Keyboard triage for the top permission card: Y = once, N = reject, S =
// "allow in this session", A = what is remembered. On a card about another
// Project, or about a command whose folders nobody can tell, the card says what
// that is and A answers. "Always" is saved by the Provider, so there A only
// arms an inline confirmation that names the saved scope, and the grant itself
// needs an explicit activation of the focused confirm button. Held keys
// (auto-repeat) never act.

export interface HotkeyEvent {
  key: string;
  repeat?: boolean;
  metaKey?: boolean;
  ctrlKey?: boolean;
  altKey?: boolean;
  isComposing?: boolean;
  /** 229 while an input method is composing, on browsers that do not set isComposing. */
  keyCode?: number;
}

export type HotkeyAction =
  | { kind: "reply"; decision: "access" | "unknown" | "once" | "session" | "reject" }
  | { kind: "arm-always" }
  | { kind: "cancel-always" };

export function permissionHotkey(
  e: HotkeyEvent,
  decisions: readonly string[],
  alwaysArmed: boolean,
): HotkeyAction | null {
  if (e.metaKey || e.ctrlKey || e.altKey || e.isComposing || e.keyCode === 229) return null;
  if (alwaysArmed) return e.key === "Escape" ? { kind: "cancel-always" } : null;
  if (e.repeat) return null;
  const key = e.key.toLowerCase();
  if (key === "y" && decisions.includes("once")) return { kind: "reply", decision: "once" };
  if (key === "a") {
    const remembered = (["access", "unknown"] as const).find((d) => decisions.includes(d));
    if (remembered) return { kind: "reply", decision: remembered };
    return decisions.includes("always") ? { kind: "arm-always" } : null;
  }
  if (key === "s" && decisions.includes("session")) return { kind: "reply", decision: "session" };
  if (key === "n" && decisions.includes("reject")) return { kind: "reply", decision: "reject" };
  return null;
}

/** The patterns an "always" grant saves: the save scope, else the request's resources. */
export function alwaysScope(item: { saveResources?: string[]; resources?: string[] }): string[] {
  if (item.saveResources && item.saveResources.length > 0) return item.saveResources;
  return item.resources ?? [];
}

/**
 * Minimum time between arming "always" and granting it. Anything faster is
 * the same gesture continuing (a double-click, a held or bounced key), not a
 * second decision.
 */
export const ALWAYS_CONFIRM_DELAY_MS = 350;

/** Whether an activation of the confirm button may grant "always". */
export function alwaysGrantAllowed(sinceArmedMs: number, repeat = false): boolean {
  return !repeat && sinceArmedMs >= ALWAYS_CONFIRM_DELAY_MS;
}
