// The files of a comparison, with their comments counted. What is not
// committed can be staged from here.
import { memo, useEffect, useRef, type ReactNode } from "react";
import { MessageSquare, Minus, Plus } from "lucide-react";
import type { DiffSide } from "../../../lib/review-comments";
import { cn } from "../../../lib/utils";
import { Button, IconButton } from "../../../ui/primitives";
import type { Staging } from "./use-staging";

export interface ReviewFile {
  path: string;
  side: DiffSide;
  /** Said when it is more than a change of its text. */
  status?: string;
  added?: number;
  deleted?: number;
}

export interface FileListProps {
  files: readonly ReviewFile[];
  current?: ReviewFile;
  /** How many comments a file has, by path. */
  counts: ReadonlyMap<string, number>;
  onSelect: (file: ReviewFile) => void;
  staging: Staging;
}

export function FileList({ files, current, counts, onSelect, staging }: FileListProps) {
  const group = (side: DiffSide, title: string, action?: ReactNode) => {
    const list = files.filter((f) => f.side === side);
    if (!list.length) return null;
    return (
      <section aria-label={title}>
        <div className="flex min-h-24px items-center justify-between gap-2 px-2 text-12 font-semibold text-dim touch:min-h-[44px]">
          <h3>
            {title} <span className="tabular-nums">{list.length}</span>
          </h3>
          {action}
        </div>
        <ul>
          {list.map((file) => (
            <FileRow
              key={file.path}
              file={file}
              active={current?.path === file.path && current.side === side}
              comments={counts.get(file.path) ?? 0}
              onSelect={onSelect}
              onStage={side === "base" ? undefined : staging.stageFile}
              busy={staging.busy}
            />
          ))}
        </ul>
      </section>
    );
  };
  const all = (action: "stage" | "unstage", label: string) => (
    <Button variant="ghost" size="24" className="-mr-1" disabled={staging.busy} onClick={() => staging.stageAll(action)}>
      {label}
    </Button>
  );
  return (
    <div className="space-y-3">
      {group("base", "바뀐 파일")}
      {group("staged", "스테이징됨", all("unstage", "모두 해제"))}
      {group("unstaged", "변경됨", all("stage", "모두 스테이징"))}
    </div>
  );
}

interface FileRowProps {
  file: ReviewFile;
  active: boolean;
  comments: number;
  onSelect: (file: ReviewFile) => void;
  onStage?: (path: string, action: "stage" | "unstage") => void;
  busy: boolean;
}

/** Of a thousand rows only those in view are laid out, and only those that changed are drawn again. */
const FileRow = memo(function FileRow({ file, active, comments, onSelect, onStage, busy }: FileRowProps) {
  const { path, side, status, added = 0, deleted = 0 } = file;
  const cut = path.lastIndexOf("/") + 1;
  // The faint tone is too dark on the ground of the chosen row.
  const beside = active ? "text-dim" : "text-faint";
  const row = useRef<HTMLLIElement>(null);
  useEffect(() => {
    if (active) row.current?.scrollIntoView({ block: "nearest" });
  }, [active]);
  return (
    <li ref={row} className={cn("flex items-center rounded-md pr-1 text-12 [contain-intrinsic-size:auto_28px] [content-visibility:auto] touch:[contain-intrinsic-size:auto_44px]", active ? "bg-accent/15" : "hover:bg-panel2")}>
      <button
        type="button"
        title={path}
        aria-current={active || undefined}
        onClick={() => onSelect(file)}
        className="flex min-h-[28px] min-w-0 flex-1 cursor-pointer items-center gap-1.5 px-2 text-left touch:min-h-[44px] -outline-offset-2"
      >
        <span className={cn("max-w-full truncate font-mono", active ? "text-text" : "text-dim")}>{path.slice(cut)}</span>
        <span className={cn("min-w-0 flex-1 truncate font-mono", beside)}>{path.slice(0, Math.max(0, cut - 1))}</span>
        {comments > 0 && (
          <span className="inline-flex shrink-0 items-center gap-0.5 tabular-nums text-accent">
            <MessageSquare size={11} aria-hidden />
            <span className="sr-only">코멘트 </span>
            {comments}
          </span>
        )}
        {status && <span className={cn("shrink-0", beside)}>{status}</span>}
        {added + deleted > 0 && (
          <span className="shrink-0 font-mono tabular-nums">
            <span className="text-success">+{added}</span> <span className="text-danger">−{deleted}</span>
          </span>
        )}
      </button>
      {onStage && (
        <IconButton
          disabled={busy}
          aria-label={`${path} ${side === "staged" ? "스테이징 해제" : "스테이징"}`}
          title={side === "staged" ? "스테이징 해제" : "스테이징"}
          onClick={() => onStage(path, side === "staged" ? "unstage" : "stage")}
          size="24"
          className="touch:w-[44px]"
        >
          {side === "staged" ? <Minus size={12} /> : <Plus size={12} />}
        </IconButton>
      )}
    </li>
  );
});
