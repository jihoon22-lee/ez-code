import { useEffect, useMemo, useRef, useState, type RefObject } from "react";
import { createPortal } from "react-dom";
import { Columns3, Plus } from "lucide-react";
import { STATUS_LABEL, type TaskStatus } from "../../lib/work";
import { cn } from "../../lib/utils";
import { useAppStore } from "../../store/app-store";
import { useUI } from "../../store/ui-store";
import { useWork, type ListedTask } from "../../store/work";
import { moveTask } from "../../store/work-actions";
import { Button, EmptyState } from "../../ui/primitives";
import { CarriedCard } from "./BoardCard";
import { BoardColumn, FoldedColumn } from "./BoardColumn";
import { OlderDone } from "./OlderDone";
import { TaskMenuArea } from "./TaskMenuArea";
import { columnOf, lineAt, withMoves, type Columns, type Landing } from "./task-order";
import { COLUMN_ORDER, useBoardDrag } from "./use-board-drag";
import { useDoneTasks } from "./use-done-tasks";
import { useFold } from "./use-folds";
import { usePlaces } from "./use-places";

const NO_MOVES: ReadonlyMap<string, Landing> = new Map();

/** The moves that were made here and not answered yet: their cards stay where they were dropped. */
function useMoves() {
  const [moves, setMoves] = useState(NO_MOVES);
  // One after another: a card may be put before one that is itself on its way.
  const last = useRef<Promise<unknown>>(Promise.resolve());
  const move = (task: ListedTask, landing: Landing) => {
    setMoves((now) => new Map(now).set(task.id, landing));
    last.current = last.current
      .then(() => moveTask(task, landing.status, landing.before))
      .finally(() => setMoves((now) => new Map([...now].filter(([id]) => id !== task.id))));
  };
  return { moves, move };
}

/** The tasks of a Project, or of all, as columns to move them between. */
export function TaskBoard({ project }: { project: string }) {
  const all = useWork((s) => s.tasks);
  const tasks = useMemo(() => (project ? all.filter((t) => t.project === project) : all), [all, project]);
  if (tasks.length === 0) {
    return (
      <EmptyState
        icon={<Columns3 size={18} />}
        title="아직 작업이 없습니다"
        description="작업을 추가하면 할 일, 진행 중, 확인 필요, 완료로 나누어 보여 줍니다. 카드를 끌어 상태와 순서를 바꿀 수 있습니다."
        action={
          <Button variant="primary" onClick={() => useUI.getState().setWorkDialog({ kind: "new", project })}>
            <Plus size={14} /> 작업 추가
          </Button>
        }
      />
    );
  }
  return <Board project={project} tasks={tasks} />;
}

function Board({ project, tasks }: { project: string; tasks: readonly ListedTask[] }) {
  const { moves, move } = useMoves();
  const done = useDoneTasks(tasks);
  const places = usePlaces(project);
  const projects = useAppStore((s) => s.projects);
  const order = useMemo(() => projects.map((p) => p.id), [projects]);
  const columns = useMemo(() => {
    const now = Object.fromEntries(COLUMN_ORDER.map((status) => [status, status === "done" ? done.tasks : columnOf(tasks, status)]));
    return withMoves(now as unknown as Columns, moves, order);
  }, [tasks, done.tasks, moves, order]);
  const [heldFolded, foldHeld] = useFold("board:held", true);

  const board = useRef<HTMLDivElement>(null);
  const ghost = useRef<HTMLDivElement>(null);
  const moved = useRef("");
  const { carry, said, handlers } = useBoardDrag({
    board,
    ghost,
    columns,
    canCarry: (task) => !moves.has(task.id),
    onDrop: (task, landing) => {
      moved.current = task.id;
      move(task, landing);
    },
  });
  // A card that changes its column is drawn anew there: the keyboard goes with it.
  useEffect(() => {
    if (moved.current && document.activeElement === document.body) {
      board.current?.querySelector<HTMLElement>(`[data-board-card="${moved.current}"] [data-board-open]`)?.focus();
    }
    if (!moves.size) moved.current = "";
  }, [columns, moves]);

  const shown = COLUMN_ORDER.filter((status) => status !== "proposed" || columns.proposed.length > 0);
  const countOf = (status: TaskStatus) => columns[status].length + (status === "done" ? done.total - done.tasks.length : 0);

  return (
    <div className="@container/board h-full flex flex-col">
      <ColumnJumps board={board} columns={shown} countOf={countOf} onJump={(status) => status === "held" && foldHeld(false)} />
      <TaskMenuArea find={(id) => Object.values(columns).flat().find((t) => t.id === id)} className="flex-1 min-h-0">
        <div
          ref={board}
          {...handlers}
          className={cn(
            "h-full flex gap-2.5 overflow-x-auto overscroll-x-contain px-4 @2xl/work:px-6 py-3 scroll-px-4 @2xl/work:scroll-px-6",
            !carry && "snap-x snap-mandatory @3xl/board:snap-none",
          )}
        >
          {shown.map((status) => {
            const line = carry?.landing?.status === status ? lineAt(columns[status], carry.task, carry.landing, order) : undefined;
            if (status === "held" && heldFolded) {
              return <FoldedColumn key={status} status={status} count={countOf(status)} over={line !== undefined} onOpen={() => foldHeld(false)} />;
            }
            return (
              <BoardColumn
                key={status}
                status={status}
                tasks={columns[status]}
                count={countOf(status)}
                places={places}
                carried={carry?.task.id}
                line={line}
                follow={carry?.by === "keys"}
                onFold={status === "held" ? () => foldHeld(true) : undefined}
              >
                {status === "done" && (done.more || done.error) && <OlderDone done={done} />}
              </BoardColumn>
            );
          })}
        </div>
      </TaskMenuArea>
      {carry?.by === "pointer" &&
        createPortal(
          <div ref={ghost} aria-hidden className="fixed top-0 left-0 z-50 pointer-events-none" style={{ width: carry.width }}>
            <CarriedCard task={carry.task} place={places.get(carry.task.project) ?? ""} />
          </div>,
          document.body,
        )}
      <p id="board-help" className="sr-only">
        스페이스를 누르면 작업을 들어 화살표로 옮길 수 있습니다.
      </p>
      <p aria-live="assertive" className="sr-only">
        {said}
      </p>
    </div>
  );
}

/** Where the columns stand side by side only in part: their names, to go to one at once. */
function ColumnJumps({
  board,
  columns,
  countOf,
  onJump,
}: {
  board: RefObject<HTMLDivElement | null>;
  columns: readonly TaskStatus[];
  countOf: (status: TaskStatus) => number;
  onJump: (status: TaskStatus) => void;
}) {
  const [at, setAt] = useState<TaskStatus | undefined>(columns[0]);
  useEffect(() => {
    const node = board.current;
    if (!node) return;
    const look = () => {
      const left = node.getBoundingClientRect().left;
      const near = [...node.querySelectorAll<HTMLElement>("[data-board-column]")].find((c) => c.getBoundingClientRect().right > left + node.clientWidth / 3);
      setAt(near?.dataset.boardColumn as TaskStatus | undefined);
    };
    const size = new ResizeObserver(look);
    size.observe(node);
    node.addEventListener("scroll", look, { passive: true });
    return () => {
      size.disconnect();
      node.removeEventListener("scroll", look);
    };
  }, [board]);
  return (
    <nav aria-label="열로 가기" className="@3xl/board:hidden shrink-0 flex gap-1 overflow-x-auto ez-tab-scroller px-4 @2xl/work:px-6 pt-2.5">
      {columns.map((status) => (
        <button
          key={status}
          type="button"
          aria-current={at === status || undefined}
          onClick={() => {
            onJump(status);
            // The column may be unfolded only now.
            requestAnimationFrame(() => board.current?.querySelector(`[data-board-column="${status}"]`)?.scrollIntoView({ inline: "start", block: "nearest" }));
          }}
          className={cn(
            "shrink-0 h-8 pointer-coarse:h-9 px-2.5 rounded-md text-[12.5px] whitespace-nowrap cursor-pointer",
            at === status ? "bg-panel3 text-text font-medium" : "text-dim hover:text-text",
          )}
        >
          {STATUS_LABEL[status]} <span className="tabular-nums">{countOf(status)}</span>
        </button>
      ))}
    </nav>
  );
}
