import { memo, useCallback, useEffect, useMemo, useState } from "react";
import {
  AlertTriangle,
  Brain,
  Check,
  ChevronDown,
  ChevronRight,
  Copy,
  FileCode2,
  FileDiff,
  FileSearch,
  RotateCcw,
  Terminal,
  Wrench,
} from "lucide-react";
import { extractFencedLangs, renderMarkdownHtml, subscribeShikiReady } from "../lib/markdown";
import type { AttentionItem, ConversationPart, GeneratedSurfaceEntry, Message } from "../lib/types";
import { cn, formatClockTime, formatTokens } from "../lib/utils";
import { toast } from "../store/toast-store";
import { useUI } from "../store/ui-store";
import { AttentionCard } from "./AttentionCard";
import { RichCard } from "./RichCard";

const READ_TOOLS = new Set(["read", "grep", "glob", "search", "list", "ls", "find"]);
const EDIT_TOOLS = new Set(["edit", "write", "apply_patch", "patch", "multiedit"]);
const SHELL_TOOLS = new Set(["shell", "bash", "exec", "command"]);

// Split long streaming markdown into stable completed prefix blocks + live tail
// so completed paragraphs & fenced code blocks don't re-parse on every 50ms delta.
function splitStreamingMarkdown(source: string): [string, string] {
  if (source.length < 400) return ["", source];
  let inFence = false;
  let lastSafeBreak = -1;
  const lines = source.split("\n");
  let offset = 0;
  for (let i = 0; i < lines.length - 1; i++) {
    const line = lines[i];
    if (/^```/.test(line.trimStart())) {
      inFence = !inFence;
    }
    offset += line.length + 1;
    if (!inFence && line.trim() === "" && i < lines.length - 2) {
      lastSafeBreak = offset;
    }
  }
  if (lastSafeBreak <= 0) return ["", source];
  return [source.slice(0, lastSafeBreak), source.slice(lastSafeBreak)];
}

const MarkdownChunk = memo(function MarkdownChunk({
  text,
  skipHighlight,
}: {
  text: string;
  skipHighlight?: boolean;
}) {
  const [shikiRev, setShikiRev] = useState(0);
  const fencedLangs = useMemo(() => (text.includes("```") ? extractFencedLangs(text) : null), [text]);

  useEffect(() => {
    if (!fencedLangs || fencedLangs.size === 0 || skipHighlight) return;
    return subscribeShikiReady(() => setShikiRev((r) => r + 1), fencedLangs);
  }, [fencedLangs, skipHighlight]);

  const html = useMemo(
    () => renderMarkdownHtml(text, skipHighlight ? { skipHighlight: true } : undefined),
    [text, shikiRev, skipHighlight],
  );

  const onClick = useCallback((e: React.MouseEvent<HTMLDivElement>) => {
    const target = e.target as HTMLElement | null;
    const btn = target?.closest<HTMLButtonElement>("[data-copy-code]");
    if (!btn) return;
    const block = btn.closest(".ez-code-block");
    const code = block?.querySelector("pre")?.textContent ?? "";
    if (!code) return;
    navigator.clipboard?.writeText(code).then(() => {
      const prev = btn.textContent;
      btn.textContent = "복사됨";
      window.setTimeout(() => { btn.textContent = prev || "복사"; }, 1400);
    }).catch(() => toast("클립보드 복사 실패", "error"));
  }, []);

  return (
    <div
      className="prose-ez text-[13.5px]"
      onClick={onClick}
      dangerouslySetInnerHTML={{ __html: html }}
    />
  );
});

const MarkdownBlock = memo(function MarkdownBlock({
  text,
  skipHighlight,
  streaming,
}: {
  text: string;
  skipHighlight?: boolean;
  streaming?: boolean;
}) {
  if (!streaming) {
    return <MarkdownChunk text={text} skipHighlight={skipHighlight} />;
  }
  const [prefix, tail] = splitStreamingMarkdown(text);
  if (!prefix) {
    return <MarkdownChunk text={tail} skipHighlight={skipHighlight} />;
  }
  return (
    <>
      <MarkdownChunk text={prefix} skipHighlight={skipHighlight} />
      {tail ? <MarkdownChunk text={tail} skipHighlight={skipHighlight} /> : null}
    </>
  );
});

export const MessageTurn = memo(function MessageTurn({
  message,
  assistantLabel,
  workspaceId,
  surfaces,
  attentionItems,
  streaming,
  highlighted,
  onRetry,
  onSurfaceUpdated,
}: {
  message: Message;
  assistantLabel: string;
  workspaceId: string;
  surfaces: GeneratedSurfaceEntry[];
  attentionItems: AttentionItem[];
  streaming?: boolean;
  highlighted?: boolean;
  onRetry?: (messageId: string, text: string) => void;
  onSurfaceUpdated: () => void;
}) {
  const jumpToFile = useUI((s) => s.jumpToFile);
  const reducedMotion = useUI((s) => s.reducedMotion);
  const skipHighlight = Boolean(streaming && reducedMotion);
  const [copied, setCopied] = useState(false);

  function copyMessage() {
    if (!message.text) return;
    navigator.clipboard?.writeText(message.text).then(() => {
      setCopied(true);
      window.setTimeout(() => setCopied(false), 1400);
    }).catch(() => {});
  }

  // Group consecutive read/search tools for clean summary-first scanning.
  // Called unconditionally before any role early-return (React Rules of Hooks).
  const renderedNodes = useMemo(() => {
    if (message.role === "user") return [] as React.ReactNode[];
    const parts = message.parts ?? [];
    const nodes: React.ReactNode[] = [];
    let offset = 0;

    for (let i = 0; i < parts.length; i++) {
      const part = parts[i];
      if (part.kind === "text") {
        const end = Math.min(message.text.length, Math.max(offset, part.end ?? offset));
        if (end > offset) {
          nodes.push(
            <MarkdownBlock
              key={`text:${part.id}`}
              text={message.text.slice(offset, end)}
              skipHighlight={skipHighlight}
              streaming={streaming}
            />,
          );
        }
        offset = end;
      } else if (part.kind === "reasoning") {
        nodes.push(<ReasoningCard key={`reason:${part.id}`} part={part} />);
      } else if (part.kind === "tool" && READ_TOOLS.has((part.name ?? "").toLowerCase())) {
        const group: ConversationPart[] = [part];
        while (
          i + 1 < parts.length &&
          parts[i + 1].kind === "tool" &&
          READ_TOOLS.has((parts[i + 1].name ?? "").toLowerCase())
        ) {
          group.push(parts[++i]);
        }
        nodes.push(
          <ReadGroupCard
            key={`readgroup:${part.id}`}
            items={group}
            workspaceId={workspaceId}
            onJump={jumpToFile}
          />,
        );
      } else {
        nodes.push(
          <ToolOperationCard
            key={`op:${part.kind}:${part.id}`}
            part={part}
            workspaceId={workspaceId}
            onJump={jumpToFile}
          />,
        );
        if (part.call) {
          const matchedSurfaces = surfaces.filter((s) => s.call === part.call);
          for (const s of matchedSurfaces) {
            nodes.push(<RichCard key={s.id} entry={s} workspaceId={workspaceId} onSubmitted={onSurfaceUpdated} />);
          }
          const matchedAttention = attentionItems.filter((a) => a.call === part.call);
          for (const a of matchedAttention) {
            nodes.push(<AttentionCard key={a.id} item={a} inline />);
          }
        }
      }
    }

    if (offset < message.text.length) {
      nodes.push(
        <MarkdownBlock
          key="tail-text"
          text={message.text.slice(offset)}
          skipHighlight={skipHighlight}
          streaming={streaming}
        />,
      );
    }

    // Any message-level surfaces/attention not tied to a specific tool call
    const attachedCalls = new Set(parts.map((p) => p.call).filter(Boolean));
    for (const s of surfaces) {
      if (!s.call || !attachedCalls.has(s.call)) {
        nodes.push(<RichCard key={`unmatched-s:${s.id}`} entry={s} workspaceId={workspaceId} onSubmitted={onSurfaceUpdated} />);
      }
    }
    for (const a of attentionItems) {
      if (!a.call || !attachedCalls.has(a.call)) {
        nodes.push(<AttentionCard key={`unmatched-a:${a.id}`} item={a} inline />);
      }
    }

    return nodes;
  }, [message, workspaceId, surfaces, attentionItems, jumpToFile, onSurfaceUpdated, skipHighlight, streaming]);

  if (message.role === "user") {
    return (
      <div
        data-message-id={message.id}
        className={cn(
          "group flex justify-end py-2 rounded-lg transition-colors",
          highlighted && "ring-2 ring-accent/70 bg-accent/8 px-2",
        )}
      >
        <div className="max-w-[85%] rounded-2xl rounded-tr-sm bg-accent/14 border border-accent/30 px-3.5 py-2.5 text-[13.5px] text-text space-y-1.5">
          {message.parts && message.parts.length > 0 && (
            <div className="flex flex-wrap gap-1.5">
              {message.parts.map((p) => (
                <span key={p.id} className="inline-flex items-center gap-1 px-2 py-0.5 rounded bg-panel border border-border text-[11px] font-mono text-dim">
                  <FileCode2 size={11} className="text-accent" />
                  {p.name || p.path || p.kind}
                </span>
              ))}
            </div>
          )}
          {message.text && <div className="whitespace-pre-wrap break-words leading-relaxed">{message.text}</div>}
          <div className="flex items-center justify-end gap-2 pt-0.5">
            {message.text && (
              <div className="flex items-center gap-1 sm:opacity-0 sm:group-hover:opacity-100 focus-within:opacity-100 transition-opacity">
                <button
                  type="button"
                  onClick={copyMessage}
                  title="메시지 복사"
                  className="inline-flex items-center gap-1 px-1.5 py-0.5 rounded text-[11px] text-faint hover:text-text hover:bg-panel2 cursor-pointer"
                >
                  {copied ? <Check size={11} className="text-success" /> : <Copy size={11} />}
                  <span>{copied ? "복사됨" : "복사"}</span>
                </button>
                {onRetry && (
                  <button
                    type="button"
                    onClick={() => onRetry(message.id, message.text)}
                    title="다시 보내기 (입력창에 불러오기)"
                    className="inline-flex items-center gap-1 px-1.5 py-0.5 rounded text-[11px] text-faint hover:text-accent hover:bg-panel2 cursor-pointer"
                  >
                    <RotateCcw size={11} />
                    <span>다시 시도</span>
                  </button>
                )}
              </div>
            )}
            {message.created ? (
              <span className="text-[10.5px] text-faint tabular-nums">{formatClockTime(message.created)}</span>
            ) : null}
          </div>
        </div>
      </div>
    );
  }

  return (
    <article
      data-message-id={message.id}
      className={cn(
        "group py-3 border-b border-border/50 last:border-b-0 rounded-lg transition-colors",
        highlighted && "ring-2 ring-accent/70 bg-accent/8 px-2",
      )}
    >
      <div className="flex flex-wrap items-center gap-x-2 gap-y-1 mb-1.5">
        <div className="h-5 w-5 rounded bg-panel2 border border-border flex items-center justify-center text-accent shrink-0">
          <Terminal size={11} />
        </div>
        <span className="text-[12px] font-semibold text-text whitespace-nowrap shrink-0">{assistantLabel}</span>
        {message.model && (
          <span className="hidden sm:inline text-[11px] font-mono text-faint truncate max-w-[180px]">{message.model}</span>
        )}
        {message.created ? (
          <span className="text-[11px] text-faint whitespace-nowrap shrink-0">{formatClockTime(message.created)}</span>
        ) : null}
        {message.usage && message.usage.total ? (
          <span className="text-[10.5px] font-mono text-faint whitespace-nowrap shrink-0">
            {formatTokens(message.usage.total)} tok
          </span>
        ) : null}
        <div className="ml-auto flex items-center gap-1 shrink-0 sm:opacity-0 sm:group-hover:opacity-100 focus-within:opacity-100 transition-opacity">
          {message.text && (
            <button
              type="button"
              onClick={copyMessage}
              title="메시지 복사"
              className="inline-flex items-center gap-1 px-1.5 py-0.5 rounded text-[11px] text-faint hover:text-text hover:bg-panel2 cursor-pointer whitespace-nowrap shrink-0"
            >
              {copied ? <Check size={12} className="text-success" /> : <Copy size={12} />}
              <span>{copied ? "복사됨" : "복사"}</span>
            </button>
          )}
          {onRetry && (
            <button
              type="button"
              onClick={() => onRetry(message.id, "")}
              title="직전 질문 다시 시도"
              className="inline-flex items-center gap-1 px-1.5 py-0.5 rounded text-[11px] text-faint hover:text-accent hover:bg-panel2 cursor-pointer whitespace-nowrap shrink-0"
            >
              <RotateCcw size={11} />
              <span>재시도</span>
            </button>
          )}
        </div>
      </div>

      {message.truncated && (
        <div className="mb-2 text-[11.5px] text-warning bg-warning/10 border border-warning/30 rounded px-2.5 py-1.5">
          긴 응답의 실시간 미리보기 한도에 도달했습니다. 완료 후 전체 내용이 자동 동기화됩니다.
        </div>
      )}

      <div className="pl-7 space-y-2">{renderedNodes}</div>
    </article>
  );
});

function ReasoningCard({ part }: { part: ConversationPart }) {
  const isRunning = part.status === "running" || part.status === "streaming";
  const [open, setOpen] = useState(isRunning);

  useEffect(() => {
    if (!isRunning) setOpen(false);
  }, [isRunning]);

  const preview = (part.detail ?? "").trim().split("\n").slice(0, 2).join(" ");

  return (
    <div className="rounded-lg bg-panel2/45 border border-border overflow-hidden">
      <button
        type="button"
        onClick={() => setOpen((o) => !o)}
        className="w-full flex items-center gap-2 px-2.5 py-1.5 text-left text-[12px] text-dim hover:text-text cursor-pointer"
      >
        <Brain size={13} className="text-violet shrink-0" />
        <span className="font-medium shrink-0">{isRunning ? "생각하는 중…" : "생각 과정"}</span>
        {!open && preview && (
          <span className="text-[11.5px] text-faint truncate flex-1 italic">{preview}</span>
        )}
        <span className="ml-auto text-faint shrink-0">
          {open ? <ChevronDown size={13} /> : <ChevronRight size={13} />}
        </span>
      </button>
      {open && part.detail && (
        <div className="px-3 pb-2.5 pt-1 text-[12px] text-dim whitespace-pre-wrap leading-relaxed border-t border-border/60 max-h-64 overflow-y-auto">
          {part.detail}
        </div>
      )}
    </div>
  );
}

function ReadGroupCard({
  items,
  workspaceId,
  onJump,
}: {
  items: ConversationPart[];
  workspaceId: string;
  onJump: (wsId: string, path: string, opts?: { diff?: boolean }) => void;
}) {
  const [open, setOpen] = useState(false);
  const paths = items.map((i) => i.path || (typeof i.input?.pattern === "string" ? i.input.pattern : i.name)).filter(Boolean);
  const summary = items.length === 1
    ? `${items[0].name}: ${paths[0] ?? ""}`
    : `파일 읽기·검색 ${items.length}건`;

  return (
    <div className="rounded-lg bg-panel2/40 border border-border overflow-hidden">
      <button
        type="button"
        onClick={() => setOpen((o) => !o)}
        className="w-full flex items-center gap-2 px-2.5 py-1.5 text-left text-[12px] text-dim hover:text-text cursor-pointer"
      >
        <FileSearch size={13} className="text-cyan shrink-0" />
        <span className="truncate flex-1 font-mono text-[11.5px]">{summary}</span>
        <span className="text-faint shrink-0">{open ? <ChevronDown size={13} /> : <ChevronRight size={13} />}</span>
      </button>
      {open && (
        <div className="px-2.5 pb-2 pt-1 space-y-1.5 border-t border-border/60">
          {items.map((item) => (
            <div key={item.id} className="text-[11.5px] space-y-1">
              <div className="flex items-center gap-2">
                <span className="font-mono text-dim">{item.name}</span>
                {item.path && (
                  <button
                    type="button"
                    onClick={() => onJump(workspaceId, item.path!)}
                    className="font-mono text-accent hover:underline truncate cursor-pointer"
                  >
                    {item.path}
                  </button>
                )}
              </div>
              {item.output && (
                <pre className="p-2 rounded bg-code-bg border border-border text-[11px] font-mono text-dim overflow-x-auto max-h-40">
                  {item.output}
                </pre>
              )}
            </div>
          ))}
        </div>
      )}
    </div>
  );
}

function ToolOperationCard({
  part,
  workspaceId,
  onJump,
}: {
  part: ConversationPart;
  workspaceId: string;
  onJump: (wsId: string, path: string, opts?: { diff?: boolean }) => void;
}) {
  const lower = (part.name ?? "").toLowerCase();
  const isShell = SHELL_TOOLS.has(lower) || part.kind === "shell";
  const isEdit = EDIT_TOOLS.has(lower) || part.kind === "patch";
  const isError = part.kind === "error" || part.status === "error" || part.status === "failed" || Boolean(part.error);
  const isRunning = part.status === "running" || part.status === "pending";
  const [open, setOpen] = useState(isRunning || isError || Boolean(part.diff));

  const commandLine = typeof part.input?.command === "string" ? part.input.command : "";
  const headerText = isShell
    ? commandLine || part.title || part.name || "셸 명령"
    : isEdit
      ? part.path || part.title || part.name || "파일 수정"
      : part.title || part.name || part.kind;

  return (
    <div
      className={cn(
        "rounded-lg border overflow-hidden",
        isError ? "bg-danger/8 border-danger/35" : "bg-panel2/45 border-border",
      )}
    >
      <div className="flex items-center gap-2 px-2.5 py-1.5 text-[12px]">
        <button
          type="button"
          onClick={() => setOpen((o) => !o)}
          className="flex items-center gap-2 flex-1 min-w-0 text-left cursor-pointer"
        >
          <span className="shrink-0">
            {isError ? (
              <AlertTriangle size={13} className="text-danger" />
            ) : isShell ? (
              <Terminal size={13} className="text-green" />
            ) : isEdit ? (
              <FileDiff size={13} className="text-yellow" />
            ) : (
              <Wrench size={13} className="text-dim" />
            )}
          </span>
          <span className="font-mono text-[11.5px] text-text truncate flex-1">{headerText}</span>
        </button>

        {part.path && (
          <button
            type="button"
            onClick={() => onJump(workspaceId, part.path!, { diff: isEdit })}
            className="text-[11px] text-accent hover:underline shrink-0 cursor-pointer"
          >
            {isEdit ? "Diff 열기" : "파일 열기"}
          </button>
        )}

        {part.durationMs !== undefined && part.durationMs > 0 && (
          <span className="text-[10.5px] font-mono text-faint shrink-0">
            {part.durationMs >= 1000 ? `${(part.durationMs / 1000).toFixed(1)}s` : `${part.durationMs}ms`}
          </span>
        )}

        <span
          className={cn(
            "text-[10.5px] px-1.5 py-0.5 rounded font-medium shrink-0",
            isError
              ? "bg-danger/20 text-danger"
              : isRunning
                ? "bg-status-running/20 text-status-running"
                : "bg-panel3 text-dim",
          )}
        >
          {isError ? "오류" : isRunning ? "실행 중" : "완료"}
        </span>

        <button type="button" onClick={() => setOpen((o) => !o)} className="text-faint hover:text-text cursor-pointer">
          {open ? <ChevronDown size={13} /> : <ChevronRight size={13} />}
        </button>
      </div>

      {open && (
        <div className="px-2.5 pb-2.5 pt-1.5 border-t border-border/60 space-y-2">
          {part.diff && (
            <pre className="p-2 rounded bg-code-bg border border-border text-[11.5px] font-mono overflow-x-auto max-h-60 leading-relaxed">
              {part.diff.split("\n").map((line, i) => (
                <div
                  key={i}
                  className={cn(
                    line.startsWith("+") && !line.startsWith("+++") && "bg-success/15 text-success",
                    line.startsWith("-") && !line.startsWith("---") && "bg-danger/15 text-danger",
                    line.startsWith("@@") && "text-accent",
                  )}
                >
                  {line}
                </div>
              ))}
            </pre>
          )}
          {part.error && (
            <pre className="p-2 rounded bg-danger/10 border border-danger/30 text-[11.5px] font-mono text-danger whitespace-pre-wrap overflow-x-auto max-h-48">
              {part.error}
            </pre>
          )}
          {(part.output || (!part.diff && !part.error && part.detail)) && (
            <pre className="p-2 rounded bg-code-bg border border-border text-[11.5px] font-mono text-dim whitespace-pre-wrap overflow-x-auto max-h-60">
              {part.output || part.detail}
            </pre>
          )}
        </div>
      )}
    </div>
  );
}
