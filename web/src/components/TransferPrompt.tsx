// What a message takes along from other Projects needs the user's word. It is
// asked for right above the composer. The device the message was written on
// still holds it, so there the answer goes out with the message
// (store/pending-prompts.ts). Any other device can only allow or refuse it.
import { useEffect, useId, useState, type ReactNode } from "react";
import { api, ApiError } from "../lib/api";
import { formatBytes } from "../lib/conversation-actions";
import type { MessageKey } from "../lib/i18n";
import { transferParts, transfersPath, transferTitle, type TransferApproval, type TransferPart } from "../lib/project-boundary";
import type { Session } from "../lib/types";
import { useRead } from "../lib/use-read";
import { useT } from "../lib/use-t";
import { streamBus } from "../store/app-store";
import type { SendConsent, WaitingTransfer } from "../store/boundary-transfers";
import { usePendingPrompts } from "../store/pending-prompts";
import { toast } from "../store/toast-store";
import { useUI } from "../store/ui-store";
import { Button } from "../ui/primitives";
import { ApprovalNote } from "./approval/ApprovalCard";
import { useSettled } from "./approval/use-approval-keys";

interface Writer {
  session: Pick<Session, "key" | "project">;
  /** Sends the message, with the answer or to be asked anew, and reports whether it went out. Missing while nothing can be sent. */
  onSend?: (id: string, consent?: SendConsent) => Promise<boolean>;
  /** Puts the message back into the composer. */
  onCancel: (held: WaitingTransfer) => void;
}

// The answers stay in sight while what is asked about is longer than its room.
const ANSWERS = "sticky bottom-0 -mx-4 -mb-3.5 flex flex-wrap items-center gap-2 rounded-b-lg bg-bg px-4 pt-2 pb-3.5";

const failure = (err: unknown) => (err instanceof ApiError ? err.message : undefined);
const NONE: readonly WaitingTransfer[] = [];

function useTransferChanges(session: string, again: () => void) {
  useEffect(() => {
    const changed = streamBus.onBoundary((e) => { if (e.session === session) again(); });
    const synced = streamBus.onResync(again);
    return () => {
      changed();
      synced();
    };
  }, [again, session]);
}

/** The open questions of a session about what its messages take along. */
export function SessionTransfers({ session, onSend, onCancel }: Writer) {
  const { pending, waiting = NONE } = usePendingPrompts(session.key);
  const path = transfersPath(session.key);
  const { data, error, loading, again } = useRead(path, "", (signal) => api<{ transfers?: TransferApproval[] }>(path, { signal }));
  const { t } = useT();
  useTransferChanges(session.key, again);
  // The list can be from before the answer to one of this page's own messages.
  const [own, setOwn] = useState<readonly string[]>([]);
  const added = waiting.filter((held) => !own.includes(held.id));
  if (added.length > 0) setOwn([...own, ...added.map((held) => held.id)]);
  // While a message is on its way, a question that is new in the list can be its own.
  const sending = pending.some((p) => p.state === "sending");
  const others = sending ? [] : (data?.transfers ?? []).filter((item) => !own.includes(item.id));
  if (waiting.length + others.length === 0 && error == null) return null;
  return (
    <div className="mb-2 max-h-[55dvh] space-y-2 overflow-y-auto">
      {error != null && (
        <div role="alert" className="flex flex-wrap items-center gap-x-4 gap-y-2 px-1 text-12 text-danger touch:gap-y-[12px]">
          <span className="min-w-0 flex-1 basis-40">{t("transfer.list.unread")}</span>
          <Button size="24" disabled={loading} onClick={again}>{t("transfer.reread")}</Button>
        </div>
      )}
      {waiting.map((held) => <TransferPrompt key={held.id} session={session} held={held} onSend={onSend} onCancel={onCancel} />)}
      {others.map((item) => <TransferElsewhere key={item.id} item={item} again={again} />)}
    </div>
  );
}

const SETTLED: Record<string, MessageKey> = { approved: "transfer.approved", rejected: "transfer.rejected", changed: "transfer.changed" };

/** The question about a message that was written on this page. */
function TransferPrompt({ session, held, onSend, onCancel }: Writer & { held: WaitingTransfer }) {
  const { t } = useT();
  const openSettings = useUI((s) => s.openProjectSettings);
  const path = transfersPath(session.key, held.id);
  const { data, error, again } = useRead(path, "", (signal) => api<TransferApproval>(path, { signal }));
  useTransferChanges(session.key, again);
  // A second click of a double click is no answer to the question that comes after it.
  const ready = useSettled(held.id);
  const [closing, setClosing] = useState(false);

  // It is kept for a while, and not over a restart of the Daemon.
  const status = error instanceof ApiError && error.status === 404 ? "expired" : data?.status;
  const open = status === "pending" || (!status && error == null);
  const parts = data ? transferParts(data) : [];
  const { names } = transferTitle(parts);

  async function send(consent?: SendConsent) {
    if (!ready || !onSend) return;
    if ((await onSend(held.id, consent)) && consent === "remember") {
      toast(t("transfer.done", { names }), "success", undefined, {
        label: t("approval.settings"),
        run: () => openSettings(session.project, "access"),
      });
    }
  }
  async function cancel() {
    setClosing(true);
    try {
      await api(path, { method: "POST", body: { action: "reject" } });
    } catch (err) {
      // With these two there is nothing left to refuse.
      if (!(err instanceof ApiError && [404, 409].includes(err.status))) {
        toast(t("approval.failed"), "error", failure(err));
        setClosing(false);
        return;
      }
    }
    onCancel(held);
  }

  const sends: { label: MessageKey; consent?: SendConsent }[] = open
    ? [{ label: "transfer.remember", consent: "remember" }, { label: "transfer.once", consent: "once" }]
    : status === "approved" ? [{ label: "transfer.send", consent: "once" }]
    : status ? [{ label: "transfer.resend" }]
    : [];
  const note = open ? held.again && "transfer.again" : status ? SETTLED[status] ?? "transfer.expired" : "transfer.unread";
  return (
    <TransferCard data-transfer-prompt={held.id} parts={parts} text={held.entry.text}>
      {note && <ApprovalNote>{t(note)}</ApprovalNote>}
      {status === "pending" && <ApprovalNote>{t("transfer.scope", { names })}</ApprovalNote>}
      <div className={ANSWERS}>
        {sends.map(({ label, consent }, i) => (
          <Button
            key={label}
            variant={i === 0 ? "primary" : "secondary"}
            disabled={closing || !onSend || !status}
            aria-disabled={!ready || undefined}
            className="aria-disabled:opacity-60"
            onClick={() => void send(consent)}
          >
            {t(label)}
          </Button>
        ))}
        {!open && !status && <Button onClick={again}>{t("transfer.reread")}</Button>}
        <Button variant="ghost" disabled={closing} onClick={() => void cancel()}>
          {t("transfer.cancel")}
        </Button>
      </div>
    </TransferCard>
  );
}

/** The same question about a message that waits on another device. */
function TransferElsewhere({ item, again }: { item: TransferApproval; again: () => void }) {
  const { t } = useT();
  const [busy, setBusy] = useState(false);
  const parts = transferParts(item);

  async function answer(action: "once" | "reject") {
    setBusy(true);
    try {
      await api(transfersPath(item.session, item.id), { method: "POST", body: { action, ...(parts.length > 1 && { count: parts.length }) } });
      if (action === "once") toast(t("transfer.allowed"), "info");
    } catch (err) {
      toast(t("approval.failed"), "error", failure(err));
    }
    setBusy(false);
    again();
  }

  return (
    <TransferCard data-boundary="transfer" parts={parts} text={item.preview}>
      <ApprovalNote>{t("transfer.elsewhere")}</ApprovalNote>
      <div className={ANSWERS}>
        <Button variant="primary" disabled={busy} onClick={() => void answer("once")}>{t("approval.once")}</Button>
        <Button variant="ghost" disabled={busy} onClick={() => void answer("reject")}>{t("approval.reject")}</Button>
      </div>
    </TransferCard>
  );
}

function TransferCard({ parts, text, children, ...rest }: {
  parts: TransferPart[];
  /** The message, which is not in the conversation yet. */
  text?: string;
  children: ReactNode;
  "data-transfer-prompt"?: string;
  "data-boundary"?: string;
}) {
  const { t } = useT();
  const titleId = useId();
  const { key, ...values } = transferTitle(parts);
  return (
    <div role="group" aria-labelledby={titleId} {...rest} className="space-y-3 rounded-lg border border-status-input/45 bg-bg px-4 py-3.5">
      <div className="space-y-1">
        <div className="flex flex-wrap items-baseline gap-x-4 gap-y-1">
          <div id={titleId} role="alert" className="min-w-0 text-14 font-semibold text-text [overflow-wrap:anywhere]">
            {t(key, values)}
          </div>
          <TransferContents parts={parts} />
        </div>
        {text && <p className="max-h-20 overflow-y-auto whitespace-pre-line text-13 text-dim [overflow-wrap:anywhere]">{text}</p>}
      </div>
      {children}
    </div>
  );
}

/** Each thing with its size, and how much of a long answer goes along. */
function TransferContents({ parts }: { parts: TransferPart[] }) {
  const { t } = useT();
  const several = new Set(parts.map((part) => part.target)).size > 1;
  return (
    <ul className="flex min-w-0 flex-wrap gap-x-4 gap-y-0.5 text-12 text-dim">
      {parts.map((part, i) => (
        <li key={i} className="min-w-0 [overflow-wrap:anywhere]">
          {several && part.targetName + " "}
          <span className="text-text">{part.kind === "file" ? part.value : part.sourceName || t("transfer.untitled")}</span>{" "}
          {part.partial
            ? <span className="text-warning">{t("transfer.partial", { size: formatBytes(part.included ?? 0), all: formatBytes(part.bytes ?? 0) })}</span>
            : part.bytes !== undefined && <span className="tabular-nums">{formatBytes(part.bytes)}</span>}
        </li>
      ))}
    </ul>
  );
}
