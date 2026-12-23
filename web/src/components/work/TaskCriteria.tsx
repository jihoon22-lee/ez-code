// The acceptance criteria of an open task. What an agent has marked looks
// other than what the user has: it still needs the user's eyes.
import { useReducer, useRef, useState } from "react";
import { Bot, Check, Plus, X } from "lucide-react";
import type { Task, TaskCriterion } from "../../lib/work";
import { isImeEnter } from "../../lib/shortcuts";
import { cn } from "../../lib/utils";
import { keepWorkDraft } from "../../store/work-drafts";
import { Ago } from "../../ui/elapsed";
import { Button } from "../../ui/primitives";
import { Section, Trouble } from "./detail-parts";
import { GrowingText } from "./GrowingText";
import { CriteriaCount } from "./parts";
import { SavedLine } from "./SavedLine";
import type { TaskEditor } from "./task-editor";
import { keepText, textDraft, textKey, useTextDraft } from "./use-text-draft";

export function TaskCriteria({ task, editor }: { task: Task; editor: TaskEditor }) {
  const key = (c: TaskCriterion) => textKey(task.id, `criterion-${editor.origin(c.id)}`);
  const lost = useLost(task.criteria, key);
  return (
    <Section title="완료 조건" extra={<CriteriaCount task={task} className="text-[12px]" />}>
      <ul className="space-y-0.5">
        {task.criteria.map((c) => (
          <Criterion key={editor.origin(c.id)} criterion={c} draft={key(c)} base={task.revision} editor={editor} />
        ))}
      </ul>
      {lost.drafts.map(({ key, text }) => (
        <div key={key} className="rounded-md border border-warning/45 p-3 space-y-2 text-[12.5px]">
          <p className="break-words text-text">{text}</p>
          <Trouble
            text="고치는 사이 이 조건이 삭제되었거나 다른 내용으로 바뀌었습니다."
            action="새 조건으로 추가"
            onAction={async () => {
              if ((await editor.addCriterion(text)).ok) lost.drop(key);
            }}
            other="버리기"
            onOther={() => lost.drop(key)}
          />
        </div>
      ))}
      <NewCriterion task={task} editor={editor} />
    </Section>
  );
}

/** Texts the user was writing for a criterion that is no longer there. */
function useLost(criteria: readonly TaskCriterion[], key: (c: TaskCriterion) => string) {
  const [, redraw] = useReducer((n: number) => n + 1, 0);
  const seen = useRef(new Set<string>());
  const here = new Set(criteria.map(key));
  for (const k of here) seen.current.add(k);
  return {
    drafts: [...seen.current].flatMap((k) => {
      const draft = here.has(k) ? undefined : textDraft(k);
      return draft ? [{ key: k, text: draft.text }] : [];
    }),
    drop: (k: string) => {
      keepWorkDraft(k, null);
      redraw();
    },
  };
}

function Criterion({ criterion: c, draft, base, editor }: { criterion: TaskCriterion; draft: string; base: number; editor: TaskEditor }) {
  const [chosen, setChosen] = useState<boolean>();
  const [trouble, setTrouble] = useState("");
  const met = chosen ?? c.met;
  const byAgent = c.by === "agent" && chosen === undefined;

  async function toggle() {
    setChosen(!met);
    const outcome = await editor.mark(c, !met);
    setChosen(undefined);
    setTrouble(outcome.ok ? "" : "problem" in outcome ? outcome.problem : "그사이 이 조건의 표시가 바뀌었습니다. 확인한 뒤 다시 누르세요.");
  }
  async function remove() {
    const outcome = await editor.removeCriterion(c);
    if (outcome.ok) keepWorkDraft(draft, null);
    else setTrouble("problem" in outcome ? outcome.problem : "");
  }

  return (
    <li className="flex items-start gap-1.5" data-criterion={met ? (byAgent ? "agent" : "user") : "open"}>
      <button
        type="button"
        role="checkbox"
        aria-checked={met}
        aria-label={`${c.text}${met && byAgent ? ", 에이전트가 확인" : ""}`}
        onClick={() => void toggle()}
        className="touch-hit mt-[5px] h-[18px] w-[18px] shrink-0 cursor-pointer"
      >
        <span
          className={cn(
            "flex h-[18px] w-[18px] items-center justify-center rounded border transition-colors",
            !met ? "border-border2 hover:border-dim" : byAgent ? "border-dashed border-violet text-violet" : "border-success bg-success text-bg",
          )}
        >
          {met && (byAgent ? <Bot size={13} aria-hidden /> : <Check size={13} strokeWidth={3} aria-hidden />)}
        </span>
      </button>
      <div className="flex-1 min-w-0 pb-1">
        <SavedLine draft={draft} base={base} value={c.text} label="완료 조건의 내용" onSave={(text) => editor.editCriterion(c, text)} className="px-1.5 py-[3px] text-[13px] leading-normal" />
        {c.by && chosen === undefined && (
          <p className={cn("px-1.5 text-[12px] break-words", byAgent ? "text-violet" : "text-faint")}>
            {c.by === "user" ? "내가" : "에이전트가"} {c.met ? "확인" : "미충족으로 표시"}
            {c.note && <span className="text-dim">: {c.note}</span>}
            {c.at !== undefined && <Ago at={c.at} className="ml-1.5 text-faint" />}
          </p>
        )}
        {trouble && <Trouble text={trouble} action="확인" onAction={() => setTrouble("")} />}
      </div>
      <button type="button" aria-label={`‘${c.text}’ 조건 삭제`} title="조건 삭제" onClick={() => void remove()} className="touch-hit h-7 w-7 shrink-0 inline-flex items-center justify-center text-faint hover:text-danger cursor-pointer">
        <X size={13} />
      </button>
    </li>
  );
}

/** Enter adds and the field is ready for the next; a refused text comes back into it. */
function NewCriterion({ task, editor }: { task: Task; editor: TaskEditor }) {
  const key = textKey(task.id, "criterion-new");
  const text = useTextDraft(key)?.text ?? "";
  const [problem, setProblem] = useState("");
  async function add() {
    const typed = text.trim();
    if (!typed) return;
    keepWorkDraft(key, null);
    const outcome = await editor.addCriterion(typed);
    setProblem("problem" in outcome ? outcome.problem : "");
    if (!outcome.ok) keepText(key, task.revision, [typed, textDraft(key)?.text].filter(Boolean).join(" "), "");
  }
  return (
    <div className="space-y-1.5">
      <div className="flex items-start gap-1.5">
        <Plus size={14} aria-hidden className="mt-[7px] mx-0.5 shrink-0 text-faint" />
        <GrowingText
          aria-label="완료 조건 추가"
          placeholder="완료 조건 추가"
          value={text}
          onChange={(e) => {
            keepText(key, task.revision, e.target.value.replace(/\s*\n\s*/g, " "), "");
            setProblem("");
          }}
          onKeyDown={(e) => {
            if (e.key !== "Enter" || isImeEnter(e)) return;
            e.preventDefault();
            void add();
          }}
          className="px-1.5 py-[3px] text-[13px] leading-normal border-transparent hover:border-border focus:border-accent focus:bg-bg"
        />
        {text.trim() && (
          <Button size="xs" className="touch-hit mt-0.5" onClick={() => void add()}>
            추가
          </Button>
        )}
      </div>
      {problem && <Trouble text={problem} />}
    </div>
  );
}
