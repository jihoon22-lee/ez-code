import { atWork } from "../../lib/progress";
import { useAppStore } from "../../store/app-store";
import { useProgressStore } from "../../store/progress";
import { Input } from "../../ui/primitives";

/**
 * Whether a session gets a Worktree of its own, and on which branch. Where
 * others already work in the folder, it says what that would spare. It stands
 * in a row that wraps.
 */
export function OwnWorktree({ label, advice, checked, branch, usual, workspace, disabled, onChange, onBranch }: {
  label: string;
  /** What is said while others work in the folder. */
  advice: string;
  checked: boolean;
  branch: string;
  /** What the branch is called when it gets no name here. */
  usual: string;
  workspace: string;
  disabled: boolean;
  onChange: (checked: boolean) => void;
  onBranch: (branch: string) => void;
}) {
  const here = useAppStore((s) => s.sessions);
  const others = useProgressStore((s) => here.filter((row) => row.workspace === workspace && !row.parentNative && s.summaries[row.key] && atWork(s.summaries[row.key])).length);
  return (
    <>
      <label className="inline-flex min-h-32px cursor-pointer items-center gap-2 text-13 text-text">
        <input type="checkbox" checked={checked} disabled={disabled} onChange={(e) => onChange(e.target.checked)} className="accent-accent" />
        {label}
      </label>
      {checked && (
        <label className="inline-flex min-w-0 max-w-full items-center gap-2 text-13 text-dim">
          <span className="shrink-0">브랜치 이름</span>
          <Input size="32" value={branch} placeholder={usual} disabled={disabled} onChange={(e) => onBranch(e.target.value)} spellCheck={false} autoCapitalize="off" className="min-w-0 max-w-[240px] font-mono" />
        </label>
      )}
      {!checked && others > 0 && (
        <p className="basis-full text-12 text-warning">
          이 작업 경로에서 세션 {others}개가 실행 중입니다. {advice}
        </p>
      )}
    </>
  );
}
