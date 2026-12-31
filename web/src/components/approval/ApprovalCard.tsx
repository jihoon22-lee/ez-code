// The frame of a card that asks for a permission: what is asked, what it is
// about, and the answers in one row. Which answers there are and what they are
// called is up to the cards that use it.
import { useId, useRef, type ReactNode } from "react";
import { buildPermissionReply, type PermissionDecision } from "../../lib/contracts";
import type { MessageKey } from "../../lib/i18n";
import { permissionHotkey } from "../../lib/permission-hotkeys";
import { requestAction } from "../../lib/permission-labels";
import type { AttentionItem } from "../../lib/types";
import { useT } from "../../lib/use-t";
import { useAppStore } from "../../store/app-store";
import { Elapsed } from "../../ui/elapsed";
import { Button } from "../../ui/primitives";
import { useSessionTitle } from "../SessionRow";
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
const KEYS: Record<PermissionDecision, string> = { access: "A", unknown: "A", always: "A", session: "S", once: "Y", reject: "N" };

/** How long "once" holds, which some CLIs take for the whole run. */
export const onceLabel = (item: AttentionItem): MessageKey => (item.onceScope === "turn" ? "approval.once.turn" : "approval.once");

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

export function ApprovalCard({ item, inline, hotkeyEnabled = false, onOpenSession, title, answers, onTaken, children }: ApprovalProps & {
  title: string;
  /** In the order of the buttons. Those the request does not offer are left out. */
  answers: { decision: PermissionDecision; label: string }[];
  onTaken?: (decision: PermissionDecision) => void;
  children: ReactNode;
}) {
  const { t } = useT();
  const titleId = useId();
  const card = useRef<HTMLDivElement>(null);
  const { busy, reply } = useAttentionReply(item);
  // Another version asks something else, and so does the card that has the
  // shortcuts now, after the one above it was answered.
  const settled = useSettled([item.id, item.version, hotkeyEnabled].join(" "));
  const waits = !item.status || item.status === "pending";
  const action = requestAction(item);
  const offered = answers.filter(({ decision }) => item.decisions.includes(decision));

  function give(decision: PermissionDecision) {
    if (LASTING.has(decision) && !settled) return;
    void reply(buildPermissionReply(item, decision), () => onTaken?.(decision));
  }
  useApprovalKeys(hotkeyEnabled, card, (e) => {
    const action = permissionHotkey(e, offered.map(({ decision }) => decision), false);
    if (!waits || action?.kind !== "reply") return;
    e.preventDefault();
    if (settled) give(action.decision);
  });

  return (
    <div
      ref={card}
      role="group"
      aria-labelledby={titleId}
      data-approval-card={item.id}
      className="space-y-3 rounded-lg border border-status-input/45 px-4 py-3.5"
    >
      <div className="flex items-start gap-3">
        <div className="min-w-0 flex-1 space-y-0.5">
          {!inline && <Place project={item.project} session={item.session} />}
          <div className="flex flex-wrap items-baseline gap-x-3 gap-y-0.5">
            <div id={titleId} className="min-w-0 text-14 font-semibold text-text break-keep [overflow-wrap:anywhere]">{title}</div>
            <div className="text-12 text-dim tabular-nums">
              {action ? t(action) : (item.called?.tool ?? item.title)}
              {" · "}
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
      <div className="flex flex-wrap items-center gap-2">
        {offered.map(({ decision, label }, i) => (
          <Button
            key={decision}
            size="32"
            variant={decision === "reject" ? "ghost" : i === 0 ? "primary" : "secondary"}
            disabled={busy || !waits}
            // It shows that it does not take a click yet.
            aria-disabled={(LASTING.has(decision) && !settled) || undefined}
            aria-keyshortcuts={hotkeyEnabled ? KEYS[decision] : undefined}
            className="touch-hit aria-disabled:opacity-60"
            onClick={() => give(decision)}
          >
            {label}
            {hotkeyEnabled && <kbd aria-hidden className="ml-1 hidden sm:inline font-mono text-12 opacity-70">{KEYS[decision]}</kbd>}
          </Button>
        ))}
      </div>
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
      {!remembers && review && <ApprovalNote>{t("approval.review")}</ApprovalNote>}
      {!item.decisions.includes("once") && !remembers && <ApprovalNote>{t("approval.rejectOnly")}</ApprovalNote>}
    </>
  );
}
