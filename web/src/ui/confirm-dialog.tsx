import { useState, type ComponentProps } from "react";
import { DialogActions, DialogText, Modal } from "./dialog";
import { Button, Input } from "./primitives";

export function ConfirmDialog({
  open,
  onOpenChange,
  title,
  description,
  confirmLabel = "확인",
  cancelLabel = "취소",
  danger = false,
  requireText,
  disabled = false,
  onConfirm,
  returnFocus,
}: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  title: string;
  description: string;
  confirmLabel?: string;
  cancelLabel?: string;
  danger?: boolean;
  requireText?: string;
  disabled?: boolean;
  onConfirm: () => Promise<void> | void;
  returnFocus?: ComponentProps<typeof Modal>["returnFocus"];
}) {
  const [typed, setTyped] = useState("");
  const [busy, setBusy] = useState(false);

  const canSubmit = !disabled && !busy && (!requireText || typed.trim() === requireText.trim());

  return (
    <Modal open={open} onOpenChange={(next) => { if (!busy) { setTyped(""); onOpenChange(next); } }} title={title} returnFocus={returnFocus}>
      <div className="space-y-4">
        <DialogText>{description}</DialogText>
        {requireText && (
          <div className="space-y-1.5">
            <p className="text-12 text-dim">
              계속하려면 <code className="px-1.5 py-0.5 rounded bg-panel2 border border-border text-text">{requireText}</code> 을(를) 입력하세요.
            </p>
            <Input
              value={typed}
              onChange={(e) => setTyped(e.target.value)}
              placeholder={requireText}
              autoFocus
            />
          </div>
        )}
        <DialogActions>
          <Button variant="ghost" disabled={busy} onClick={() => { setTyped(""); onOpenChange(false); }}>
            {cancelLabel}
          </Button>
          <Button
            variant={danger ? "danger" : "primary"}
            disabled={!canSubmit}
            onClick={async () => {
              setBusy(true);
              try {
                await onConfirm();
                setTyped("");
                onOpenChange(false);
              } finally {
                setBusy(false);
              }
            }}
          >
            {busy ? "처리 중…" : confirmLabel}
          </Button>
        </DialogActions>
      </div>
    </Modal>
  );
}
