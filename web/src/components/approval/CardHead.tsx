import { use } from "react";
import { Elapsed } from "../../ui/elapsed";
import type { MessageKey } from "../../lib/i18n";
import type { AttentionItem } from "../../lib/types";
import { useT } from "../../lib/use-t";
import { useAppStore } from "../../store/app-store";
import { Button } from "../../ui/primitives";
import { useSessionTitle } from "../SessionRow";
import { CardMenu } from "./card-menu";

/** The edge of a card that waits for an answer. */
export const WAITING_EDGE = "border-status-input/45";
/** The card itself. Nothing in it has an edge of its own but the fields. */
export const CARD = `space-y-3 rounded-lg border ${WAITING_EDGE} px-4 py-3.5`;

const STATUS: Record<string, MessageKey> = {
  sending: "approval.status.sending",
  uncertain: "approval.status.uncertain",
  offline: "approval.status.offline",
};

export const isWaiting = (item: Pick<AttentionItem, "status">) => !item.status || item.status === "pending";

function Place({ project, session }: { project: string; session: string }) {
  const name = useAppStore((s) => s.projects.find((p) => p.id === project)?.name ?? project);
  const title = useSessionTitle(session);
  return <div className="truncate text-12 text-dim">{name} · {title}</div>;
}

/** What a card that waits begins with: whose it is, what it asks, and for how long it has waited. */
export function CardHead({ item, inline, titleId, title, does, onOpenSession }: {
  item: AttentionItem;
  /** It stands in the conversation of its session, which need not be named. */
  inline?: boolean;
  /** The name of the card. */
  titleId: string;
  title: string;
  /** What is asked for, unless the title says so. */
  does?: string;
  onOpenSession?: () => void;
}) {
  const { t } = useT();
  const menu = use(CardMenu);
  const waits = isWaiting(item);
  return (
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
        <Button size="24" variant="ghost" className="touch-hit" data-open-session={item.session} onClick={onOpenSession}>
          {t("approval.openSession")}
        </Button>
      )}
      {menu}
    </div>
  );
}
