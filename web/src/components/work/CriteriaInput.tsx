import { useLayoutEffect, useRef, type KeyboardEvent } from "react";
import { Circle, Plus, X } from "lucide-react";
import { isImeEnter } from "../../lib/shortcuts";
import { Button, IconButton, Input } from "../../ui/primitives";
import { breakLine, dropLine, pasteLines, type LineEdit } from "./criteria-lines";

/** Criteria as lines: Enter makes the next, Backspace in an empty one removes it, several pasted lines make several. */
export function CriteriaInput({ lines, onChange, disabled }: { lines: readonly string[]; onChange: (lines: string[]) => void; disabled?: boolean }) {
  const list = useRef<HTMLUListElement>(null);
  // The line an edit goes on in may be drawn only now.
  const cursor = useRef<LineEdit>(undefined);
  useLayoutEffect(() => {
    const edit = cursor.current;
    cursor.current = undefined;
    if (!edit) return;
    const field = list.current?.querySelectorAll("input")[edit.line];
    field?.focus();
    field?.setSelectionRange(edit.at, edit.at);
  }, [lines]);
  const make = (edit: LineEdit) => {
    cursor.current = edit;
    onChange(edit.lines);
  };

  const onKeyDown = (e: KeyboardEvent<HTMLInputElement>, i: number) => {
    // With Ctrl or ⌘ it is the dialog's.
    if (isImeEnter(e) || e.ctrlKey || e.metaKey) return;
    const field = e.currentTarget;
    if (e.key === "Enter") {
      e.preventDefault();
      // An empty line is where the next criterion goes already.
      if (field.value.trim()) make(breakLine(lines, i, field.selectionStart ?? field.value.length));
    } else if (e.key === "Backspace" && !field.value) {
      e.preventDefault();
      make(dropLine(lines, i));
    } else if ((e.key === "ArrowUp" || e.key === "ArrowDown") && !e.shiftKey) {
      const next = list.current?.querySelectorAll("input")[i + (e.key === "ArrowUp" ? -1 : 1)];
      if (!next) return;
      e.preventDefault();
      next.focus();
    }
  };

  return (
    <div>
      <ul ref={list} className="space-y-1.5 empty:hidden">
        {lines.map((text, i) => (
          <li key={i} className="flex items-center gap-1.5">
            <Circle size={13} className="shrink-0 text-faint" aria-hidden />
            <Input
              aria-label={`완료 조건 ${i + 1}`}
              className="flex-1 min-w-0"
              placeholder="예: 만료된 토큰으로 요청하면 401을 받는다"
              value={text}
              disabled={disabled}
              onChange={(e) => onChange(lines.map((line, at) => (at === i ? e.target.value : line)))}
              onKeyDown={(e) => onKeyDown(e, i)}
              onPaste={(e) => {
                const { selectionStart, selectionEnd, value } = e.currentTarget;
                const edit = pasteLines(lines, i, selectionStart ?? value.length, selectionEnd ?? value.length, e.clipboardData.getData("text/plain"));
                if (!edit) return;
                e.preventDefault();
                make(edit);
              }}
            />
            <IconButton aria-label={`완료 조건 ${i + 1} 지우기`} className="h-7 w-7" disabled={disabled} onClick={() => make(dropLine(lines, i))}>
              <X size={13} />
            </IconButton>
          </li>
        ))}
      </ul>
      <Button size="xs" variant="ghost" className={lines.length ? "mt-1.5" : "-ml-2"} disabled={disabled} onClick={() => make({ lines: [...lines, ""], line: lines.length, at: 0 })}>
        <Plus size={13} /> 조건 추가
      </Button>
    </div>
  );
}
