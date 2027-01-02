import { useLayoutEffect, useRef } from "react";
import { cn } from "../../lib/utils";

/** Closer to the end than this is at the end: a zoomed page scrolls by parts of a pixel. */
const END_GAP = 4;

interface Props {
  output: string;
  /** There was more before that. */
  cut?: boolean;
  /** How high it may get before it scrolls. */
  className: string;
}

/** What a command printed: outside text, shown as it is. The view stays at the end while more comes, unless the user has scrolled up. */
export function Printed({ output, cut, className }: Props) {
  const box = useRef<HTMLPreElement>(null);
  const atEnd = useRef(true);
  useLayoutEffect(() => {
    if (box.current && atEnd.current) box.current.scrollTop = box.current.scrollHeight;
  }, [output]);
  return (
    <div>
      {cut && <p className="mb-1 text-12 text-dim">앞부분은 생략했습니다.</p>}
      <pre
        ref={box}
        tabIndex={0}
        role="region"
        aria-label="출력"
        onScroll={(e) => {
          const { scrollHeight, scrollTop, clientHeight } = e.currentTarget;
          atEnd.current = scrollHeight - scrollTop - clientHeight <= END_GAP;
        }}
        className={cn("overflow-y-auto rounded-md border border-border bg-bg px-3 py-2.5 font-mono text-12 leading-relaxed text-text whitespace-pre-wrap wrap-anywhere", className)}
      >
        {output}
      </pre>
    </div>
  );
}
