// What the forms on the way of a change have in common.
import { useState, type FormEvent, type KeyboardEvent, type ReactNode } from "react";
import { CircleCheck, TriangleAlert } from "lucide-react";
import { isImeEnter } from "../../lib/shortcuts";
import { keepWorkDraft, useWorkDraft, workDraft } from "../../store/work-drafts";
import { DialogActions } from "../../ui/dialog";
import { Button } from "../../ui/primitives";

type Fields<K extends string> = Partial<Record<K, string>>;

/**
 * What the user typed in a dialog, kept until it is used: closing it loses
 * nothing. A field that was not typed in is not there, and follows what the
 * dialog offers for it.
 */
export function useTyped<K extends string>(key: string) {
  const fields = (useWorkDraft(key)?.fields ?? {}) as Fields<K>;
  const [found, setFound] = useState(() => workDraft(key) !== undefined);
  const forget = () => {
    setFound(false);
    keepWorkDraft(key, null);
  };
  return {
    fields,
    type: (patch: Fields<K>) => keepWorkDraft(key, { base: 0, fields: { ...workDraft(key)?.fields, ...patch } as Record<string, string> }),
    forget,
    /** Says at the top of the dialog that its text is from the last time. */
    note: found && Object.keys(fields).length > 0 && (
      <div className="flex items-center justify-between gap-2 rounded-md border border-border bg-panel2 py-1 pl-2.5 pr-1 text-[12px] text-dim">
        <span>지난번에 쓰던 내용입니다.</span>
        <Button size="xs" variant="ghost" onClick={forget}>
          버리기
        </Button>
      </div>
    ),
  };
}

/** A form that its button sends, or Ctrl/⌘+Enter; never Enter alone, which may only end a composition. */
export const sentBy = (send: () => void) => ({
  onSubmit: (e: FormEvent) => e.preventDefault(),
  onKeyDown: (e: KeyboardEvent) => {
    if (e.key !== "Enter" || !(e.ctrlKey || e.metaKey) || isImeEnter(e)) return;
    e.preventDefault();
    send();
  },
});

export function Check({ checked, disabled, onChange, children }: { checked: boolean; disabled: boolean; onChange: (checked: boolean) => void; children: ReactNode }) {
  return (
    <label className="flex min-h-8 cursor-pointer items-center gap-2 text-[12.5px] text-text">
      <input type="checkbox" checked={checked} disabled={disabled} onChange={(e) => onChange(e.target.checked)} className="accent-accent" />
      {children}
    </label>
  );
}

/** What to know before the step; it does not keep the user from it. */
export function Warnings({ children }: { children: readonly ReactNode[] }) {
  if (!children.length) return null;
  return (
    <ul className="space-y-1 rounded-md border border-warning/35 bg-warning/10 px-2.5 py-2 text-[12px] text-warning">
      {children.map((text, i) => (
        <li key={i} className="flex gap-1.5">
          <TriangleAlert size={12} aria-hidden className="mt-[3px] shrink-0" />
          <span className="min-w-0 break-words">{text}</span>
        </li>
      ))}
    </ul>
  );
}

/** For what stands in the place of a form that is done: it takes the focus that went with the form, and none from elsewhere. */
export const takesFocus = (el: HTMLElement | null) => {
  if (el && document.activeElement === document.body) el.focus({ preventScroll: true });
};

/** In the place of the form once it is done: what came of it, and with `next` what comes next. */
export function Done({ children, next, onClose }: { children: ReactNode; next?: ReactNode; onClose: () => void }) {
  return (
    <div className="space-y-3.5">
      {/* Not a button: Enter may still be held down. */}
      <div ref={takesFocus} tabIndex={-1} role="status" className="flex gap-2 text-13 text-text outline-none">
        <CircleCheck size={14} aria-hidden className="mt-[3px] shrink-0 text-success" />
        <div className="min-w-0 flex-1 space-y-1">{children}</div>
      </div>
      <DialogActions>
        <Button variant="ghost" onClick={onClose}>
          닫기
        </Button>
        {next}
      </DialogActions>
    </div>
  );
}

/** A dialog that cannot begin yet. */
export function Reading({ children }: { children: ReactNode }) {
  return (
    <p role="status" className="py-2 text-[12.5px] text-dim">
      {children}
    </p>
  );
}
