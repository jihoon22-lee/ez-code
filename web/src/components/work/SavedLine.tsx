// A line of a task that is edited where it stands: Enter or leaving it saves,
// Escape puts it back. What is not saved stays in the field, with the reason
// and the ways out below it.
import { useRef, useState } from "react";
import { isImeEnter } from "../../lib/shortcuts";
import { cn } from "../../lib/utils";
import { keepWorkDraft } from "../../store/work-drafts";
import { ConflictChoice } from "./ConflictChoice";
import { GrowingText } from "./GrowingText";
import { Trouble } from "./detail-parts";
import type { Outcome } from "./task-editor";
import { keepText, textDraft, textSaved, useTextDraft } from "./use-text-draft";

export function SavedLine({
  draft: key,
  base,
  value,
  label,
  onSave,
  className,
}: {
  /** Where the unsaved text is kept. */
  draft: string;
  /** The revision of the task. */
  base: number;
  /** What is saved. */
  value: string;
  label: string;
  onSave: (text: string, known: string) => Promise<Outcome<string | null>>;
  className?: string;
}) {
  const draft = useTextDraft(key);
  const [focused, setFocused] = useState(false);
  const [failed, setFailed] = useState<{ problem?: string; theirs?: string }>();
  const saving = useRef("");
  const [busy, setBusy] = useState(false);

  const giveUp = () => {
    keepWorkDraft(key, null);
    setFailed(undefined);
  };

  async function save(known?: string) {
    const typed = textDraft(key);
    if (!typed || saving.current === typed.text) return;
    if (!typed.text.trim()) return giveUp();
    saving.current = typed.text;
    setBusy(true);
    setFailed(undefined);
    const outcome = await onSave(typed.text.trim(), known ?? typed.was);
    if (saving.current === typed.text) {
      saving.current = "";
      setBusy(false);
    }
    if (outcome.ok) {
      textSaved(key, typed.text);
      return setFailed(undefined);
    }
    const left = textDraft(key);
    if (!left) return;
    keepText(key, base, left.text, left.was);
    // Nothing is left to save when the user has put the old text back.
    if (left.text === left.was) return;
    if ("problem" in outcome) setFailed({ problem: outcome.problem });
    else if (outcome.theirs !== null) setFailed({ theirs: outcome.theirs });
  }

  const left = draft && !focused && !busy;
  return (
    <div className="flex-1 min-w-0 space-y-2">
      <GrowingText
        aria-label={label}
        value={draft?.text ?? value}
        spellCheck={false}
        onChange={(e) => {
          const text = e.target.value.replace(/\s*\n\s*/g, " ");
          const was = draft?.was ?? value;
          // While a save is out, also the old text is something to save: the answer decides what it is compared with.
          if (saving.current) keepWorkDraft(key, { base, fields: { text, was } });
          else keepText(key, base, text, was);
          setFailed(undefined);
        }}
        onFocus={() => setFocused(true)}
        onBlur={() => {
          setFocused(false);
          if (!failed) void save();
        }}
        onKeyDown={(e) => {
          if (isImeEnter(e)) return;
          if (e.key === "Enter") {
            e.preventDefault();
            void save();
          } else if (e.key === "Escape") {
            e.preventDefault();
            giveUp();
          }
        }}
        className={cn("bg-transparent border-transparent hover:border-border focus:border-accent focus:bg-bg", className)}
      />
      {failed?.theirs !== undefined && draft ? (
        <ConflictChoice mine={draft.text} theirs={failed.theirs} onMine={() => void save(failed.theirs)} onTheirs={giveUp} />
      ) : failed?.problem ? (
        <Trouble text={failed.problem} action="다시 시도" onAction={() => void save()} other="되돌리기" onOther={giveUp} />
      ) : left ? (
        <Trouble quiet text="저장하지 않은 글입니다." action="저장" onAction={() => void save()} other="되돌리기" onOther={giveUp} />
      ) : null}
    </div>
  );
}
