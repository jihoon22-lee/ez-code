import { useCallback, useEffect, useRef, useState } from "react";
import type { ImpactItem } from "../../../lib/extensions";
import { Modal } from "../../../ui/dialog";
import { Button } from "../../../ui/primitives";

interface Pending {
  title: string;
  description: string;
  confirmLabel: string;
  affected: ImpactItem[];
}

/** Promise-based confirmation listing the sessions an action would affect. */
export function useImpactDialog() {
  const [pending, setPending] = useState<Pending | null>(null);
  const resolver = useRef<((ok: boolean) => void) | null>(null);

  const live = useRef(true);
  useEffect(() => {
    live.current = true;
    return () => {
      live.current = false;
      resolver.current?.(false);
      resolver.current = null;
    };
  }, []);

  const ask = useCallback((title: string, description: string, confirmLabel: string) => {
    return (affected: ImpactItem[]) =>
      new Promise<boolean>((resolve) => {
        if (!live.current) return resolve(false);
        // A second question settles the first as declined instead of leaving it hanging.
        resolver.current?.(false);
        resolver.current = resolve;
        setPending({ title, description, confirmLabel, affected });
      });
  }, []);

  const close = (ok: boolean) => {
    resolver.current?.(ok);
    resolver.current = null;
    setPending(null);
  };

  const dialog = (
    <Modal open={pending !== null} onOpenChange={(open) => !open && close(false)} title={pending?.title ?? ""} description={pending?.description}>
      <AffectedSessions rows={pending?.affected ?? []} />
      <div className="mt-4 flex justify-end gap-2">
        <Button variant="ghost" onClick={() => close(false)}>
          취소
        </Button>
        <Button variant="danger" onClick={() => close(true)}>
          {pending?.confirmLabel}
        </Button>
      </div>
    </Modal>
  );

  return { ask, dialog };
}

export function AffectedSessions({ rows }: { rows: ImpactItem[] }) {
  return (
    <ul className="space-y-1.5" aria-label="영향을 받는 세션">
      {rows.map((item, i) => (
        <li key={`${item.key ?? item.title}-${i}`} className="flex items-start justify-between gap-3 rounded-md border border-border bg-panel2/60 px-2.5 py-2">
          <span className="min-w-0">
            <span className="block truncate text-[12.5px] font-medium text-text">{item.title || "세션"}</span>
            {item.project && <span className="block truncate text-[12px] text-faint">{item.project}</span>}
          </span>
          <span className="shrink-0 text-[12px] text-warning">{item.reason}</span>
        </li>
      ))}
    </ul>
  );
}
