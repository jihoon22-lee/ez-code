import { useMemo } from "react";
import { linesApart } from "../../lib/note-text";
import { Button } from "../../ui/primitives";

/**
 * A text was changed elsewhere while the user wrote on it. Shows both and
 * lets the user pick; until then neither is lost.
 */
export function NoteConflict({ mine, theirs, busy, onMine, onTheirs }: { mine: string; theirs: string; busy?: boolean; onMine: () => void; onTheirs: () => void }) {
  const apart = useMemo(() => linesApart(mine, theirs), [mine, theirs]);
  return (
    <section role="alert" aria-label="다른 곳에서 바뀐 글" className="@container/conflict rounded-lg border border-warning/40 bg-warning/8 p-3 space-y-2.5">
      <p className="text-[12.5px] text-text">
        쓰는 동안 다른 곳에서 글이 바뀌었습니다. 어느 글로 할지 고르세요.
        {apart.before + apart.after > 0 && <span className="text-dim"> 두 글이 같은 줄은 빼고 보여 줍니다.</span>}
      </p>
      <div className="grid gap-2.5 @md/conflict:grid-cols-2">
        <Version name="내 글" text={apart.a}>
          <Button variant="primary" disabled={busy} onClick={onMine}>
            내 글로 저장
          </Button>
        </Version>
        <Version name="바뀐 글" text={apart.b}>
          <Button disabled={busy} onClick={onTheirs}>
            바뀐 글 쓰기
          </Button>
        </Version>
      </div>
    </section>
  );
}

function Version({ name, text, children }: { name: string; text: string; children: React.ReactNode }) {
  return (
    <div className="min-w-0 flex flex-col gap-1.5">
      <h3 className="text-[12px] font-medium text-dim">{name}</h3>
      <div tabIndex={0} role="group" aria-label={name} className="flex-1 max-h-48 overflow-y-auto rounded-md border border-border bg-bg px-2.5 py-2 text-[12.5px] leading-[1.55] whitespace-pre-wrap break-words text-text">
        {text.trim() || <span className="text-faint">이 줄이 없습니다</span>}
      </div>
      <div>{children}</div>
    </div>
  );
}
