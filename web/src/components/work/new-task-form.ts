// What is typed in the 작업 추가 dialog, and how it is kept while the dialog is closed.
import type { TaskDraft, TaskPriority } from "../../lib/work";
import { draftKey, type WorkDraft } from "../../store/work-drafts";

export interface NewTaskForm {
  /** "" until the user has chosen one. */
  project: string;
  title: string;
  body: string;
  /** One line each; the last may be empty, as the place to go on. */
  criteria: readonly string[];
  priority: TaskPriority;
  starts: string;
  due: string;
}

const hasText = (form: Pick<TaskDraft, "title" | "body" | "criteria">) => Boolean(form.title.trim() || form.body?.trim() || form.criteria?.some((c) => c.trim()));

/**
 * Where the text of the dialog is kept. A task that begins with a text (that
 * of a message, say) has a place of its own: neither it nor what the user was
 * writing takes the place of the other.
 */
export function newTaskKey(given: Partial<TaskDraft> = {}): string {
  const from = hasText({ title: "", ...given }) ? `new from ${given.title ?? ""}\n${given.body ?? ""}`.slice(0, 200) : "";
  return draftKey("task", from);
}

/** The dialog as it opens: what was typed before, and over it the days and the priority it is opened with. */
export function openedForm(given: Partial<TaskDraft> = {}, kept?: WorkDraft): NewTaskForm {
  const { fields = {} } = kept ?? {};
  const priority = Number(fields.priority ?? 0);
  return {
    project: fields.project ?? "",
    title: fields.title ?? given.title ?? "",
    body: fields.body ?? given.body ?? "",
    criteria: fields.criteria?.split("\n") ?? given.criteria ?? [],
    priority: given.priority ?? (priority === 1 || priority === -1 ? priority : 0),
    starts: given.starts ?? fields.starts ?? "",
    due: given.due ?? fields.due ?? "",
  };
}

/** What to keep of the form; nothing while no text is in it. */
export function keptForm(form: NewTaskForm): WorkDraft | null {
  if (!hasText({ ...form, criteria: [...form.criteria] })) return null;
  return { base: 0, fields: { ...form, criteria: form.criteria.join("\n"), priority: String(form.priority) } };
}

/** What is sent: the form, with what else the dialog was opened with (links, a state). */
export function draftOf(form: NewTaskForm, given: Partial<TaskDraft> = {}): TaskDraft {
  return {
    ...given,
    title: form.title.trim(),
    body: form.body,
    criteria: form.criteria.map((c) => c.trim()).filter(Boolean),
    priority: form.priority,
    starts: form.starts,
    due: form.due,
  };
}
