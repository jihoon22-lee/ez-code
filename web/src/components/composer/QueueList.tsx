import { ArrowDown, ArrowUp, MoreHorizontal, Pencil, RotateCw, X } from "lucide-react";
import type { ReactNode } from "react";
import type { QueueItemView } from "../../lib/queue-state";
import type { QueueItem } from "../../lib/types";
import { cn } from "../../lib/utils";
import { ActionMenu } from "../../ui/action-menu";
import { Button } from "../../ui/primitives";
import { useCoarsePointer } from "../../ui/use-coarse-pointer";

export type QueueAction = "remove" | "up" | "down" | "resume";

interface RowAction {
  id: string;
  /** For the button, which shows only its icon. */
  name: string;
  /** In the menu, which the message is the head of. */
  label: string;
  icon: ReactNode;
  danger?: boolean;
  run: () => void;
}

const PHASE_TONE: Record<QueueItemView["phase"], string> = { waiting: "text-dim", sending: "text-accent", stopped: "text-warning" };

/** The messages that wait for the work to end, in the order they are sent. */
export function QueueList({ items, views, unsettled, onAct, onEdit, onSettle, onForget }: {
  items: readonly QueueItem[];
  /** What each of `items` is doing. */
  views: readonly QueueItemView[];
  /** Added, but nobody has confirmed yet that they are in the queue. */
  unsettled: readonly { id: string; text: string }[];
  onAct: (item: QueueItem, action: QueueAction) => void;
  /** Takes the text back into the composer. */
  onEdit: (item: QueueItem) => void;
  onSettle: () => void;
  onForget: (id: string) => void;
}) {
  const coarse = useCoarsePointer();
  if (items.length + unsettled.length === 0) return null;

  function actionsOf(index: number): RowAction[] {
    const item = items[index];
    const view = views[index];
    const movesTo = (other: number) => view.canMove && Boolean(views[other]?.canMove);
    const actions: (RowAction | false)[] = [
      movesTo(index - 1) && { id: "up", name: "대기열 위로 이동", label: "위로 이동", icon: <ArrowUp size={13} />, run: () => onAct(item, "up") },
      movesTo(index + 1) && { id: "down", name: "대기열 아래로 이동", label: "아래로 이동", icon: <ArrowDown size={13} />, run: () => onAct(item, "down") },
      // A stopped one has these in words, below what stopped it.
      view.phase !== "stopped" && view.canEdit && { id: "edit", name: "대기열 항목 편집", label: "입력창으로 가져오기", icon: <Pencil size={13} />, run: () => onEdit(item) },
      view.phase !== "stopped" && view.canRemove && { id: "remove", name: "대기열 항목 삭제", label: "삭제", icon: <X size={13} />, danger: true, run: () => onAct(item, "remove") },
    ];
    return actions.filter((a): a is RowAction => a !== false);
  }

  return (
    <div role="group" aria-label="대기 중인 후속 요청" className="mb-1.5 max-h-[30dvh] overflow-y-auto px-1 text-13">
      <div className="text-12 text-dim">대기 중인 후속 요청 ({items.length + unsettled.length})</div>
      {unsettled.map((add) => (
        <div key={add.id} data-queue-phase="unsettled" className="py-1">
          <Line label="확인 중" tone="text-warning" text={add.text} />
          <p className="text-12 text-dim">대기열에 들어갔는지 아직 확인하지 못했습니다. 다시 보내지 말고 확인을 기다리세요.</p>
          <div className="mt-1 flex flex-wrap items-center gap-1.5">
            <Button size="24" className="max-md:h-32px" onClick={onSettle}><RotateCw size={12} /> 다시 확인</Button>
            <Button size="24" variant="ghost" className="max-md:h-32px" title="목록에서만 지웁니다. 이미 대기열에 들어갔다면 그대로 보냅니다." onClick={() => onForget(add.id)}>
              <X size={12} /> 지우기
            </Button>
          </div>
        </div>
      ))}
      {items.map((item, index) => {
        const view = views[index];
        const actions = actionsOf(index);
        return (
          <div key={item.id} data-queue-phase={view.phase} data-queue-held={view.heldBack || undefined} className="py-0.5">
            <Line label={view.label} tone={PHASE_TONE[view.phase]} text={item.text}>
              {actions.length > 0 && (coarse
                ? (
                  <ActionMenu
                    header={item.text}
                    items={actions.map(({ id, label, icon, danger, run }) => ({ id, label, icon, danger, onSelect: run }))}
                    trigger={
                      <button type="button" aria-label="대기열 항목 메뉴" className="size-[44px] inline-flex shrink-0 items-center justify-center rounded-md text-dim cursor-pointer data-[state=open]:bg-panel2">
                        <MoreHorizontal size={15} />
                      </button>
                    }
                  />
                )
                : actions.map(({ id, name, label, icon, danger, run }) => (
                  <button
                    key={id}
                    type="button"
                    aria-label={name}
                    title={label}
                    onClick={run}
                    className={cn("size-24px inline-flex shrink-0 items-center justify-center rounded-md text-faint hover:bg-panel2 cursor-pointer", danger ? "hover:text-danger" : "hover:text-text")}
                  >
                    {icon}
                  </button>
                )))}
            </Line>
            {view.reason && <p className="text-12 text-dim">{view.reason}</p>}
            {view.phase === "stopped" && (
              <div className="my-1 flex flex-wrap items-center gap-1.5">
                {view.canResume && <Button size="24" className="max-md:h-32px" onClick={() => onAct(item, "resume")}><RotateCw size={12} /> 다시 보내기</Button>}
                {view.canEdit && <Button size="24" variant="ghost" className="max-md:h-32px" onClick={() => onEdit(item)}><Pencil size={12} /> 편집</Button>}
                {view.canRemove && <Button size="24" variant="ghost" className="max-md:h-32px" onClick={() => onAct(item, "remove")}><X size={12} /> 삭제</Button>}
              </div>
            )}
          </div>
        );
      })}
    </div>
  );
}

function Line({ label, tone, text, children }: { label: string; tone: string; text: string; children?: ReactNode }) {
  return (
    <div className="flex min-h-[24px] items-center gap-2">
      <span className={cn("shrink-0 text-12", tone)}>{label}</span>
      <span className="min-w-0 flex-1 truncate text-text" title={text}>{text}</span>
      {children}
    </div>
  );
}
