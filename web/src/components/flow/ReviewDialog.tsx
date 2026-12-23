// The changes of a Workspace, since the work began or not committed yet, with
// comments on their lines that go to a session in one message. What is not
// committed can be staged, thrown away and committed here.
import { useCallback, useEffect, useMemo, useState, type KeyboardEvent, type ReactNode } from "react";
import * as DialogPrimitive from "@radix-ui/react-dialog";
import { ChevronDown, ChevronLeft, ChevronRight, Columns2, FileDiff as FileDiffIcon, RefreshCw, Rows2, Send, X } from "lucide-react";
import { inOrder, type ReviewComment } from "../../lib/review-comments";
import { cn } from "../../lib/utils";
import { saveOpenComment, useOpenComment, useReviewComments } from "../../store/review-comments";
import { refusalText } from "../../store/work-actions";
import { keepOpenForToast } from "../../ui/dialog";
import { Badge, Button, IconButton } from "../../ui/primitives";
import { useIsDesktop } from "../../ui/use-is-desktop";
import { CommentList } from "./review/CommentList";
import { CommitBar } from "./review/CommitBar";
import { FileDiff } from "./review/FileDiff";
import { FileList, type ReviewFile } from "./review/FileList";
import { ReviewContext } from "./review/review-context";
import { reviewKey } from "./review/review-keys";
import { SendReview } from "./review/SendReview";
import { useReviewFiles, type ReviewView } from "./review/use-review-files";
import { useStaging } from "./review/use-staging";

const viewOf = (side: ReviewFile["side"]): ReviewView => (side === "base" ? "base" : "open");

export function ReviewDialog({ workspace, session, since, onClose }: { workspace: string; session?: string; since?: ReviewView; onClose: () => void }) {
  const desktop = useIsDesktop();
  const [view, setView] = useState(since);
  const review = useReviewFiles(workspace, view);
  const { flow, git, files } = review;
  // Nobody said which: settled once, so that a commit does not turn the page.
  const usual: ReviewView | undefined = flow ? (flow.ahead ? "base" : "open") : undefined;
  useEffect(() => {
    if (!view && usual) setView(usual);
  }, [view, usual]);

  const all = useReviewComments(workspace);
  const comments = useMemo(() => inOrder(all), [all]);
  const counts = useMemo(() => comments.reduce((map, c) => map.set(c.path, (map.get(c.path) ?? 0) + 1), new Map<string, number>()), [comments]);
  const typed = useOpenComment(workspace);

  const [selected, setSelected] = useState<ReviewFile | undefined>();
  // The file stays when it is staged or the other comparison is shown, and also
  // when it is not changed any more but has comments.
  const file =
    files.find((f) => f.path === selected?.path && f.side === selected.side) ??
    files.find((f) => f.path === selected?.path) ??
    (selected && viewOf(selected.side) === view && counts.has(selected.path) ? selected : files[0]);

  const [split, setSplit] = useState(true);
  const [list, setList] = useState<"files" | "comments">("files");
  /** On a phone the list lies over the diff until something is picked. */
  const [listOpen, setListOpen] = useState(false);
  const [sending, setSending] = useState(false);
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

  const count = comments.length + (typed && !typed.id ? 1 : 0);
  const lists = (
    <aside aria-label="파일과 코멘트" className={cn("flex flex-col bg-panel", desktop ? "w-72 shrink-0 border-r border-border" : "absolute inset-0 z-10")}>
      <div className="p-2">
        <Segments
          label="목록"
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
            {view === "base" && flow?.base && <Since branch={flow.baseBranch} commits={flow.ahead ?? 0} />}
            <FileList files={files} current={file} counts={counts} onSelect={select} staging={staging} />
            {review.more && <p className="px-2 py-2 text-[12px] text-warning">파일이 많아 일부만 표시합니다.</p>}
          </>
        )}
      </div>
      {desktop && <p className="border-t border-border px-4 py-2 text-[12px] text-faint">J·K 파일, N·P 코멘트, C 코멘트 쓰기</p>}
    </aside>
  );

  return (
    <DialogPrimitive.Root open onOpenChange={onClose}>
      <DialogPrimitive.Portal>
        <DialogPrimitive.Overlay className="ez-modal-overlay fixed inset-0 z-50 bg-scrim" />
        <DialogPrimitive.Content
          aria-describedby={undefined}
          onInteractOutside={keepOpenForToast}
          // In the box of a comment it leaves the box, not the review.
          onEscapeKeyDown={(e) => (e.target as Element).closest("[data-comment-box]") && e.preventDefault()}
          onKeyDown={onKeyDown}
          className="ez-modal-content fixed inset-0 z-50 flex flex-col overflow-hidden bg-panel outline-none md:inset-auto md:left-1/2 md:top-1/2 md:h-[90dvh] md:w-[calc(100vw-24px)] md:max-w-[1320px] md:-translate-x-1/2 md:-translate-y-1/2 md:rounded-xl md:border md:border-border2 md:shadow-2xl"
        >
          <div className="flex shrink-0 flex-wrap items-center gap-x-3 gap-y-2 border-b border-border px-3 py-2 md:px-4">
            <div className="flex min-w-0 flex-1 items-center gap-2">
              <FileDiffIcon size={16} className="shrink-0 text-accent" aria-hidden />
              <DialogPrimitive.Title className="truncate text-[14.5px] font-semibold text-text">변경 사항 리뷰</DialogPrimitive.Title>
              {(flow?.branch ?? git?.branch) && (
                <Badge className="min-w-0 shrink font-mono">
                  <span className="truncate">{flow?.branch ?? git?.branch}</span>
                </Badge>
              )}
            </div>
            <div className="order-last w-full md:order-none md:w-auto">
              <Segments
                label="비교"
                value={view}
                onChange={setView}
                options={[
                  { id: "base", label: "기준과 비교" },
                  { id: "open", label: "커밋 안 한 변경" },
                ]}
              />
            </div>
            {desktop && (
              <Segments
                label="보기"
                value={split ? "split" : "unified"}
                onChange={(v) => setSplit(v === "split")}
                options={[
                  { id: "split", label: "분할", icon: <Columns2 size={12} /> },
                  { id: "unified", label: "통합", icon: <Rows2 size={12} /> },
                ]}
              />
            )}
            <div className="flex items-center gap-1">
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
              <div className="flex shrink-0 items-center border-b border-border pl-1 pr-1.5">
                <button
                  type="button"
                  title={file?.path}
                  aria-expanded={listOpen}
                  onClick={() => setListOpen(!listOpen)}
                  className="flex min-h-11 min-w-0 flex-1 cursor-pointer items-center gap-1.5 px-2 text-left text-[12.5px]"
                >
                  <ChevronDown size={14} className={cn("shrink-0 text-dim transition-transform", listOpen && "rotate-180")} aria-hidden />
                  <span className="truncate font-mono text-text">{file ? file.path.slice(file.path.lastIndexOf("/") + 1) : "파일과 코멘트"}</span>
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
              <main className="@container/diff min-w-0 flex-1 overflow-y-auto bg-code-bg">
                {file ? (
                  <FileDiff
                    key={`${file.side} ${file.path}`}
                    path={file.path}
                    side={file.side}
                    base={review.base}
                    revision={review.revision}
                    split={split && desktop}
                    comments={comments.filter((c) => c.path === file.path)}
                    staging={staging}
                  />
                ) : (
                  <NoFiles view={view} review={review} />
                )}
              </main>
            </div>
          </ReviewContext>

          <div className="flex min-h-12 shrink-0 items-center gap-2 border-t border-border bg-panel px-3 py-2 text-[12.5px] md:px-4">
            <span className="min-w-0 flex-1 text-dim">{count ? "" : files.length > 0 && "줄 번호를 눌러 코멘트를 남기고, 모아서 한 번에 보내세요."}</span>
            {desktop && <FileSteps at={at} total={files.length} onStep={step} />}
            {count > 0 && (
              <Button
                variant="primary"
                className="touch-hit"
                onClick={() => {
                  saveOpenComment(workspace);
                  setSending(true);
                }}
              >
                <Send size={13} /> 코멘트 {count}개 보내기
              </Button>
            )}
          </div>
          {view === "open" && git?.available !== false && <CommitBar workspace={workspace} staged={git?.staged?.length ?? 0} unstaged={git?.unstaged?.length ?? 0} />}
          {sending && comments.length > 0 && <SendReview workspace={workspace} session={session} comments={comments} onClose={() => setSending(false)} onSent={onClose} />}
        </DialogPrimitive.Content>
      </DialogPrimitive.Portal>
    </DialogPrimitive.Root>
  );
}

function Since({ branch, commits }: { branch?: string; commits: number }) {
  return (
    <p className="px-2 pb-2 text-[12px] text-dim">
      {branch ? <span className="break-all font-mono text-text">{branch}</span> : "시작한 커밋"}에서 갈라진 뒤의 모든 변경입니다. 커밋 {commits}개와 커밋 안 한 변경을 함께 보여 줍니다.
    </p>
  );
}

function NoFiles({ view, review }: { view?: ReviewView; review: ReturnType<typeof useReviewFiles> }) {
  const { loaded, error, flow, git, base, reload } = review;
  if (error !== undefined && !loaded) {
    return (
      <div role="alert" className="flex flex-col items-center gap-3 px-4 py-12 text-center text-[12.5px] text-danger">
        변경 목록을 읽지 못했습니다. {refusalText(error)}
        <Button onClick={reload}>다시 시도</Button>
      </div>
    );
  }
  const said =
    flow?.git === false || git?.available === false
      ? "Git 저장소가 아니어서 비교할 것이 없습니다."
      : !view || !loaded
        ? "변경 목록을 불러오는 중…"
        : view === "base" && !base
          ? "아직 커밋이 없어 비교할 기준이 없습니다."
          : view === "base"
            ? "기준에서 바뀐 파일이 없습니다."
            : "커밋하지 않은 변경이 없습니다.";
  return (
    <p role="status" className="px-4 py-12 text-center text-[12.5px] text-dim">
      {said}
    </p>
  );
}

function FileSteps({ at, total, onStep }: { at: number; total: number; onStep: (by: 1 | -1) => void }) {
  return (
    <div className="flex shrink-0 items-center">
      <IconButton aria-label="이전 파일" title="이전 파일 (K)" disabled={at <= 0} onClick={() => onStep(-1)}>
        <ChevronLeft size={15} />
      </IconButton>
      <IconButton aria-label="다음 파일" title="다음 파일 (J)" disabled={at >= total - 1} onClick={() => onStep(1)}>
        <ChevronRight size={15} />
      </IconButton>
    </div>
  );
}

interface SegmentsProps<T extends string> {
  label: string;
  value?: T;
  options: readonly { id: T; label: string; icon?: ReactNode }[];
  onChange: (value: T) => void;
}

/** One of two things to look at. */
function Segments<T extends string>({ label, value, options, onChange }: SegmentsProps<T>) {
  return (
    <div role="group" aria-label={label} className="flex rounded-md border border-border bg-bg p-0.5">
      {options.map((o) => (
        <button
          key={o.id}
          type="button"
          aria-pressed={value === o.id}
          onClick={() => onChange(o.id)}
          className={cn(
            "inline-flex min-h-6 flex-1 cursor-pointer items-center justify-center gap-1 whitespace-nowrap rounded px-2 text-[12px] font-medium pointer-coarse:min-h-9",
            value === o.id ? "bg-panel3 text-text" : "text-dim hover:text-text",
          )}
        >
          {o.icon} {o.label}
        </button>
      ))}
    </div>
  );
}
