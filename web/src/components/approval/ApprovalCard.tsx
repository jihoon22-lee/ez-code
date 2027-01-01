// The card that asks for a permission: what is asked, what it is about, and the
// answers in one row. The Daemon says which answers there are; the cards that
// use this one say what the request means.
import { MoreHorizontal } from "lucide-react";
import { useEffect, useId, useRef, useState, type ReactNode } from "react";
import { buildPermissionReply, type PermissionDecision } from "../../lib/contracts";
import type { MessageKey } from "../../lib/i18n";
import { DECISION_KEYS, permissionHotkey } from "../../lib/permission-hotkeys";
import { answerLabel, cardAnswers, requestKind } from "../../lib/permission-labels";
import { isProjectBoundary } from "../../lib/project-boundary";
import type { AttentionItem } from "../../lib/types";
import { useT } from "../../lib/use-t";
import { useAppStore } from "../../store/app-store";
import { ActionMenu, type MenuNode } from "../../ui/action-menu";
import { Elapsed } from "../../ui/elapsed";
import { Button } from "../../ui/primitives";
import { useSessionTitle } from "../SessionRow";
import { ConfirmAnswer, type Confirmation } from "./ConfirmAnswer";
import { useApprovalKeys, useSettled } from "./use-approval-keys";
import { useAttentionReply } from "./use-attention-reply";

export interface ApprovalProps {
  item: AttentionItem;
  /** It stands in the conversation of its session, which need not be named. */
  inline?: boolean;
  /** The shortcuts answer this one. */
  hotkeyEnabled?: boolean;
  onOpenSession?: () => void;
}

/** The answers that hold for later requests too, which a click in passing must not give. */
const LASTING: ReadonlySet<PermissionDecision> = new Set(["access", "unknown", "session", "always"]);

const STATUS: Record<string, MessageKey> = {
  sending: "approval.status.sending",
  uncertain: "approval.status.uncertain",
  offline: "approval.status.offline",
};

function Place({ project, session }: { project: string; session: string }) {
  const name = useAppStore((s) => s.projects.find((p) => p.id === project)?.name ?? project);
  const title = useSessionTitle(session);
  return <div className="truncate text-12 text-dim">{name} · {title}</div>;
}

export function ApprovalCard({ item, inline, hotkeyEnabled = false, onOpenSession, title, about, confirm, reach, more, onTaken, children }: ApprovalProps & {
  title: string;
  /** What it wants to do, unless the title says so. */
  about?: string;
  /** How far "always" reaches, where its button does not say it: that is read before the answer is given. */
  confirm?: Confirmation;
  /** The same, where it does: to the letter, for whoever points at the button. */
  reach?: string;
  /** What else can be done about it. */
  more?: MenuNode[];
  onTaken?: (decision: PermissionDecision) => void;
  children: ReactNode;
}) {
  const { t } = useT();
  const titleId = useId();
  const card = useRef<HTMLDivElement>(null);
  const protocol = useAppStore((s) => s.providers.find((p) => p.id === item.provider)?.protocol);
  const { busy, reply } = useAttentionReply(item);
  const waits = !item.status || item.status === "pending";
  const kind = requestKind(item);
  const does = about ?? (kind ? t(`approval.action.${kind}`) : (item.called?.tool ?? item.title));
  const answers = cardAnswers(item);
  const label = (decision: PermissionDecision) => answerLabel(item, decision, protocol, t);

  // Another version asks something else, and needs its own confirmation.
  const [armed, setArmed] = useState<string>();
  const confirming = waits && confirm !== undefined && armed === item.version && answers.includes("always");
  // So does the card that has the shortcuts now, after the one above it was answered.
  const settled = useSettled([item.id, item.version, hotkeyEnabled, confirming].join(" "));

  function give(decision: PermissionDecision) {
    if (LASTING.has(decision) && !settled) return;
    void reply(buildPermissionReply(item, decision), () => onTaken?.(decision));
  }
  const needsConfirming = (decision: PermissionDecision) => decision === "always" && confirm !== undefined;

  // The button that opened the confirmation is there again once that is gone.
  const returns = useRef(false);
  function cancel() {
    returns.current = card.current?.contains(document.activeElement) ?? false;
    setArmed(undefined);
  }
  useEffect(() => {
    if (confirming || !returns.current) return;
    returns.current = false;
    card.current?.querySelector<HTMLElement>("[data-always-arm]")?.focus();
  }, [confirming]);

  useApprovalKeys(hotkeyEnabled, card, (e) => {
    const action = permissionHotkey(e, answers, confirming);
    if (!waits || !action) return;
    e.preventDefault();
    if (action.kind === "cancel-always") return cancel();
    const decision = action.kind === "arm-always" ? "always" : action.decision;
    if (needsConfirming(decision)) setArmed(item.version);
    else if (settled) give(decision);
  });

  return (
    <div
      ref={card}
      role="group"
      aria-labelledby={titleId}
      tabIndex={-1}
      data-approval-card={item.id}
      className="space-y-3 rounded-lg border border-status-input/45 px-4 py-3.5"
      // A held Enter goes on in whatever has the focus next.
      onKeyDownCapture={(e) => { if (e.repeat && e.key === "Enter") e.preventDefault(); }}
    >
      <div className="flex items-start gap-3">
        <div className="min-w-0 flex-1 space-y-0.5">
          {!inline && <Place project={item.project} session={item.session} />}
          <div className="flex flex-wrap items-baseline gap-x-3 gap-y-0.5">
            <div id={titleId} className="min-w-0 text-14 font-semibold text-text break-keep [overflow-wrap:anywhere]">{title}</div>
            <div className="min-w-0 text-12 text-dim tabular-nums [overflow-wrap:anywhere]">
              {does}
              {does && (!waits || item.since > 0) && " · "}
              {waits ? item.since > 0 && <><Elapsed since={item.since} />째 기다림</> : STATUS[item.status] ? t(STATUS[item.status]!) : item.status}
            </div>
          </div>
        </div>
        {!inline && onOpenSession && (
          <Button size="24" variant="ghost" data-open-session={item.session} onClick={onOpenSession}>
            {t("approval.openSession")}
          </Button>
        )}
      </div>
      {children}
      {confirming ? (
        <ConfirmAnswer
          {...confirm}
          answer={label("always")}
          card={card}
          disabled={busy}
          ready={settled}
          hotkeys={hotkeyEnabled}
          onConfirm={() => give("always")}
          onCancel={cancel}
        />
      ) : (
        <div className="flex flex-wrap items-center gap-2">
          {answers.map((decision, i) => {
            const asks = needsConfirming(decision);
            return (
              <Button
                key={decision}
                size="32"
                variant={decision === "reject" ? "ghost" : i === 0 ? "primary" : "secondary"}
                disabled={busy || !waits}
                // It shows that it does not take a click yet.
                aria-disabled={(!asks && LASTING.has(decision) && !settled) || undefined}
                aria-keyshortcuts={hotkeyEnabled ? DECISION_KEYS[decision] : undefined}
                data-always-arm={asks || undefined}
                title={decision === "always" ? reach : undefined}
                className="touch-hit aria-disabled:opacity-60"
                onClick={() => (asks ? setArmed(item.version) : give(decision))}
              >
                {asks ? `${label(decision)}…` : label(decision)}
                {hotkeyEnabled && <kbd aria-hidden className="ml-1 hidden sm:inline font-mono text-12 opacity-70">{DECISION_KEYS[decision]}</kbd>}
              </Button>
            );
          })}
          {more && more.length > 0 && (
            <ActionMenu
              items={more}
              trigger={
                <Button size="32" variant="ghost" className="touch-hit ml-auto" aria-label={t("approval.more")}>
                  <MoreHorizontal size={16} />
                </Button>
              }
            />
          )}
        </div>
      )}
    </div>
  );
}

/** A line of a card that explains it. */
export function ApprovalNote({ children }: { children: ReactNode }) {
  return <p className="text-13 leading-relaxed text-dim break-keep [overflow-wrap:anywhere]">{children}</p>;
}

/** Why an answer that one would look for is not there. */
export function ApprovalLimits({ item, remembers }: ApprovalProps & { remembers: boolean }) {
  const { t } = useT();
  const review = useAppStore((s) => s.sessionsByKey[item.session]?.readOnlyReview);
  return (
    <>
      {item.boundaryInside?.length ? (
        <ApprovalNote>
          {t("approval.inside", { names: item.boundaryInside.map((p) => t("approval.quoted", { name: p.name })).join(", ") })}
        </ApprovalNote>
      ) : null}
      {item.unsure && <ApprovalNote>{t("approval.unsure")}</ApprovalNote>}
      {!remembers && review && isProjectBoundary(item) && <ApprovalNote>{t("approval.review")}</ApprovalNote>}
      {!item.decisions.includes("once") && !remembers && <ApprovalNote>{t("approval.rejectOnly")}</ApprovalNote>}
    </>
  );
}
