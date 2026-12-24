// The acceptance criteria of an open task. What an agent has marked looks
// other than what the user has: it still needs the user's eyes.
import { useState } from "react";
import { Bot, Check, Plus, SearchCheck, X } from "lucide-react";
import { assignedSession, type Task, type TaskCriterion } from "../../lib/work";
import { isImeEnter } from "../../lib/shortcuts";
import { cn } from "../../lib/utils";
import { useAppStore } from "../../store/app-store";
import { useUI } from "../../store/ui-store";
import { keepWorkDraft, useWorkDraftKeys } from "../../store/work-drafts";
import { Ago } from "../../ui/elapsed";
import { Button } from "../../ui/primitives";
import { Section, Trouble } from "./detail-parts";
import { GrowingText } from "./GrowingText";
import { CriteriaCount } from "./parts";
import { SavedLine } from "./SavedLine";
import type { TaskEditor } from "./task-editor";
import { keepText, textDraft, textKey, useTextDraft } from "./use-text-draft";

export function TaskCriteria({ task, editor, project }: { task: Task; editor: TaskEditor; project: string }) {
  const key = (c: TaskCriterion) => textKey(task.id, `criterion-${editor.origin(c.id)}`);
  const [problem, setProblem] = useState("");
  // Texts for a criterion that is no longer there, also from before the panel was closed.
  const here = new Set(task.criteria.map(key));
  const lost = useWorkDraftKeys(textKey(task.id, "criterion-")).flatMap((key) => {
    const draft = here.has(key) ? undefined : textDraft(key);
    return draft ? [{ key, text: draft.text }] : [];
  });
  return (
    <Section title="완료 조건" extra={
        <>
          <CriteriaCount task={task} className="text-[12px]" />
          <ReviewButton task={task} project={project} />
        </>
      }
    >
      <ul className="space-y-0.5">
        {task.criteria.map((c) => (
          <Criterion key={editor.origin(c.id)} criterion={c} draft={key(c)} base={task.revision} editor={editor} />
        ))}
      </ul>
      {lost.map(({ key, text }) => (
        <div key={key} className="rounded-md border border-warning/45 p-3 space-y-2 text-[12.5px]">
          <p className="break-words text-text">{text}</p>
          <Trouble
            text="고치는 사이 이 조건이 삭제되었거나 다른 내용으로 바뀌었습니다."
            action="새 조건으로 추가"
            onAction={async () => {
              const outcome = await editor.addCriterion(text);
              setProblem("problem" in outcome ? outcome.problem : "");
              if (outcome.ok) keepWorkDraft(key, null);
            }}
            other="버리기"
            onOther={() => keepWorkDraft(key, null)}
          />
          {problem && <Trouble text={problem} />}
        </div>
      ))}
      <NewCriterion task={task} editor={editor} />
    </Section>
  );
}

/** Once a session has worked on the task, another one can hold the result against the criteria. */
function ReviewButton({ task, project }: { task: Task; project: string }) {
  const session = assignedSession(task)?.target;
  const known = useAppStore((s) => Boolean(session && s.sessionsByKey[session]));
  if (!known || !task.criteria.length || (task.status !== "doing" && task.status !== "review")) return null;
  return (
    <Button size="xs" className="touch-hit ml-auto" title="다른 세션이 변경을 완료 조건에 맞춰 봅니다" onClick={() => useUI.getState().setWorkDialog({ kind: "review", task: { ...task, project } })}>
      <SearchCheck size={12} aria-hidden /> 리뷰 맡기기
    </Button>
  );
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
  const key = textKey(task.id, "new-criterion");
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
