// The note that is open: what is saved of it, what is typed over that, and
// the way from one to the other. What was changed elsewhere meanwhile is
// never overwritten unseen: `clash` then holds the texts, and the user picks.
import { useCallback, useEffect, useRef, useState } from "react";
import { ApiError } from "../../lib/api";
import { changeOf, clashes, givenUp, keptOver, leftAfter, typed, type NoteField } from "../../lib/note-text";
import { createNote, fetchNote, TASK_CHANGED, updateNote, type Note, type NoteChange } from "../../lib/work";
import { useAppStore } from "../../store/app-store";
import { toast } from "../../store/toast-store";
import { noteArrived, useListedNotes } from "../../store/work";
import { refusalText } from "../../store/work-actions";
import { attemptCreation, draftKey, keepWorkDraft, useWorkDraft, workDraft, type WorkDraft } from "../../store/work-drafts";

/** A note that other changes keep coming to is not tried for ever. */
const TRIES = 4;

export function useNoteEditor({ project, id, onMade }: { project: string; id: string; onMade: (project: string, id: string) => void }) {
  const key = draftKey("note", id);
  const draft = useWorkDraft(key);
  const row = useListedNotes(project).find((n) => n.id === id);
  const [note, setNote] = useState<Note>();
  const [problem, setProblem] = useState<{ gone: boolean; text: string }>();
  const [refusal, setRefusal] = useState("");
  const [saving, setSaving] = useState(false);
  const [thrown, setThrown] = useState<WorkDraft>();
  /** Where a new note goes; one that comes back goes where it was meant to. */
  const [home, setHome] = useState(() => {
    const meant = id ? undefined : draft?.fields.project;
    return meant && useAppStore.getState().projects.some((p) => p.id === meant) ? meant : project;
  });
  const [attempt, setAttempt] = useState(0);
  /** `note` for what runs between two renders. */
  const latest = useRef<Note>(undefined);
  const writes = useRef<Promise<unknown>>(Promise.resolve());

  const take = useCallback((next: Note): Note => {
    const known = latest.current;
    // An answer that a later one overtook.
    if (known?.id === next.id && (next.revision < known.revision || next.updated < known.updated)) return known;
    latest.current = next;
    setNote(next);
    setProblem(undefined);
    return next;
  }, []);

  // Read when it opens, and again when its row says that there is a newer one or none.
  const revision = row?.revision ?? 0;
  const updated = row?.updated ?? 0;
  useEffect(() => {
    if (!id) return;
    const known = latest.current;
    if (known?.id === id && revision && revision <= known.revision && updated <= known.updated) return;
    const abort = new AbortController();
    fetchNote(project, id, abort.signal).then(take, (err) => {
      if (!abort.signal.aborted) setProblem({ gone: err instanceof ApiError && err.status === 404, text: refusalText(err) });
    });
    return () => abort.abort();
  }, [project, id, revision, updated, attempt, take]);

  /**
   * Changes the note as it is now: one write after another, each made from
   * what the one before left. When it was changed elsewhere it is read again
   * and `change` asked once more; `null` is no change.
   */
  function write(change: (now: Note) => NoteChange | null): Promise<Note> {
    const run = async () => {
      for (let tries = 1; ; tries += 1) {
        const now = latest.current!;
        const wanted = change(now);
        if (!wanted) return now;
        try {
          const saved = take(await updateNote(project, now.id, now.revision, wanted));
          noteArrived(project, saved);
          return saved;
        } catch (err) {
          if (!(err instanceof ApiError) || err.code !== TASK_CHANGED || tries === TRIES) throw err;
          take(await fetchNote(project, now.id));
        }
      }
    };
    const done = writes.current.then(run);
    writes.current = done.catch(() => undefined);
    return done;
  }

  const gone = Boolean(problem?.gone);

  /** Saves what is typed; as a new note when there is none, or none any more. */
  async function save() {
    const sent = workDraft(key);
    if (!sent || saving || (id && !gone && !latest.current)) return;
    setSaving(true);
    setRefusal("");
    setThrown(undefined);
    try {
      if (!id || gone) {
        const text = (field: NoteField) => sent.fields[field] ?? latest.current?.[field] ?? "";
        const at = id ? project : home;
        const input = { title: text("title"), body: text("body") };
        const made = await createNote(at, input, attemptCreation(key, at, input).id);
        const left = leftAfter(workDraft(key), sent, made);
        keepWorkDraft(key, null);
        if (left) keepWorkDraft(draftKey("note", made.id), left);
        take(made);
        noteArrived(at, made);
        onMade(at, made.id);
      } else {
        let clashed = false;
        const saved = await write((now) => {
          clashed = clashes(sent, now).length > 0;
          return clashed ? null : changeOf(sent, now);
        });
        if (!clashed) keepWorkDraft(key, leftAfter(workDraft(key), sent, saved));
      }
    } catch (err) {
      if (err instanceof ApiError && err.status === 404 && id) setProblem({ gone: true, text: refusalText(err) });
      else setRefusal(refusalText(err));
    } finally {
      setSaving(false);
    }
  }

  async function pin(pinned: boolean) {
    try {
      await write((now) => (Boolean(now.pinned) === pinned ? null : { pinned }));
    } catch (err) {
      toast(pinned ? "메모를 고정하지 못했습니다" : "메모의 고정을 풀지 못했습니다", "error", refusalText(err));
    }
  }

  const clash = draft && note && !gone ? clashes(draft, note) : [];
  return {
    /** As it is saved; `undefined` until it is read, and for a new one. */
    note,
    title: draft?.fields.title ?? note?.title ?? "",
    body: draft?.fields.body ?? note?.body ?? "",
    draft,
    clash,
    /** Why the note could not be read, or that it is gone. */
    problem,
    refusal,
    saving,
    /** The text that was thrown away last can be taken back until something else is typed or saved. */
    thrown: Boolean(thrown),
    type(field: NoteField, text: string) {
      setThrown(undefined);
      setRefusal("");
      const next = typed(draft, note, field, text);
      keepWorkDraft(key, next && !id ? { ...next, fields: { ...next.fields, project: home } } : next);
    },
    home,
    moveTo(to: string) {
      setHome(to);
      if (draft) keepWorkDraft(key, { ...draft, fields: { ...draft.fields, project: to } });
    },
    save,
    pin,
    retry() {
      setProblem(undefined);
      setAttempt((n) => n + 1);
    },
    throwAway() {
      setThrown(draft);
      setRefusal("");
      keepWorkDraft(key, null);
    },
    takeBack() {
      if (thrown) keepWorkDraft(key, thrown);
      setThrown(undefined);
    },
    keepMine() {
      if (!draft || !note) return;
      keepWorkDraft(key, keptOver(draft, note));
      void save();
    },
    takeTheirs() {
      if (!draft || !note) return;
      setThrown(draft);
      keepWorkDraft(key, givenUp(draft, note));
    },
  };
}
