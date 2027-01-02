// Two versions of one text: what the user wrote, and what somebody else saved
// meanwhile. Neither is written over the other until the user has seen both.
import { useLayoutEffect, useMemo, useRef } from "react";
import { Button } from "../../ui/primitives";
import { cn } from "../../lib/utils";

export interface ConflictChoiceProps {
  /** What the user wrote and has not saved. */
  mine: string;
  /** What is saved now. */
  theirs: string;
  /** Save the user's text over the other. */
  onMine: () => void;
  /** Take the other; the user's text is given up. */
  onTheirs: () => void;
  /** What the two are, and the words for saving one's own. */
  noun?: string;
  save?: string;
}

export function ConflictChoice({ mine, theirs, onMine, onTheirs, noun = "글", save = "내 글로 저장" }: ConflictChoiceProps) {
  const group = useRef<HTMLDivElement>(null);
  // It can take the place of a field that was much higher.
  useLayoutEffect(() => {
    // In braces: newer browsers return a promise, which is no cleanup.
    group.current?.scrollIntoView({ block: "nearest" });
  }, []);
  return (
    <div ref={group} role="group" aria-label={`두 ${noun} 가운데 고르기`} className="scroll-mt-14 rounded-md border border-warning/45 p-3 space-y-3">
      <p role="alert" className="text-13 text-text">
        쓰는 동안 다른 곳에서 바뀌었습니다. 남길 {noun}을 고르세요. 서로 다른 줄을 표시했습니다.
      </p>
      <Version title={`내 ${noun}`} text={mine} other={theirs} />
      <Version title={`바뀐 ${noun}`} text={theirs} other={mine} />
      <div className="flex flex-wrap gap-2 touch:gap-y-[12px]">
        <Button variant="primary" onClick={onMine}>
          {save}
        </Button>
        <Button onClick={onTheirs}>바뀐 {noun} 쓰기</Button>
      </div>
    </div>
  );
}

function Version({ title, text, other }: { title: string; text: string; other: string }) {
  const lines = useMemo(() => {
    const known = new Set(other.split("\n"));
    return text.split("\n").map((line) => ({ line, differs: line.trim() !== "" && !known.has(line) }));
  }, [text, other]);
  const box = useRef<HTMLDivElement>(null);
  // A long text opens where it begins to differ.
  useLayoutEffect(() => {
    const first = box.current?.querySelector<HTMLElement>("[data-differs]");
    if (first && box.current) box.current.scrollTop = first.offsetTop - 24;
  }, []);
  return (
    <div>
      <div className="text-12 font-medium text-dim">{title}</div>
      <div ref={box} tabIndex={0} role="region" aria-label={title} className="relative mt-1 max-h-60 overflow-y-auto rounded-md border border-border bg-bg py-1.5 text-13 leading-relaxed text-text">
        {text.trim() === "" ? (
          <p className="px-2.5 text-faint">비어 있습니다</p>
        ) : (
          lines.map(({ line, differs }, i) => (
            <div key={i} data-differs={differs || undefined} className={cn("px-2 border-l-2 whitespace-pre-wrap break-words min-h-[1lh]", differs ? "border-warning bg-warning/10" : "border-transparent")}>
              {line}
            </div>
          ))
        )}
      </div>
    </div>
  );
}
