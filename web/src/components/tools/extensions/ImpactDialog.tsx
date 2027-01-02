import { useCallback, useEffect, useRef, useState } from "react";
import type { ImpactItem } from "../../../lib/extensions";
import { DialogActions, Modal } from "../../../ui/dialog";
import { Button } from "../../../ui/primitives";
import { AffectedSessions } from "../../AffectedSessions";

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
      <div className="space-y-4">
        <AffectedSessions rows={pending?.affected ?? []} />
        <DialogActions>
          <Button variant="ghost" onClick={() => close(false)}>
            취소
          </Button>
          <Button variant="danger" onClick={() => close(true)}>
            {pending?.confirmLabel}
          </Button>
        </DialogActions>
      </div>
    </Modal>
  );

  return { ask, dialog };
}
