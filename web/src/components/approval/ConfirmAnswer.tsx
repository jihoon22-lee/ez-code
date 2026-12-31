import { useEffect, useEffectEvent, useId, type RefObject } from "react";
import { useT } from "../../lib/use-t";
import { Button } from "../../ui/primitives";

/** What an answer would allow from then on. */
export interface Confirmation {
  text: string;
  scope: readonly string[];
}

/**
 * The second step of an answer that holds for later requests, in the place of
 * the buttons: how far it reaches, and the answer once more.
 */
export function ConfirmAnswer({ text, scope, answer, card, disabled, ready, hotkeys, onConfirm, onCancel }: Confirmation & {
  answer: string;
  /** Esc in there is meant for this and not for the dialog around it. */
  card: RefObject<HTMLElement | null>;
  disabled: boolean;
  /** Before that a click still belongs to the button that stood here. */
  ready: boolean;
  hotkeys: boolean;
  onConfirm: () => void;
  onCancel: () => void;
}) {
  const { t } = useT();
  const says = useId();
  // On window and before anything else: a surrounding dialog closes on Esc.
  const onKey = useEffectEvent((e: KeyboardEvent) => {
    if (e.key !== "Escape" || e.isComposing || !(e.target instanceof Node) || !card.current?.contains(e.target)) return;
    e.preventDefault();
    e.stopPropagation();
    onCancel();
  });
  useEffect(() => {
    const listen = (e: KeyboardEvent) => onKey(e);
    window.addEventListener("keydown", listen, true);
    return () => window.removeEventListener("keydown", listen, true);
  }, []);
  return (
    <div role="group" aria-label={t("approval.confirm", { answer })} className="space-y-2.5">
      <div id={says} className="space-y-1 text-13 leading-relaxed text-text break-keep [overflow-wrap:anywhere]">
        <p>{text}</p>
        {scope.map((line) => <code key={line} className="block font-mono whitespace-pre-wrap">{line}</code>)}
      </div>
      <div className="flex flex-wrap items-center gap-2">
        <Button
          size="32"
          variant="primary"
          autoFocus
          disabled={disabled}
          aria-describedby={says}
          aria-disabled={!ready || undefined}
          className="touch-hit aria-disabled:opacity-60"
          onClick={onConfirm}
        >
          {answer}
        </Button>
        <Button size="32" variant="ghost" disabled={disabled} className="touch-hit" onClick={onCancel}>
          {t("common.cancel")}
          {hotkeys && <kbd aria-hidden className="ml-1 hidden sm:inline font-mono text-12 opacity-70">Esc</kbd>}
        </Button>
      </div>
    </div>
  );
}
