import { AlertCircle, CheckCircle2, Info, X } from "lucide-react";
import { useToasts } from "../store/toast-store";
import { cn } from "../lib/utils";

export function ToastHost() {
  const items = useToasts((s) => s.items);
  const dismiss = useToasts((s) => s.dismiss);
  if (items.length === 0) return null;

  return (
    <div
      aria-live="polite"
      data-toast-host
      // On a phone the bottom holds the navigation and the composer, whose height
      // changes as the user types: toasts sit at the top instead, under the
      // header and the line above the conversation, 44px each, which stay
      // usable. From the desktop width up they stay in the bottom right corner.
      className="fixed top-[calc(88px+0.5rem)] left-4 right-4 md:left-auto md:top-auto md:bottom-4 z-[60] flex flex-col gap-2 max-w-sm md:w-[calc(100vw-32px)] mx-auto md:mx-0 pointer-events-none"
    >
      {items.map((t) => (
        <div
          key={t.id}
          className={cn(
            "pointer-events-auto flex items-start gap-2.5 px-3 py-2.5 rounded-lg border shadow-xl text-[12.5px] bg-panel",
            t.kind === "error" && "border-danger/50 text-danger",
            t.kind === "success" && "border-success/50 text-success",
            t.kind === "info" && "border-border2 text-text",
          )}
        >
          <span className="mt-0.5 shrink-0">
            {t.kind === "error" ? (
              <AlertCircle size={15} />
            ) : t.kind === "success" ? (
              <CheckCircle2 size={15} />
            ) : (
              <Info size={15} className="text-accent" />
            )}
          </span>
          <div className="min-w-0 flex-1">
            <div className="font-medium text-text">{t.title}</div>
            {t.detail && <div className="text-[12px] text-dim mt-0.5 break-words">{t.detail}</div>}
            {t.action && (
              <button
                type="button"
                onClick={() => {
                  t.action?.run();
                  dismiss(t.id);
                }}
                className="mt-1.5 text-[12px] font-medium text-accent hover:underline cursor-pointer"
              >
                {t.action.label}
              </button>
            )}
          </div>
          <button
            type="button"
            aria-label="알림 닫기"
            onClick={() => dismiss(t.id)}
            className="touch-hit text-dim hover:text-text cursor-pointer p-0.5"
          >
            <X size={13} />
          </button>
        </div>
      ))}
    </div>
  );
}
