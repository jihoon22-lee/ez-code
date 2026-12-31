// Keyboard triage for the top permission card: Y = once, N = reject, S =
// "allow in this session", A = what is remembered. Where the card says all of
// what that is, A answers. Otherwise A only arms a confirmation in the card that
// names the scope, and the grant itself needs an explicit activation of the
// focused confirm button. Held keys (auto-repeat) never act.
import type { PermissionDecision } from "./contracts";

export const DECISION_KEYS: Record<PermissionDecision, string> = { access: "A", unknown: "A", always: "A", session: "S", once: "Y", reject: "N" };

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
 * Minimum time a question stands before a lasting answer to it is taken.
 * Anything faster is the same gesture continuing (a double-click, a held or
 * bounced key), not a second decision.
 */
export const ALWAYS_CONFIRM_DELAY_MS = 350;
