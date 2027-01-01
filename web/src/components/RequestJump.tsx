// The way to a card that waits for an answer, while none of the conversation's
// is in sight.
import { createContext, useCallback, useContext, useEffect, useState, useSyncExternalStore, type ReactNode } from "react";
import type { AskedCard, CardSights } from "../lib/card-sights";
import type { Session } from "../lib/types";
import { useAppStore } from "../store/app-store";
import { useProgress } from "../store/progress";
import { useUI } from "../store/ui-store";
import { CountBadge } from "../ui/primitives";

/** Given by the conversation its cards stand in. The same card elsewhere is not followed. */
export const CardSightsContext = createContext<CardSights | undefined>(undefined);

/** Where a card that waits for an answer stands in the conversation. */
export function CardPlace({ id, children }: { id: string; children: ReactNode }) {
  const sights = useContext(CardSightsContext);
  const place = useCallback((card: HTMLDivElement | null) => (card ? sights?.place(id, card) : undefined), [sights, id]);
  return <div ref={place}>{children}</div>;
}

const LABEL: Record<AskedCard["kind"], string> = {
  permission: "승인 요청으로 이동",
  question: "질문으로 이동",
  form: "입력 양식으로 이동",
};

/** A card that is drawn, measured and scrolled to in one go is out of sight for a frame or two. */
const SETTLES_MS = 150;

export function RequestJump({ session, cards, sights, go }: {
  session: Pick<Session, "key" | "provider">;
  /** What waits in this conversation, the longest wait first. */
  cards: readonly AskedCard[];
  sights: CardSights;
  go: (card: AskedCard) => void;
}) {
  const inSight = useSyncExternalStore(sights.subscribe, () => sights.inSight(cards.map((card) => card.id)));
  // One of its agents asks: that is answered in the agent's conversation.
  const { ask, asks = 1 } = useProgress(session.key);
  const agent = ask?.agent ? `${session.provider}~${ask.agent}` : "";
  const hasAgent = useAppStore((s) => Boolean(s.sessionsByKey[agent]));

  const kind = cards.length ? cards[0].kind : hasAgent && ask && ask.kind !== "transfer" ? ask.kind : undefined;
  const away = kind !== undefined && (cards.length === 0 || inSight === false);
  const [settled, setSettled] = useState(false);
  useEffect(() => {
    if (!away) return;
    const timer = window.setTimeout(() => setSettled(true), SETTLES_MS);
    return () => {
      window.clearTimeout(timer);
      setSettled(false);
    };
  }, [away]);

  if (!away || !settled) return null;
  const count = cards.length || asks;
  return (
    <button
      type="button"
      data-request-jump={kind}
      onClick={() => (cards.length ? go(cards[0]) : useUI.getState().openSession(agent))}
      className="touch-hit inline-flex h-32px items-center gap-2 rounded-full border border-status-input/45 bg-panel px-3 text-13 text-text shadow-lg hover:bg-panel2 cursor-pointer whitespace-nowrap"
    >
      <span aria-hidden className="h-2 w-2 rounded-full bg-status-input" />
      {LABEL[kind]}
      {count > 1 && <CountBadge count={count} tone="input" />}
    </button>
  );
}
