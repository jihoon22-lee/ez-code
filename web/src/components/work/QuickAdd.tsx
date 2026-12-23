import { useRef, useState } from "react";
import { Plus } from "lucide-react";
import { isImeEnter } from "../../lib/shortcuts";
import { createTask } from "../../lib/work";
import { useAppStore } from "../../store/app-store";
import { taskArrived } from "../../store/work";
import { refusalText } from "../../store/work-actions";
import { draftKey, keepWorkDraft, useWorkDraft, workDraft } from "../../store/work-drafts";
import { Button, IconButton, Input, Select } from "../../ui/primitives";
import { useAddProject } from "./use-add-project";

const KEY = draftKey("task", "line");
const keep = (title: string) => keepWorkDraft(KEY, title ? { base: 0, fields: { title } } : null);

interface Refused {
  title: string;
  project: string;
  why: string;
}

/**
 * The line that adds a task at once and is ready for the next. What the Daemon
 * refuses goes back into it; when the next title is there by then, the
 * refused one waits below.
 */
export function QuickAdd({ project, onAdded }: { project: string; onAdded: (id: string) => void }) {
  const projects = useAppStore((s) => s.projects);
  const [target, setTarget] = useAddProject(project);
  const title = useWorkDraft(KEY)?.fields.title ?? "";
  const [problem, setProblem] = useState("");
  const [refused, setRefused] = useState<Refused[]>([]);
  const [told, setTold] = useState("");
  // One after another, so that the tasks get the order they were typed in.
  const last = useRef<Promise<void>>(Promise.resolve());

  const send = (text: string, to: string) => {
    last.current = last.current.then(async () => {
      try {
        const task = await createTask(to, { title: text });
        taskArrived(to, task);
        setTold(`#${task.number} ${task.title} 작업을 추가했습니다.`);
        onAdded(task.id);
      } catch (err) {
        const why = refusalText(err);
        if (workDraft(KEY)) return setRefused((list) => [...list, { title: text, project: to, why }]);
        keep(text);
        setProblem(why);
      }
    });
  };
  const add = () => {
    const text = title.trim();
    if (!text || !target) return;
    keep("");
    setProblem("");
    send(text, target);
  };
  const take = (item: Refused) => setRefused((list) => list.filter((r) => r !== item));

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
            setProblem("");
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
      {problem && (
        <p id="quick-add-problem" role="alert" className="text-[12px] text-danger break-words">
          추가하지 못했습니다. {problem}
        </p>
      )}
      {refused.map((item, i) => (
        <div key={i} role="alert" className="flex items-center gap-1 text-[12px]">
          <p className="flex-1 min-w-0 text-danger break-words">
            ‘{item.title}’ 작업을 추가하지 못했습니다. {item.why}
          </p>
          <Button
            size="xs"
            onClick={() => {
              take(item);
              send(item.title, item.project);
            }}
          >
            다시 시도
          </Button>
          <Button size="xs" variant="ghost" onClick={() => take(item)}>
            버리기
          </Button>
        </div>
      ))}
      <p role="status" className="sr-only">
        {told}
      </p>
    </div>
  );
}
