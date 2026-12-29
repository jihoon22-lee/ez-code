import { useRef, useState } from "react";
import { Plus } from "lucide-react";
import { isImeEnter } from "../../lib/shortcuts";
import { createTask } from "../../lib/work";
import { useAppStore } from "../../store/app-store";
import { taskArrived } from "../../store/work";
import { refusalText } from "../../store/work-actions";
import { attemptCreation, draftKey, keepWorkDraft, useUnansweredCreations, useWorkDraft, workDraft } from "../../store/work-drafts";
import { Button, IconButton, Input, Select } from "../../ui/primitives";
import { TaskDraftImport, taskDraftKey } from "./TaskDraftImport";
import { useAddProject } from "./use-add-project";

const BASE = draftKey("task", "line");
const OUTBOX = "pending-task:";

/**
 * The line that adds a task at once and is ready for the next. What the Daemon
 * refuses goes back into it; when the next title is there by then, the
 * refused one waits below.
 */
export function QuickAdd({ project, onAdded }: { project: string; onAdded: (id: string) => void }) {
  const projects = useAppStore((s) => s.projects);
  const [target, setTarget] = useAddProject(project);
  const line = taskDraftKey(BASE, target);
  const draft = useWorkDraft(line);
  const title = draft?.fields.title ?? "";
  const problem = draft?.fields.why;
  const keep = (title: string) => keepWorkDraft(line, title ? { base: 0, fields: { title, project: target } } : null);
  const refused = useUnansweredCreations(OUTBOX);
  const [told, setTold] = useState("");
  // One after another, so that the tasks get the order they were typed in.
  const last = useRef<Promise<void>>(Promise.resolve());

  const send = (text: string, to: string, creation: ReturnType<typeof attemptCreation>) => {
    const key = OUTBOX + creation.id;
    const fields = { title: text, project: to };
    keepWorkDraft(key, { base: 0, fields, creation, sending: true });
    last.current = last.current.then(async () => {
      try {
        const task = await createTask(to, { title: text }, creation.id);
        keepWorkDraft(key, null);
        taskArrived(to, task);
        setTold(`#${task.number} ${task.title} 작업을 추가했습니다.`);
        onAdded(task.id);
      } catch (err) {
        const why = refusalText(err);
        const original = taskDraftKey(BASE, to);
        const refused = { base: 0, fields: { ...fields, why }, creation };
        if (workDraft(original)) return keepWorkDraft(key, refused);
        keepWorkDraft(original, refused);
        keepWorkDraft(key, null);
      }
    });
  };
  const add = () => {
    const text = title.trim();
    if (!text || !projects.some((p) => p.id === target)) return;
    const creation = attemptCreation(line, target, { title: text });
    send(text, target, creation);
    keep("");
  };

  return (
    <div className="space-y-1.5">
      <div className="flex items-center gap-1.5">
        <Input
          aria-label="추가할 작업의 제목"
          aria-invalid={Boolean(problem)}
          aria-describedby={problem ? "quick-add-problem" : undefined}
          placeholder="할 일을 적고 Enter를 누르세요"
          enterKeyHint="done"
          className="flex-1 min-w-0 pointer-coarse:h-10"
          value={title}
          onChange={(e) => {
            keep(e.target.value);
          }}
          onKeyDown={(e) => {
            if (e.key !== "Enter" || isImeEnter(e)) return;
            e.preventDefault();
            add();
          }}
        />
        {!project && projects.length > 1 && (
          <Select aria-label="작업을 추가할 프로젝트" className="min-w-0 max-w-[38%] @2xl/list:max-w-[180px] pointer-coarse:h-10" value={target} onChange={(e) => setTarget(e.target.value)}>
            {projects.map((p) => (
              <option key={p.id} value={p.id}>
                {p.name}
              </option>
            ))}
          </Select>
        )}
        <IconButton
          aria-label="작업 추가"
          className="border border-border pointer-coarse:h-10 pointer-coarse:w-10"
          disabled={!title.trim()}
          // The line keeps the focus, and a phone its keyboard.
          onMouseDown={(e) => e.preventDefault()}
          onClick={add}
        >
          <Plus size={15} />
        </IconButton>
      </div>
      {!title && <TaskDraftImport base={BASE} target={target} />}
      {problem && (
        <p id="quick-add-problem" role="alert" className="text-[12px] text-danger break-words">
          추가하지 못했습니다. {problem}
        </p>
      )}
      {refused.map((key) => {
        const item = workDraft(key);
        if (!item?.creation) return null;
        const { fields: { title, project: to, why }, creation } = item;
        if (target !== to || !projects.some((p) => p.id === to)) return null;
        return (
          <div key={key} role="alert" className="flex items-center gap-1 text-[12px]">
            <p className="flex-1 min-w-0 text-danger break-words">
              ‘{title}’ {why ? `작업을 추가하지 못했습니다. ${why}` : "작업의 저장 결과를 확인하지 못했습니다."}
            </p>
            <Button size="xs" onClick={() => send(title, to, creation)}>다시 시도</Button>
            <Button size="xs" variant="ghost" onClick={() => keepWorkDraft(key, null)}>버리기</Button>
          </div>
        );
      })}
      <p role="status" className="sr-only">
        {told}
      </p>
    </div>
  );
}
