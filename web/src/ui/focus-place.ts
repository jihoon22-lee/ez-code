/**
 * Gives the focus to a part of the page that is not a control, for when the
 * control that had it is gone: the Tab key and a screen reader go on from
 * there, and an Enter that is still held down presses nothing.
 */
export function focusPlace(place: HTMLElement) {
  if (!place.hasAttribute("tabindex")) {
    // The Tab key passes it by.
    place.tabIndex = -1;
    // A ring around a whole reply or screen looks like a choice. The high-contrast theme has one all the same.
    place.style.outline = "none";
    place.addEventListener("blur", () => {
      place.removeAttribute("tabindex");
      place.style.outline = "";
    }, { once: true });
  }
  place.focus({ preventScroll: true });
}
