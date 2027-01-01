// The cards of a conversation that wait for an answer, and whether the reader
// has one of them in sight: it can be above or below what is shown, or in a
// row that is not drawn.
import type { AttentionItem, GeneratedSurfaceEntry } from "./types";

/** A card that waits for an answer. */
export interface AskedCard {
  /** That of its place in the conversation (requestPlace, surfacePlace). */
  id: string;
  /** A form is one that an agent drew. */
  kind: "permission" | "question" | "form";
  /** The message it stands at. Without one it stands below the conversation. */
  message?: string;
}

export const requestPlace = (item: Pick<AttentionItem, "id">) => `attention:${item.id}`;
export const surfacePlace = (entry: Pick<GeneratedSurfaceEntry, "id">) => `surface:${entry.id}`;

/** A form an agent drew, which it waits for. */
export const formWaits = (entry: Pick<GeneratedSurfaceEntry, "state">) => entry.state === "pending";

/** What waits for an answer in one conversation, the longest wait first. */
export function askedCards(requests: readonly AttentionItem[], surfaces: readonly GeneratedSurfaceEntry[], hasMessage: (id: string) => boolean): AskedCard[] {
  const cards: (AskedCard & { since: number })[] = requests.map((item) => ({
    id: requestPlace(item),
    kind: item.kind === "permission" ? "permission" : "question",
    // A request can come before the message that asks it, and waits below until then.
    message: item.message && hasMessage(item.message) ? item.message : undefined,
    since: item.since,
  }));
  for (const entry of surfaces) {
    if (formWaits(entry) && hasMessage(entry.message)) cards.push({ id: surfacePlace(entry), kind: "form", message: entry.message, since: entry.created });
  }
  return cards.sort((a, b) => a.since - b.since).map(({ since: _, ...card }) => card);
}

/** So much of a card has to be in the view: a strip of it says nothing. */
const STRIP = 48;
/** The least room between a card and the edge of the view. */
const EDGE = 12;

export type CardSights = ReturnType<typeof createCardSights>;

/** Follows the cards that are drawn in one conversation. */
export function createCardSights() {
  const cards = new Map<string, HTMLElement>();
  /** Undefined until the browser has told. */
  const seen = new Map<Element, boolean | undefined>();
  const listeners = new Set<() => void>();
  let observer: IntersectionObserver | undefined;
  const tell = () => listeners.forEach((listener) => listener());

  return {
    /** A card is drawn. What this returns says that it is gone. */
    place(id: string, card: HTMLElement): () => void {
      cards.set(id, card);
      seen.set(card, undefined);
      observer?.observe(card);
      tell();
      return () => {
        observer?.unobserve(card);
        seen.delete(card);
        if (cards.get(id) === card) cards.delete(id);
        tell();
      };
    },
    /** Whether one of these is in sight. Undefined while that is not known yet. */
    inSight(ids: readonly string[]): boolean | undefined {
      const sights = ids.map((id) => {
        const card = cards.get(id);
        return card ? seen.get(card) : false;
      });
      return sights.includes(true) ? true : sights.includes(undefined) ? undefined : false;
    },
    /** Puts a card into the middle of the view, and the focus on it. False when it is not drawn. */
    show(id: string, scroller: HTMLElement): boolean {
      const card = cards.get(id);
      if (!card) return false;
      const view = scroller.getBoundingClientRect();
      const box = card.getBoundingClientRect();
      // Of one that is larger than the view the beginning counts.
      scroller.scrollTop += box.top - view.top - Math.max(EDGE, (view.height - box.height) / 2);
      // Not on one of its buttons, which the next key would press.
      (card.firstElementChild as HTMLElement | null)?.focus({ preventScroll: true });
      return true;
    },
    /** The cards stand in this scroller, until what this returns is called. */
    watch(scroller: HTMLElement): () => void {
      const watching = new IntersectionObserver(
        (entries) => {
          for (const { target, isIntersecting } of entries) if (seen.has(target)) seen.set(target, isIntersecting);
          tell();
        },
        { root: scroller, rootMargin: `-${STRIP}px 0px` },
      );
      observer = watching;
      for (const card of cards.values()) watching.observe(card);
      return () => {
        watching.disconnect();
        if (observer === watching) observer = undefined;
      };
    },
    subscribe(listener: () => void): () => void {
      listeners.add(listener);
      return () => listeners.delete(listener);
    },
  };
}
