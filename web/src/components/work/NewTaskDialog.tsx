import { useState, type ReactNode } from "react";
import { isImeEnter, shortcutLabel } from "../../lib/shortcuts";
import { cn } from "../../lib/utils";
import { createTask, PRIORITY_LABEL, type TaskDraft, type TaskPriority } from "../../lib/work";
import { useAppStore } from "../../store/app-store";
import { toast } from "../../store/toast-store";
import { useUI } from "../../store/ui-store";
import { taskArrived } from "../../store/work";
import { refusalText } from "../../store/work-actions";
import { keepWorkDraft, workDraft } from "../../store/work-drafts";
import { Modal } from "../../ui/dialog";
import { Button, Input, Select } from "../../ui/primitives";
import { CriteriaInput } from "./CriteriaInput";
import { draftOf, keptForm, newTaskKey, openedForm, type NewTaskForm } from "./new-task-form";
import { useAddProject } from "./use-add-project";

/**
 * Adds a task, filled with what is known. What is typed is kept until it is
 * added or thrown away on purpose, so closing the dialog loses nothing.
 */
export function NewTaskDialog({ project = "", draft, onClose }: { project?: string; draft?: Partial<TaskDraft>; onClose: () => void }) {
  const projects = useAppStore((s) => s.projects);
  const key = newTaskKey(draft);
  const [found, setFound] = useState(() => workDraft(key));
  const [form, setForm] = useState(() => openedForm(draft, found));
  const [remembered, remember] = useAddProject(project);
  const target = project || (projects.some((p) => p.id === form.project) ? form.project : remembered);
  const [busy, setBusy] = useState(false);
  const [problem, setProblem] = useState("");

  const put = (next: NewTaskForm) => {
    setForm(next);
    setProblem("");
    keepWorkDraft(key, keptForm(next));
  };
  const set = (patch: Partial<NewTaskForm>) => put({ ...form, ...patch });

  const add = async (assign: boolean) => {
    if (busy) return;
    if (!form.title.trim()) return setProblem("제목을 입력하세요.");
    setBusy(true);
    setProblem("");
    try {
      const task = await createTask(target, draftOf(form, draft));
      keepWorkDraft(key, null);
      taskArrived(target, task);
      const ui = useUI.getState();
      if (assign) return ui.setWorkDialog({ kind: "assign", task: { ...task, project: target } });
      onClose();
      toast(`#${task.number} 작업을 추가했습니다`, "success", task.title, {
        label: "열기",
        run: () => ui.openWork(undefined, { kind: "task", project: target, id: task.id }),
      });
    } catch (err) {
      setProblem(refusalText(err));
      setBusy(false);
    }
  };

  const name = projects.find((p) => p.id === target)?.name;
  return (
    <Modal open onOpenChange={(open) => !open && !busy && onClose()} title="작업 추가" description={project && projects.length > 1 ? `${name} 프로젝트에 추가합니다.` : undefined} className="max-w-xl">
      <form
        className="space-y-3.5"
        onSubmit={(e) => e.preventDefault()}
        onKeyDown={(e) => {
          if (e.key !== "Enter" || !(e.ctrlKey || e.metaKey) || isImeEnter(e)) return;
          e.preventDefault();
          void add(false);
        }}
      >
        {found && (
          <div className="flex items-center justify-between gap-2 rounded-md border border-border bg-panel2 pl-2.5 pr-1 py-1 text-[12px] text-dim">
            <span>지난번에 쓰던 내용입니다.</span>
            <Button
              size="xs"
              variant="ghost"
              onClick={() => {
                setFound(undefined);
                put(openedForm(draft));
              }}
            >
              버리기
            </Button>
          </div>
        )}
        <Field label="제목">
          <Input autoFocus value={form.title} disabled={busy} aria-invalid={Boolean(problem) && !form.title.trim()} onChange={(e) => set({ title: e.target.value })} />
        </Field>
        {!project && projects.length > 1 && (
          <Field label="프로젝트">
            <Select
              className="w-full"
              value={target}
              disabled={busy}
              onChange={(e) => {
                remember(e.target.value);
                set({ project: e.target.value });
              }}
            >
              {projects.map((p) => (
                <option key={p.id} value={p.id}>
                  {p.name}
                </option>
              ))}
            </Select>
          </Field>
        )}
        <Field label="내용 (Markdown)">
          <textarea
            rows={5}
            value={form.body}
            disabled={busy}
            placeholder="무엇을 왜 하는지, 참고할 파일이나 제약을 적으면 맡은 에이전트가 함께 읽습니다."
            onChange={(e) => set({ body: e.target.value })}
            className="w-full resize-y rounded-md border border-border bg-bg px-2.5 py-2 text-[13px] leading-relaxed text-text outline-none placeholder:text-faint focus:border-accent"
          />
        </Field>
        <fieldset>
          <legend className="mb-1 text-[12px] font-medium text-dim">완료 조건</legend>
          <CriteriaInput lines={form.criteria} disabled={busy} onChange={(criteria) => set({ criteria })} />
        </fieldset>
        <div className="grid grid-cols-2 sm:grid-cols-3 gap-2">
          <Field label="우선순위" className="col-span-2 sm:col-span-1">
            <Select className="w-full" value={form.priority} disabled={busy} onChange={(e) => set({ priority: Number(e.target.value) as TaskPriority })}>
              {([1, 0, -1] as const).map((p) => (
                <option key={p} value={p}>
                  {PRIORITY_LABEL[p]}
                </option>
              ))}
            </Select>
          </Field>
          <Field label="시작일">
            <Input type="date" value={form.starts} disabled={busy} onChange={(e) => set({ starts: e.target.value })} />
          </Field>
          <Field label="마감일">
            <Input type="date" value={form.due} disabled={busy} onChange={(e) => set({ due: e.target.value })} />
          </Field>
        </div>
        {problem && (
          <p role="alert" className="text-[12.5px] text-danger break-words">
            {problem}
          </p>
        )}
        <div className="flex items-center justify-end gap-2 pt-1">
          <span className="mr-auto text-[12px] text-faint pointer-coarse:hidden">{shortcutLabel("Enter")}로 추가</span>
          <Button disabled={busy} onClick={() => void add(true)}>
            추가하고 맡기기
          </Button>
          <Button variant="primary" disabled={busy} onClick={() => void add(false)}>
            {busy ? "추가하는 중…" : "추가"}
          </Button>
        </div>
      </form>
    </Modal>
  );
}

function Field({ label, className, children }: { label: string; className?: string; children: ReactNode }) {
  return (
    <label className={cn("block min-w-0 space-y-1", className)}>
      <span className="text-[12px] font-medium text-dim">{label}</span>
      {children}
    </label>
  );
}
