// Priority and days of an open task, each saved when it is changed.
import { useEffect, useId, useRef, useState, type ReactNode } from "react";
import { X } from "lucide-react";
import { PRIORITY_LABEL, type TaskPriority } from "../../lib/work";
import { cn } from "../../lib/utils";
import type { ListedTask } from "../../store/work";
import { Input, Select } from "../../ui/primitives";
import { DueLabel } from "./parts";
import { valueOf, type TaskEditor, type TaskValues } from "./task-editor";

export interface FieldsProps {
  task: ListedTask;
  editor: TaskEditor;
  /** Why a change was not made; "" when it was. */
  onTrouble: (text: string) => void;
}

export function TaskFields(props: FieldsProps) {
  const [priority, setPriority] = useChoice(props, "priority", "우선순위가");
  return (
    <div className="flex flex-wrap gap-x-3 @md/task:gap-x-5 gap-y-3">
      <Labelled label="우선순위" className="basis-full @md/task:basis-auto">
        {(id) => (
          <Select id={id} value={priority} onChange={(e) => void setPriority(Number(e.target.value) as TaskPriority)}>
            {([1, 0, -1] as const).map((p) => (
              <option key={p} value={p}>
                {PRIORITY_LABEL[p]}
              </option>
            ))}
          </Select>
        )}
      </Labelled>
      <Day {...props} field="starts" label="시작일" />
      <Day {...props} field="due" label="마감일" extra={<DueLabel task={props.task} className="text-12" />} />
    </div>
  );
}

/** A value that shows as chosen while it is being saved, and as it is again when it was refused. */
export function useChoice<F extends "priority" | "starts" | "due" | "retry">({ task, editor, onTrouble }: FieldsProps, field: F, subject: string) {
  const saved = valueOf(task, field);
  const [chosen, setChosen] = useState<{ value: TaskValues[F] }>();
  const shown = chosen ? chosen.value : saved;
  const choose = async (value: TaskValues[F]) => {
    if (value === shown) return;
    const mine = { value };
    setChosen(mine);
    const outcome = await editor.set(field, value, saved);
    setChosen((now) => (now === mine ? undefined : now));
    onTrouble(outcome.ok ? "" : "problem" in outcome ? outcome.problem : `그사이 다른 곳에서 ${subject} 바뀌었습니다. 확인한 뒤 다시 고르세요.`);
  };
  return [shown, choose] as const;
}

function Labelled({ label, extra, className, children }: { label: string; extra?: ReactNode; className?: string; children: (id: string) => ReactNode }) {
  const id = useId();
  return (
    <div className={cn("flex flex-col items-start gap-1", className)}>
      <span className="flex items-baseline gap-1.5 text-12 text-dim">
        <label htmlFor={id}>{label}</label>
        {extra}
      </span>
      {children(id)}
    </div>
  );
}

function Day({ field, label, extra, ...props }: FieldsProps & { field: "starts" | "due"; label: string; extra?: ReactNode }) {
  const [day, choose] = useChoice(props, field, `${label}이`);
  const [typed, setTyped] = useState(day);
  // Typing "2027" passes through the years 2, 20 and 202: only a day from the
  // calendar is taken at once, one that is typed when the field is left.
  const typing = useRef(false);
  useEffect(() => setTyped(day), [day]);
  const commit = (value: string) => {
    typing.current = false;
    void choose(value);
  };
  return (
    <Labelled label={label} extra={extra} className="max-md:flex-1 max-md:min-w-[165px]">
      {(id) => (
        <span className="flex w-[168px] items-center max-md:w-full md:pointer-coarse:w-[188px]">
          <Input
            id={id}
            type="date"
            max="9999-12-31"
            className="tabular-nums"
            value={typed}
            onChange={(e) => {
              setTyped(e.target.value);
              if (!typing.current) commit(e.target.value);
            }}
            onKeyDown={(e) => {
              if (e.key === "Enter") commit(typed);
              else if (e.key === "Escape") {
                typing.current = false;
                setTyped(day);
              } else if (e.key !== "Tab") typing.current = true;
            }}
            // An unfinished day reads as "": that is no wish to have none.
            onBlur={(e) => {
              if (typing.current && !e.target.validity.badInput) return commit(typed);
              typing.current = false;
              setTyped(day);
              e.target.value = day;
            }}
          />
          {day && (
            <button type="button" aria-label={`${label} 지우기`} onClick={() => commit("")} className="touch-hit shrink-0 inline-flex items-center justify-center h-32px w-24px touch:w-[44px] text-faint hover:text-text cursor-pointer">
              <X size={13} />
            </button>
          )}
        </span>
      )}
    </Labelled>
  );
}
