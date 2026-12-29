import { BOUNDARY_TERMS, transferParts, type TransferApproval } from "../lib/project-boundary";
import { useAppStore } from "../store/app-store";
import { useUI } from "../store/ui-store";
import { Button } from "../ui/primitives";

export function TransferRow({ item, onOpen }: { item: TransferApproval; onOpen?: () => void }) {
  const title = useAppStore((s) => s.sessionsByKey[item.session]?.title);
  const parts = transferParts(item);
  return (
    <div className="rounded-lg border border-status-input/45 p-3 bg-panel space-y-1" data-transfer-request={item.id}>
      <div className="flex items-center gap-2 justify-between">
        <span className="text-[13px] font-medium">{BOUNDARY_TERMS.transferTitle} · {parts.length}개</span>
        <Button size="xs" data-open-session={item.session} onClick={() => {
          onOpen?.();
          useUI.getState().openSession(item.session);
        }}>세션 열기</Button>
      </div>
      <p className="text-[12px] break-words text-dim">{Array.from(new Set(parts.map((p) => p.targetName))).join(", ")} → {title || item.session}</p>
      {parts.some((part) => part.partial) && <p className="text-[12px] text-warning">일부만 전달하는 세션 결과가 있습니다.</p>}
      {item.preview && <p className="text-[12px] line-clamp-2 break-words">{item.preview}</p>}
    </div>
  );
}
