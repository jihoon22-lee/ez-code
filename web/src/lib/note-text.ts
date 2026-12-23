// What is typed in a note and not saved (a draft of store/work-drafts.ts),
// against the note as it is now. For each text that was changed the draft
// also keeps the text it was typed over: only so can it be told, even after a
// reload, whether that one was changed elsewhere meanwhile.
import type { WorkDraft } from "../store/work-drafts";
import type { Note, NoteChange } from "./work";

const FIELDS = ["title", "body"] as const;
export type NoteField = (typeof FIELDS)[number];
type NoteText = Pick<Note, NoteField | "revision">;

const WAS = { title: "titleWas", body: "bodyWas" } as const;

function without(draft: WorkDraft, field: NoteField): WorkDraft {
  const { [field]: _, [WAS[field]]: __, ...fields } = draft.fields;
  return { ...draft, fields };
}

/** A draft without a text is none. */
const orNone = (draft: WorkDraft): WorkDraft | null => (FIELDS.some((f) => draft.fields[f] !== undefined) ? draft : null);

/** The draft after a text was typed. One that is again what it was is no longer a change. */
export function typed(draft: WorkDraft | undefined, note: NoteText | undefined, field: NoteField, text: string): WorkDraft | null {
  const was = draft?.fields[WAS[field]] ?? note?.[field] ?? "";
  const rest = without(draft ?? { base: note?.revision ?? 0, fields: {} }, field);
  return orNone(text === was ? rest : { ...rest, fields: { ...rest.fields, [field]: text, [WAS[field]]: was } });
}

/** The texts that were changed here and, to something else, elsewhere. */
export function clashes(draft: WorkDraft, note: NoteText): NoteField[] {
  return FIELDS.filter((f) => {
    const mine = draft.fields[f];
    return mine !== undefined && note[f] !== mine && note[f] !== draft.fields[WAS[f]];
  });
}

/** What saving the draft changes of the note, `null` for nothing. */
export function changeOf(draft: WorkDraft, note: NoteText): NoteChange | null {
  const change: NoteChange = {};
  for (const f of FIELDS) if (draft.fields[f] !== undefined && draft.fields[f] !== note[f]) change[f] = draft.fields[f];
  return Object.keys(change).length ? change : null;
}

/** The user has seen the note as it is now and stays with the own text. */
export function keptOver(draft: WorkDraft, note: NoteText): WorkDraft {
  const fields = { ...draft.fields };
  for (const f of FIELDS) if (fields[f] !== undefined) fields[WAS[f]] = note[f];
  return { base: note.revision, fields };
}

/** The user takes the other text where both changed it. */
export function givenUp(draft: WorkDraft, note: NoteText): WorkDraft | null {
  return orNone(clashes(draft, note).reduce(without, draft));
}

/** What is left to save once `sent` was: what the user typed while it was on its way. */
export function leftAfter(draft: WorkDraft | undefined, sent: WorkDraft, saved: NoteText): WorkDraft | null {
  if (!draft) return null;
  const done = FIELDS.filter((f) => draft.fields[f] === sent.fields[f] || draft.fields[f] === saved[f]);
  return orNone(keptOver(done.reduce(without, draft), saved));
}

/** The lines in which two texts differ, without those they begin and end with alike. */
export function linesApart(a: string, b: string): { a: string; b: string; before: number; after: number } {
  const [as, bs] = [a.split("\n"), b.split("\n")];
  const shorter = Math.min(as.length, bs.length);
  let before = 0;
  while (before < shorter && as[before] === bs[before]) before += 1;
  let after = 0;
  while (after < shorter - before && as[as.length - 1 - after] === bs[bs.length - 1 - after]) after += 1;
  const rest = (lines: string[]) => lines.slice(before, lines.length - after).join("\n");
  return { a: rest(as), b: rest(bs), before, after };
}

/** Words that are only signs of Markdown: of a heading, a list, a check box, a table. */
const SIGN = /^(#{1,6}|[-*+>]|\[x?\]?|\]|:?-{3,}:?)$/;

/** A line of a note or a task for a list: without the signs of Markdown, and without a first line that is the title again. */
export function excerptText(item: { title: string; excerpt?: string }): string {
  const plain = (item.excerpt ?? "")
    .replace(/\[([^\]]+)\]\([^)\s]*\)/g, "$1")
    .replace(/\*\*|`/g, "")
    .split(/[\s|]+/)
    .filter((word) => word && !SIGN.test(word))
    .join(" ");
  return plain.startsWith(item.title) ? plain.slice(item.title.length).trim() : plain;
}
