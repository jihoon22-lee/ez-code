// What the user typed about a task or a note and has not saved. It is kept
// apart from the view it is typed in: closing the panel, opening another
// task, another screen or a reload of the tab loses none of it. Per tab.
import { create } from "zustand";
import { useShallow } from "zustand/react/shallow";
import { newRequestID, sha256Hex } from "../request-id";
import { createDebounce } from "../lib/coalesce";
import { safeStorage, trySetItem } from "../lib/safe-storage";

export interface WorkDraft {
  /** The revision the text was written on; 0 for something new. */
  base: number;
  /** Survives an unanswered create, even across a reload of this tab. */
  creation?: { id: string; digest: string };
  /** Only this page may be sending it. A reload offers a manual retry. */
  sending?: true;
  fields: Readonly<Record<string, string>>;
}

/** `new` in the place of the ID for one that is not made yet. */
export const draftKey = (kind: "task" | "comment" | "note", id: string) => `${kind}:${id || "new"}`;

const STORAGE_KEY = "ez-code-work-drafts-v1";
/** The oldest go first. */
const LIMIT = 50;

type Drafts = Readonly<Record<string, WorkDraft>>;

function stored(): Drafts {
  try {
    const parsed: unknown = JSON.parse(safeStorage(undefined, "sessionStorage")?.getItem(STORAGE_KEY) ?? "{}");
    if (!parsed || typeof parsed !== "object") return {};
    return Object.fromEntries(
      Object.entries(parsed as Record<string, Partial<WorkDraft> | null>).flatMap(([key, draft]) => {
        const fields = Object.entries(draft?.fields ?? {}).filter((entry): entry is [string, string] => typeof entry[1] === "string");
        const creation = draft?.creation;
        const attempt = typeof creation?.id === "string" && /^[0-9a-f]{32}$/.test(creation.id) && typeof creation.digest === "string" && /^[0-9a-f]{64}$/.test(creation.digest) ? { creation } : {};
        return typeof draft?.base === "number" && fields.length ? [[key, { base: draft.base, ...attempt, fields: Object.fromEntries(fields) }]] : [];
      }),
    );
  } catch {
    return {};
  }
}

const useDrafts = create<{ drafts: Drafts }>(() => ({ drafts: stored() }));

function save() {
  saving.cancel();
  trySetItem(safeStorage(undefined, "sessionStorage"), STORAGE_KEY, JSON.stringify(useDrafts.getState().drafts));
}
const saving = createDebounce(save, 400);

if (typeof window !== "undefined") {
  window.addEventListener("pagehide", save);
  // A phone that puts the browser in the background often gives no pagehide.
  document.addEventListener("visibilitychange", () => document.visibilityState === "hidden" && save());
}

/** What was typed under a key and not saved. */
export function useWorkDraft(key: string): WorkDraft | undefined {
  return useDrafts((s) => s.drafts[key]);
}

/** One field of it, for what is not drawn again while the others are typed. */
export const useWorkDraftField = (key: string, field: string): string | undefined => useDrafts((s) => s.drafts[key]?.fields[field]);

/** The keys that begin so and have something typed. */
export const useWorkDraftKeys = (prefix: string): string[] => useDrafts(useShallow((s) => Object.keys(s.drafts).filter((key) => key.startsWith(prefix))));

export const useUnansweredCreations = (prefix: string) =>
  useDrafts(useShallow((s) => Object.keys(s.drafts).filter((key) => key.startsWith(prefix) && !s.drafts[key].sending && s.drafts[key].creation)));

export const workDraft = (key: string): WorkDraft | undefined => useDrafts.getState().drafts[key];

/** Keeps what is typed; `null` once it is saved or thrown away. */
export function keepWorkDraft(key: string, draft: WorkDraft | null) {
  const { [key]: _, ...others } = useDrafts.getState().drafts;
  const kept = Object.entries(others).slice(draft ? 1 - LIMIT : -LIMIT);
  useDrafts.setState({ drafts: Object.fromEntries(draft ? [...kept, [key, draft]] : kept) });
  if (draft && !draft.creation) saving.call();
  else save();
}

/** Only an unchanged request retries. Saving or discarding the draft
 * removes its ID, so two deliberate creations may have identical text. */
export function attemptCreation(key: string, project: string, input: unknown) {
  const draft = workDraft(key);
  const digest = sha256Hex(JSON.stringify([project, input]));
  if (draft?.creation?.digest === digest) return draft.creation;
  const creation = { id: newRequestID(), digest };
  if (draft) keepWorkDraft(key, { ...draft, creation });
  return creation;
}
