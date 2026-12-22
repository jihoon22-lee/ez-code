import type { GeneratedSurfaceEntry, SurfaceDocument } from "./types";

export type SurfaceField = NonNullable<SurfaceDocument["fields"]>[number];

function fieldDefault(field: SurfaceField): string {
  if (field.type === "checkbox") return "false";
  if ((field.type === "radio" || field.type === "select") && field.options && field.options.length > 0) return field.options[0];
  return "";
}

function accepts(field: SurfaceField, value: string): boolean {
  if (field.type === "checkbox") return value === "true" || value === "false";
  if (field.type === "multiselect") {
    if (value === "") return true;
    if (!field.options || field.options.length === 0) return true;
    const parts = value.split(",").map((s) => s.trim()).filter(Boolean);
    return parts.length > 0 && parts.every((part) => field.options!.includes(part));
  }
  if (field.options && field.options.length > 0) return field.options.includes(value);
  return true;
}

/**
 * The values a pending form shows and sends: what the user entered, by field
 * ID, and the default of every field they have not touched. The form's
 * document is a new object on every surface refetch, so the values are derived
 * from `entered` instead of being reset whenever the document changes; a field
 * that appears later gets its default, a removed one is dropped.
 */
export function formValuesFor(fields: readonly SurfaceField[], entered: Readonly<Record<string, string>>): Record<string, string> {
  const values: Record<string, string> = {};
  for (const field of fields) {
    const value = entered[field.id];
    values[field.id] = value !== undefined && accepts(field, value) ? value : fieldDefault(field);
  }
  return values;
}

/** A new version of a surface is a new form: its draft starts empty. */
export function formDraftKey(entry: Pick<GeneratedSurfaceEntry, "session" | "id" | "version">): string {
  return `${entry.session}\n${entry.id}\n${entry.version ?? ""}`;
}

/**
 * What was entered into pending forms, kept outside the card: the transcript
 * unmounts a card that scrolls out of view and remounts it when its tool call
 * arrives, and neither may cost the user what they typed.
 */
export function createFormDrafts(limit: number) {
  const drafts = new Map<string, Record<string, string>>();
  return {
    get(key: string): Record<string, string> | undefined {
      return drafts.get(key);
    },
    set(key: string, entered: Record<string, string>) {
      drafts.delete(key);
      drafts.set(key, entered);
      if (drafts.size > limit) drafts.delete(drafts.keys().next().value as string);
    },
    delete(key: string) {
      drafts.delete(key);
    },
  };
}

export const formDrafts = createFormDrafts(64);
