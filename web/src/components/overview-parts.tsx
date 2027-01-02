// What the parts of the overview are made of.
import type { ReactNode } from "react";

export function Heading({ label, count, action }: { label: string; count?: number; action?: ReactNode }) {
  return (
    <div className="flex items-center justify-between gap-3 min-h-7">
      <h2 className="text-14 font-bold text-text">
        {label}
        {count !== undefined && <span className="ml-1.5 tabular-nums">{count}</span>}
      </h2>
      {action}
    </div>
  );
}

/** The last row of a list that shows only its first ones. */
export function MoreRows({ rest, onClick }: { rest: number; onClick: () => void }) {
  return (
    <button type="button" onClick={onClick} className="w-full py-2 touch:min-h-[44px] text-13 text-dim hover:text-text hover:bg-panel2/60 cursor-pointer -outline-offset-2">
      {rest}개 더 보기
    </button>
  );
}
