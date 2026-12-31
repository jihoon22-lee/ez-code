import { useEffect, useEffectEvent, useState, type RefObject } from "react";
import { ALWAYS_CONFIRM_DELAY_MS } from "../../lib/permission-hotkeys";

/**
 * Whether a key was pressed for a card: not in a field, and not in a dialog or
 * a menu that lies over the card.
 */
export function pressedFor(card: HTMLElement | null, target: EventTarget | null): boolean {
  if (!(target instanceof HTMLElement)) return true;
  if (["INPUT", "TEXTAREA", "SELECT"].includes(target.tagName) || target.isContentEditable) return false;
  const over = target.closest("[role=dialog],[role=alertdialog],[role=menu],[role=listbox]");
  return !over || over.contains(card);
}

/** Gives the keys that are pressed for a card to `press`, while it has the shortcuts. */
export function useApprovalKeys(enabled: boolean, card: RefObject<HTMLElement | null>, press: (e: KeyboardEvent) => void) {
  const onKey = useEffectEvent((e: KeyboardEvent) => {
    if (pressedFor(card.current, e.target)) press(e);
  });
  useEffect(() => {
    if (!enabled) return;
    const listen = (e: KeyboardEvent) => onKey(e);
    window.addEventListener("keydown", listen);
    return () => window.removeEventListener("keydown", listen);
  }, [enabled]);
}

/**
 * Whether what `id` names has been on the screen long enough for an answer to
 * be one to it. A key or a click for what stood in its place comes right after.
 */
export function useSettled(id: string): boolean {
  const [settled, setSettled] = useState<string>();
  useEffect(() => {
    const timer = window.setTimeout(() => setSettled(id), ALWAYS_CONFIRM_DELAY_MS);
    return () => window.clearTimeout(timer);
  }, [id]);
  return settled === id;
}
