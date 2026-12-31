import { permissionHint } from "../../lib/permission-labels";
import { useT } from "../../lib/use-t";
import { Bell } from "lucide-react";
import { useAppStore } from "../../store/app-store";
import { useRequests } from "../../store/session-lists";
import { useUI } from "../../store/ui-store";
import { Modal } from "../../ui/dialog";
import { EmptyState } from "../../ui/primitives";
import { TransferRow } from "../TransferRow";
import { AttentionCard } from "../AttentionCard";
import { FormRows, usePlaceOf } from "../SessionRow";
import { ScheduleNoticeCard } from "../schedules/ScheduleNoticeCard";

export function AttentionModal() {
  const open = useUI((s) => s.attentionOpen);
  const setOpen = useUI((s) => s.setAttentionOpen);
  const openSession = useUI((s) => s.openSession);
  const openCollection = useUI((s) => s.openCollection);
  const editSchedule = useUI((s) => s.editSchedule);
  const { attention, notices, transfers, forms, count } = useRequests();
  const projects = useAppStore((s) => s.projects);
  const placeOf = usePlaceOf();
  const firstPermission = attention.find((a) => a.kind === "permission");
  const protocol = useAppStore((s) => s.providers.find((p) => p.id === firstPermission?.provider)?.protocol);
  const { t } = useT();

  return (
    <Modal
      open={open}
      onOpenChange={setOpen}
      title={`응답 필요 (${count})`}
      description={"모든 프로젝트의 응답 대기 요청과 대상이 사라진 예약입니다." + permissionHint(firstPermission, protocol, t)}
      className="max-w-xl"
    >
      {count === 0 ? (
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
              hotkeyEnabled={open && item === firstPermission}
              onOpenSession={() => {
                setOpen(false);
                openSession(item.session);
              }}
            />
          ))}
          {transfers.map((item) => <TransferRow key={item.id} item={item} onOpen={() => setOpen(false)} />)}
          {notices.map((item) => (
            <ScheduleNoticeCard key={item.id} item={item} projects={projects} onEdit={() => editSchedule(item.id)} />
          ))}
          <FormRows keys={forms} placeOf={placeOf} onOpen={() => setOpen(false)} />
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
