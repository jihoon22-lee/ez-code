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
  const attention = useAppStore((s) => s.attention);

  return (
    <Modal
      open={open}
      onOpenChange={setOpen}
      title={`요청함 (${attention.length})`}
      description="모든 프로젝트에서 승인이나 답변을 기다리는 요청입니다."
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
              onOpenSession={() => {
                setOpen(false);
                openSession(item.session);
              }}
            />
          ))}
        </div>
      )}
    </Modal>
  );
}
