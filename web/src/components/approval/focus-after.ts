import { focusPlace } from "../../ui/focus-place";

const CARD = "[data-approval-card], [data-question-card]";

/**
 * Who answers with the keyboard, or listens to the screen, goes on from where
 * the card was. To be called while it is still there, with what has the focus:
 * when the card has gone and nothing else took the focus, that goes to the card
 * below, else to the one above, else to the reply the card stood in or to the
 * screen.
 */
export function focusAfter(focused: Element | null) {
  const card = focused?.closest(CARD);
  if (!card) return;
  const list = card.closest("[data-conversation-history], [role=dialog], [role=main]");
  const cards = [...(list?.querySelectorAll(CARD) ?? [])];
  const at = cards.indexOf(card);
  const reply = card.closest("article") ?? [...(list?.querySelectorAll("[data-conversation-history] article") ?? [])].at(-1);
  const places = [...cards.slice(at + 1), ...cards.slice(0, at).reverse(), reply, list];
  requestAnimationFrame(() => {
    const place = places.find((el) => el?.isConnected);
    if (document.activeElement === document.body && place instanceof HTMLElement) focusPlace(place);
  });
}
