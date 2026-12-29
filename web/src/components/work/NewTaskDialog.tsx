import { useState } from "react";
import { isImeEnter, shortcutLabel } from "../../lib/shortcuts";
import { createTask, PRIORITY_LABEL, type TaskDraft, type TaskPriority } from "../../lib/work";
import { useAppStore } from "../../store/app-store";
import { toast } from "../../store/toast-store";
import { useUI } from "../../store/ui-store";
import { taskArrived } from "../../store/work";
import { refusalText } from "../../store/work-actions";
import { attemptCreation, keepWorkDraft, workDraft } from "../../store/work-drafts";
import { DialogActions, Modal } from "../../ui/dialog";
import { Field, FormError, TextArea } from "../../ui/form";
import { Button, Input, Select } from "../../ui/primitives";
import { TaskDraftImport, taskDraftKey } from "./TaskDraftImport";
import { CriteriaInput } from "./CriteriaInput";
import { draftOf, keptForm, newTaskKey, openedForm, type NewTaskForm } from "./new-task-form";
import { useAddProject } from "./use-add-project";

/**
 * Adds a task, filled with what is known. What is typed is kept until it is
 * added or thrown away on purpose, so closing the dialog loses nothing.
 */
export function NewTaskDialog({ project = "", draft, onClose }: { project?: string; draft?: Partial<TaskDraft>; onClose: () => void }) {
  const [target, remember] = useAddProject(project);
  const base = newTaskKey(draft);
  const key = taskDraftKey(base, target);
  return <TaskForm key={key} draftKey={key} base={base} target={target} fixed={Boolean(project)} draft={draft} onClose={onClose} remember={remember} />;
}

function TaskForm({ draftKey: key, base, target, fixed, draft, onClose, remember }: {
  draftKey: string; base: string; target: string; fixed: boolean; draft?: Partial<TaskDraft>;
  onClose: () => void; remember: (id: string) => void;
}) {
  const projects = useAppStore((s) => s.projects);
  const [found, setFound] = useState(() => workDraft(key));
  const [form, setForm] = useState(() => openedForm(draft, found));
  const [busy, setBusy] = useState(false);
  const [problem, setProblem] = useState("");

  const put = (next: NewTaskForm) => {
    setForm(next);
    setProblem("");
    keepWorkDraft(key, keptForm({ ...next, project: target }));
  };
  const set = (patch: Partial<NewTaskForm>) => put({ ...form, ...patch });

  const add = async (assign: boolean) => {
    if (busy) return;
    if (!target || !projects.some((p) => p.id === target)) return setProblem("등록된 프로젝트를 선택하세요.");
    if (!form.title.trim()) return setProblem("제목을 입력하세요.");
    setBusy(true);
    setProblem("");
    try {
      const input = draftOf(form, draft);
      if (!workDraft(key)) keepWorkDraft(key, keptForm({ ...form, project: target }));
      const task = await createTask(target, input, attemptCreation(key, target, input).id);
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
    <Modal open onOpenChange={(open) => !open && !busy && onClose()} title="작업 추가" description={projects.length < 2 ? undefined : fixed ? `${name} 프로젝트에 추가합니다.` : "프로젝트를 바꾸면 작성 중인 초안은 원래 프로젝트에 남습니다."} className="max-w-xl">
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
        {!fixed && projects.length > 1 && (
          <Field label="프로젝트">
            <Select
              className="w-full"
              value={target}
              disabled={busy}
              onChange={(e) => remember(e.target.value)}
            >
              {projects.map((p) => (
                <option key={p.id} value={p.id}>
                  {p.name}
                </option>
              ))}
            </Select>
          </Field>
        )}
        <Field label="제목">
          <Input autoFocus value={form.title} disabled={busy} aria-invalid={Boolean(problem) && !form.title.trim()} onChange={(e) => set({ title: e.target.value })} />
        </Field>
        {!busy && !form.title && !form.body && !form.criteria.some(Boolean) && !draft?.links?.length && (
          <TaskDraftImport base={base} target={target} onCopy={(copied) => {
            setFound(copied);
            setForm(openedForm({}, copied));
            setProblem("");
          }} />
        )}
        <Field label="내용 (Markdown)">
          <TextArea
            rows={5}
            value={form.body}
            disabled={busy}
            placeholder="무엇을 왜 하는지, 참고할 파일이나 제약을 적으면 맡은 에이전트가 함께 읽습니다."
            onChange={(e) => set({ body: e.target.value })}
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
        <FormError>{problem}</FormError>
        <DialogActions>
          <span className="mr-auto text-[12px] text-faint pointer-coarse:hidden">{shortcutLabel("Enter")}로 추가</span>
          <Button disabled={busy} onClick={() => void add(true)}>
            추가하고 맡기기
          </Button>
          <Button variant="primary" disabled={busy} onClick={() => void add(false)}>
            {busy ? "추가하는 중…" : "추가"}
          </Button>
        </DialogActions>
      </form>
    </Modal>
  );
}
