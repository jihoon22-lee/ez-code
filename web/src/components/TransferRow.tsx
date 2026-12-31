import { transferParts, transferTitle, type TransferApproval } from "../lib/project-boundary";
import { useT } from "../lib/use-t";
import { useAppStore } from "../store/app-store";
import { useUI } from "../store/ui-store";
import { Button } from "../ui/primitives";
import { useSessionTitle } from "./SessionRow";

/** A message that waits for the user's word about what it takes along, away from its session. */
export function TransferRow({ item, onOpen }: { item: TransferApproval; onOpen?: () => void }) {
  const { t } = useT();
  const project = useAppStore((s) => {
    const id = s.sessionsByKey[item.session]?.project;
    return s.projects.find((p) => p.id === id)?.name;
  });
  const title = useSessionTitle(item.session);
  const { key, ...values } = transferTitle(transferParts(item));
  return (
    <div className="flex items-start gap-3 rounded-lg border border-status-input/45 px-4 py-3.5" data-transfer-request={item.id}>
      <div className="min-w-0 flex-1 space-y-0.5">
        <div className="truncate text-12 text-dim">{[project, title].filter(Boolean).join(" · ")}</div>
        <div className="text-14 font-semibold text-text break-keep [overflow-wrap:anywhere]">{t(key, values)}</div>
        {item.preview && <p className="line-clamp-2 text-13 text-dim [overflow-wrap:anywhere]">{item.preview}</p>}
      </div>
      <Button size="24" variant="ghost" data-open-session={item.session} onClick={() => {
        onOpen?.();
        useUI.getState().openSession(item.session);
      }}>
        {t("approval.openSession")}
      </Button>
    </div>
  );
}
