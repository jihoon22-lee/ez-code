// The changes of a Workspace, since the work began or not committed yet, with
// comments on their lines that go to a session in one message. What is not
// committed can be staged, thrown away and committed here.
import { useCallback, useEffect, useMemo, useState, type KeyboardEvent } from "react";
import * as DialogPrimitive from "@radix-ui/react-dialog";
import { ChevronDown, ChevronLeft, ChevronRight, FileDiff as FileDiffIcon, RefreshCw, X } from "lucide-react";
import { inOrder, type ReviewComment } from "../../lib/review-comments";
import { cn } from "../../lib/utils";
import { useOpenComment, useReviewComments } from "../../store/review-comments";
import { DialogRoot, keepOpenForToast, useFocusBack } from "../../ui/dialog";
import { Badge, IconButton } from "../../ui/primitives";
import { useIsDesktop } from "../../ui/use-is-desktop";
import { Segmented } from "../usage/controls";
import { HookRunBox } from "./HookRunBox";
import { CardOf } from "./NextStep";
import { CommentList } from "./review/CommentList";
import { CommitBar } from "./review/CommitBar";
import { FileDiff } from "./review/FileDiff";
import { FileList, type ReviewFile } from "./review/FileList";
import { NoFiles } from "./review/NoFiles";
import { ReviewContext } from "./review/review-context";
import { reviewKey } from "./review/review-keys";
import { SendBar } from "./review/SendBar";
import { useReviewFiles, type ReviewView } from "./review/use-review-files";
import { useStaging } from "./review/use-staging";

/** The choices share the width. */
const WIDE = "flex! [&>button]:flex-1";

const viewOf = (side: ReviewFile["side"]): ReviewView => (side === "base" ? "base" : "open");

export function ReviewDialog({ workspace, session, since, card, onClose }: { workspace: string; session?: string; since?: ReviewView; card?: string; onClose: () => void }) {
  const desktop = useIsDesktop();
  const focus = useFocusBack(true);
  const [view, setView] = useState(since);
  const review = useReviewFiles(workspace, view);
  const { flow, git, files, usual } = review;
  // Nobody said which: settled once, so that a commit does not turn the page.
  useEffect(() => {
    if (!view && usual) setView(usual);
  }, [view, usual]);

  const all = useReviewComments(workspace);
  const comments = useMemo(() => inOrder(all), [all]);
  const counts = useMemo(() => comments.reduce((map, c) => map.set(c.path, (map.get(c.path) ?? 0) + 1), new Map<string, number>()), [comments]);

  // It begins where a comment is still being typed.
  const typed = useOpenComment(workspace);
  const [selected, setSelected] = useState<ReviewFile | undefined>(typed ? { path: typed.path, side: typed.from } : undefined);
  // The file stays when it is staged or the other comparison is shown, and also
  // when it is not changed any more but has comments.
  const file =
    files.find((f) => f.path === selected?.path && f.side === selected.side) ??
    files.find((f) => f.path === selected?.path) ??
    (selected && viewOf(selected.side) === view && counts.has(selected.path) ? selected : files[0]);

  const here = useMemo(() => comments.filter((c) => c.path === file?.path), [comments, file?.path]);

  const [split, setSplit] = useState(true);
  const [list, setList] = useState<"files" | "comments">("files");
  /** On a phone the list lies over the diff until something is picked. */
  const [listOpen, setListOpen] = useState(false);
  const [goal, setGoal] = useState("");
  const [visited, setVisited] = useState("");
  const staging = useStaging(workspace);

  const select = useCallback((next: ReviewFile) => {
    setSelected(next);
    setListOpen(false);
  }, []);
  const go = (comment: ReviewComment) => {
    setView(viewOf(comment.from));
    select({ path: comment.path, side: comment.from });
    setGoal(comment.id);
    setVisited(comment.id);
  };
  const reached = useCallback(() => setGoal(""), []);
  const context = useMemo(() => ({ workspace, goal, reached }), [workspace, goal, reached]);

  const at = file ? files.indexOf(file) : -1;
  const step = (by: 1 | -1) => files[at + by] && select(files[at + by]);
  const stepComment = (by: 1 | -1) => {
    const from = comments.findIndex((c) => c.id === visited);
    const next = comments[from < 0 ? (by > 0 ? 0 : comments.length - 1) : from + by];
    if (next) go(next);
  };
  function onKeyDown(e: KeyboardEvent) {
    const does = reviewKey(e);
    if (!does) return;
    e.preventDefault();
    if (does === "next-file") step(1);
    else if (does === "previous-file") step(-1);
    else if (does === "next-comment") stepComment(1);
    else if (does === "previous-comment") stepComment(-1);
    else (e.target as HTMLElement).closest<HTMLElement>("[data-pick]")?.click();
  }

  const lists = (
    <aside aria-label="파일과 코멘트" className={cn("flex flex-col bg-panel", desktop ? "w-72 shrink-0 border-r border-border" : "absolute inset-0 z-10")}>
      <div className="p-2">
        <Segmented
          label="목록"
          className={WIDE}
          value={list}
          onChange={setList}
          options={[
            { id: "files", label: `파일 ${files.length}${review.more ? "+" : ""}` },
            { id: "comments", label: `코멘트 ${comments.length}` },
          ]}
        />
      </div>
      <div className="min-h-0 flex-1 overflow-y-auto px-2 pb-2">
        {list === "comments" ? (
          <CommentList comments={comments} onGo={go} />
        ) : (
          <>
            {view === "base" && flow?.ahead ? <Since branch={flow.baseBranch} commits={flow.ahead} /> : null}
            <FileList files={files} current={file} counts={counts} onSelect={select} staging={staging} />
            {review.more && <p className="px-2 py-2 text-12 text-warning">파일이 많아 일부만 표시합니다.</p>}
          </>
        )}
      </div>
      {desktop && <p className="border-t border-border px-4 py-2 text-12 text-faint">J·K 파일, N·P 코멘트, C 코멘트 쓰기</p>}
    </aside>
  );

  return (
    <DialogRoot open onOpenChange={onClose}>
      <DialogPrimitive.Portal>
        <DialogPrimitive.Overlay className="ez-modal-overlay fixed inset-0 z-50 bg-scrim" />
        <DialogPrimitive.Content
          {...focus}
          aria-describedby={undefined}
          onInteractOutside={keepOpenForToast}
          // In the box of a comment it leaves the box, not the review.
          onEscapeKeyDown={(e) => (e.target as Element).closest("[data-comment-box]") && e.preventDefault()}
          onKeyDown={onKeyDown}
          className="ez-modal-content fixed inset-0 z-50 flex flex-col overflow-hidden bg-panel outline-none md:inset-auto md:left-1/2 md:top-1/2 md:h-[90dvh] md:w-[calc(100vw-24px)] md:max-w-[1320px] md:-translate-x-1/2 md:-translate-y-1/2 md:rounded-xl md:border md:border-border2 md:shadow-2xl"
        >
          <div className="flex shrink-0 flex-wrap items-center gap-x-3 gap-y-2 touch:gap-y-[12px] border-b border-border px-3 py-2 md:px-4">
            <div className="flex min-w-0 flex-1 items-center gap-2">
              <FileDiffIcon size={16} className="shrink-0 text-accent" aria-hidden />
              <DialogPrimitive.Title className="truncate text-14 font-semibold text-text">변경 검토</DialogPrimitive.Title>
              {(flow?.branch ?? git?.branch) && (
                <Badge long className="font-mono">
                  <span className="truncate">{flow?.branch ?? git?.branch}</span>
                </Badge>
              )}
            </div>
            {view && (
              <Segmented
                label="비교"
                className={cn("order-last w-full md:order-none md:w-auto", WIDE)}
                value={view}
                onChange={setView}
                options={[
                  { id: "base", label: "기준과 비교" },
                  { id: "open", label: "커밋 안 한 변경" },
                ]}
              />
            )}
            {desktop && (
              <Segmented
                label="보기"
                value={split ? "split" : "unified"}
                onChange={(v) => setSplit(v === "split")}
                options={[
                  { id: "split", label: "분할" },
                  { id: "unified", label: "통합" },
                ]}
              />
            )}
            <div className="flex items-center gap-1 touch:gap-[12px]">
              <IconButton aria-label="새로고침" title="새로고침" onClick={review.reload} disabled={review.loading}>
                <RefreshCw size={14} className={review.loading ? "animate-spin" : ""} />
              </IconButton>
              <DialogPrimitive.Close asChild>
                <IconButton aria-label="닫기">
                  <X size={16} />
                </IconButton>
              </DialogPrimitive.Close>
            </div>
          </div>

          <ReviewContext value={context}>
            {!desktop && (
              <div className="flex shrink-0 items-center gap-2 border-b border-border pl-1 pr-2">
                <button
                  type="button"
                  title={file?.path}
                  aria-expanded={listOpen}
                  onClick={() => setListOpen(!listOpen)}
                  className="flex min-h-[44px] min-w-0 flex-1 cursor-pointer items-center gap-1.5 px-2 text-left text-13"
                >
                  <ChevronDown size={14} className={cn("shrink-0 text-dim transition-transform", listOpen && "rotate-180")} aria-hidden />
                  <span className={cn("truncate text-text", file && "font-mono")}>{file ? file.path.slice(file.path.lastIndexOf("/") + 1) : "파일과 코멘트"}</span>
                  {at >= 0 && (
                    <span className="shrink-0 tabular-nums text-dim">
                      {at + 1}/{files.length}
                    </span>
                  )}
                </button>
                <FileSteps at={at} total={files.length} onStep={step} />
              </div>
            )}
            <div className="relative flex min-h-0 flex-1">
              {(desktop || listOpen) && lists}
              {/* On a phone the list covers it. */}
              <section aria-label="고른 파일의 변경" inert={!desktop && listOpen} className="@container/diff min-w-0 flex-1 overflow-y-auto overflow-x-hidden bg-code-bg">
                {review.error !== undefined && review.loaded && (
                  <p role="status" className="border-b border-border bg-warning/10 px-3 py-1.5 text-12 text-warning">
                    변경 목록을 새로 읽지 못했습니다. 이전 상태일 수 있습니다.
                  </p>
                )}
                {file ? (
                  <FileDiff
                    key={`${file.side} ${file.path}`}
                    path={file.path}
                    side={file.side}
                    base={review.base}
                    revision={review.revision}
                    split={split && desktop}
                    comments={here}
                    staging={staging}
                  />
                ) : (
                  <NoFiles view={view} review={review} />
                )}
              </section>
            </div>
          </ReviewContext>

          <SendBar workspace={workspace} session={session} comments={comments} hint={files.length ? "줄 번호를 눌러 코멘트를 남기고, 모아서 한 번에 보내세요." : ""} onSent={onClose}>
            {desktop && files.length > 0 && <FileSteps at={at} total={files.length} onStep={step} />}
          </SendBar>
          {view === "open" && git?.available && (
            <CardOf value={card}>
              <HookRunBox workspace={workspace} session={session} className="shrink-0 border-t border-border bg-panel px-3 py-2 md:px-4" />
              <CommitBar workspace={workspace} staged={git.staged?.length ?? 0} unstaged={git.unstaged?.length ?? 0} />
            </CardOf>
          )}
        </DialogPrimitive.Content>
      </DialogPrimitive.Portal>
    </DialogRoot>
  );
}

function Since({ branch, commits }: { branch?: string; commits: number }) {
  return (
    <p className="px-2 pb-2 text-12 text-dim">
      {branch ? <span className="break-all font-mono text-text">{branch}</span> : "시작한 커밋"}에서 갈라진 뒤의 모든 변경입니다. 커밋 {commits}개와 커밋 안 한 변경을 함께 보여 줍니다.
    </p>
  );
}

function FileSteps({ at, total, onStep }: { at: number; total: number; onStep: (by: 1 | -1) => void }) {
  return (
    <div className="flex shrink-0 items-center touch:gap-[12px]">
      <IconButton aria-label="이전 파일" title="이전 파일 (K)" disabled={at <= 0} onClick={() => onStep(-1)}>
        <ChevronLeft size={15} />
      </IconButton>
      <IconButton aria-label="다음 파일" title="다음 파일 (J)" disabled={at >= total - 1} onClick={() => onStep(1)}>
        <ChevronRight size={15} />
      </IconButton>
    </div>
  );
}
