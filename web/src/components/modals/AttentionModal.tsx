import { Bell } from "lucide-react";
import { useAppStore } from "../../store/app-store";
import { useUI } from "../../store/ui-store";
import { Modal } from "../../ui/dialog";
import { EmptyState } from "../../ui/primitives";
import { AttentionCard } from "../AttentionCard";

export function AttentionModal() {
  const open = useUI((s) => s.attentionOpen);
  const setOpen = useUI((s) => s.setAttentionOpen);
  const openSession = useUI((s) => s.openSession);
  const openCollection = useUI((s) => s.openCollection);
  const attention = useAppStore((s) => s.attention);

  const firstPermissionId = attention.find((a) => a.kind === "permission")?.id ?? "";

  return (
    <Modal
      open={open}
      onOpenChange={setOpen}
      title={`응답 필요 (${attention.length})`}
      description="모든 프로젝트에서 승인이나 답변을 기다리는 요청입니다. 권한 요청은 Y(이번만) · A(항상) · N(거절) 키로 빠르게 응답할 수 있습니다."
      className="max-w-xl"
    >
      {attention.length === 0 ? (
        <EmptyState
          icon={<Bell size={18} />}
          title="대기 중인 요청이 없습니다"
          description="에이전트가 권한 승인이나 질문을 보내면 여기에 즉시 표시됩니다."
        />
      ) : (
        <div className="space-y-3">
          {attention.map((item) => (
            <AttentionCard
              key={`${item.session}:${item.kind}:${item.id}`}
              item={item}
              hotkeyEnabled={open && item.kind === "permission" && item.id === firstPermissionId}
              onOpenSession={() => {
                setOpen(false);
                openSession(item.session);
              }}
            />
          ))}
        </div>
      )}
      <div className="mt-3 flex justify-end">
        <button
          type="button"
          onClick={() => {
            setOpen(false);
            openCollection("attention");
          }}
          className="text-[12px] text-accent hover:underline cursor-pointer"
        >
          전체 목록으로 보기
        </button>
      </div>
    </Modal>
  );
}
