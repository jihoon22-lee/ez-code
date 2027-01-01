import { ChevronDown } from "lucide-react";
import { useEffect, useState } from "react";
import { cn } from "../../lib/utils";
import { ActionMenu, type MenuNode } from "../../ui/action-menu";

export type RunningSendMode = "queue" | "steer";

/** What becomes of a message that is sent while the agent works. The button, its menu and the text field say the same. */
export const SEND_MODES: Record<RunningSendMode, { label: string; says: string; field: string }> = {
  queue: { label: "대기", says: "지금 하는 일이 끝나면 전달합니다.", field: "이어서 지시하세요. 지금 하는 일이 끝나면 전달합니다." },
  steer: { label: "지금 전달", says: "지금 하는 일에 바로 전달합니다.", field: "지금 하는 일에 바로 전달합니다." },
};

/** How long the button keeps the look of a run that is over. */
const LINGERS_MS = 800;

/** True for a moment longer than `busy`, and for as long as something `holds` it. */
function useLingering(busy: boolean, holds: boolean): boolean {
  const [held, setHeld] = useState(busy);
  useEffect(() => {
    if (busy) setHeld(true);
    if (busy || holds) return;
    const timer = window.setTimeout(() => setHeld(false), LINGERS_MS);
    return () => window.clearTimeout(timer);
  }, [busy, holds]);
  return busy || held;
}

/**
 * Sends the message. While the agent works it says when that reaches the
 * agent, and the arrow beside it changes that. When a run ends the arrow stays
 * for a moment: a press that was meant for it must not send the message.
 */
export function SendButton({ busy, mode, noSteering, disabled, onMode, onSend }: {
  busy: boolean;
  /** What is chosen for a message during the work. */
  mode: RunningSendMode;
  /** Why the agent hears nothing while it works. */
  noSteering?: string;
  disabled: boolean;
  onMode: (mode: RunningSendMode) => void;
  onSend: () => void;
}) {
  const [open, setOpen] = useState(false);
  const splits = useLingering(busy, open);
  const { label, says } = SEND_MODES[mode];
  const look = disabled ? "border-border text-dim" : "border-transparent bg-accent text-accent-fg";
  const items: MenuNode[] = (["queue", "steer"] as const).map((id) => {
    const reason = id === "steer" ? noSteering : undefined;
    return {
      id: `send-${id}`,
      label: SEND_MODES[id].label,
      detail: reason ? undefined : SEND_MODES[id].says,
      current: id === mode,
      disabled: Boolean(reason),
      reason,
      onSelect: () => onMode(id),
    };
  });
  return (
    <div className="flex shrink-0 min-w-[76px] max-md:min-w-[90px] pointer-coarse:min-w-[90px]">
      <button
        type="button"
        disabled={disabled}
        onClick={onSend}
        aria-label={splits ? `메시지 보내기, ${label}` : "메시지 보내기"}
        title={splits ? `${says} (Enter)` : "보내기 (Enter)"}
        className={cn(
          "touch-hit flex-1 h-32px inline-flex items-center justify-center border text-13 font-medium whitespace-nowrap cursor-pointer disabled:cursor-not-allowed",
          look,
          !disabled && "hover:opacity-90",
          splits ? "rounded-l-md border-r-0 pl-2.5 pr-1.5" : "rounded-md px-3",
        )}
      >
        {splits ? label : "보내기"}
      </button>
      {splits && (
        <ActionMenu
          header="실행 중에 보내는 방식"
          items={items}
          onOpenChange={setOpen}
          trigger={
            <button
              type="button"
              aria-label={`보내는 방식: ${label}`}
              title="보내는 방식"
              className={cn(
                "touch-hit h-32px w-8 max-md:w-[44px] pointer-coarse:w-[44px] shrink-0 inline-flex items-center justify-center rounded-r-md border border-l-0 cursor-pointer",
                look,
                disabled ? "hover:text-text hover:bg-panel2 data-[state=open]:bg-panel2" : "hover:opacity-90",
              )}
            >
              <ChevronDown size={14} />
            </button>
          }
        />
      )}
    </div>
  );
}
