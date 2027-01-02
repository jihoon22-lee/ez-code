import { useLayoutEffect, useRef, useState } from "react";
import { api, ApiError } from "../../lib/api";
import type { AttentionReplyBody } from "../../lib/contracts";
import type { AttentionItem } from "../../lib/types";
import { useT } from "../../lib/use-t";
import { useAppStore } from "../../store/app-store";
import { toast } from "../../store/toast-store";
import { focusAfter } from "./focus-after";

/**
 * Sends the user's answer to a request. While one is on its way no other goes
 * out, and the requests are read again after it, whatever became of it.
 */
export function useAttentionReply(item: Pick<AttentionItem, "session" | "kind" | "id">) {
  const { t } = useT();
  const refresh = useAppStore((s) => s.refreshAttention);
  const [busy, setBusy] = useState(false);
  const sending = useRef(false);
  // What the answer was given with: a button that takes no press meanwhile loses the focus.
  const pressed = useRef<Element | null>(null);
  useLayoutEffect(() => () => focusAfter(pressed.current ?? document.activeElement), []);
  // A card that is still there after the answer can be answered again.
  useLayoutEffect(() => {
    if (busy) return;
    const button = pressed.current;
    pressed.current = null;
    if (button instanceof HTMLElement && document.activeElement === document.body) button.focus({ preventScroll: true });
  }, [busy]);

  async function reply(body: AttentionReplyBody, onTaken?: () => void) {
    if (sending.current) return;
    sending.current = true;
    pressed.current = document.activeElement;
    setBusy(true);
    try {
      await api(
        `/api/sessions/${encodeURIComponent(item.session)}/attention/${encodeURIComponent(item.kind)}/${encodeURIComponent(item.id)}`,
        { method: "POST", body },
      );
      onTaken?.();
    } catch (err) {
      const unsaved = err instanceof ApiError && err.code === "access-unsaved";
      toast(t(unsaved ? "approval.unsaved" : "approval.failed"), "error", err instanceof ApiError ? err.message : undefined);
    }
    try {
      await refresh();
    } finally {
      sending.current = false;
      setBusy(false);
    }
  }

  return { busy, reply };
}
