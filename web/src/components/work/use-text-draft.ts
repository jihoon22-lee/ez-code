// A text of a task that is being written: kept until it is saved or given up,
// also when the panel closes, together with the text it began from. Without
// that one nobody could tell later whether somebody else changed it.
import { draftKey, keepWorkDraft, useWorkDraft, workDraft } from "../../store/work-drafts";

export interface TextDraft {
  text: string;
  /** What was saved when the user began. */
  was: string;
}

/** Of a task's text, by the name of the field. */
export const textKey = (task: string, field: string) => `${draftKey("task", task)}/${field}`;

export function textDraft(key: string): TextDraft | undefined {
  const fields = workDraft(key)?.fields;
  return fields && { text: fields.text ?? "", was: fields.was ?? "" };
}

/** Text that says nothing else than what is saved is no draft. */
export function keepText(key: string, base: number, text: string, was: string) {
  keepWorkDraft(key, text === was ? null : { base: workDraft(key)?.base ?? base, fields: { text, was } });
}

/** The text was saved. One the user went on writing meanwhile stays. */
export function dropText(key: string, saved: string) {
  if (textDraft(key)?.text === saved) keepWorkDraft(key, null);
}

export function useTextDraft(key: string): TextDraft | undefined {
  useWorkDraft(key);
  return textDraft(key);
}
