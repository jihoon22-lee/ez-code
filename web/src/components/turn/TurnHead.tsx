// What is known of a turn and what can be done with it. On a desktop that is a
// thin line above the turn: it has its place at all times and is seen while
// the turn is pointed at, so nothing moves. On a touch screen it is one button
// beside the turn, whose menu says and does the same.
import { useCallback, useEffect, useRef, useState, type ReactNode } from "react";
import { Check, Copy, History, MoreHorizontal, RotateCcw, Square, Volume2 } from "lucide-react";
import type { CopyFormat } from "../../lib/conversation-actions";
import type { SurfaceSummary } from "../../lib/conversation-format";
import { buildTurnMenu, CONVERSATION_TERMS } from "../../lib/menus/conversation-menus";
import type { TurnPerformance } from "../../lib/performance";
import { copyTurn } from "../../lib/turn-actions";
import type { GroupedTurn } from "../../lib/turn-grouping";
import type { GeneratedSurfaceEntry } from "../../lib/types";
import { cn, formatClockTime, formatTokens, modelLabel } from "../../lib/utils";
import { ActionMenu, type MenuSource } from "../../ui/action-menu";
import { LivePerformance, PerformanceButton, performanceWords } from "./TurnPerformance";
import type { TurnSpeech } from "./use-turn-speech";

/** What can be done with a turn. What is left out is not offered. */
export interface TurnTools {
  copy: (format: CopyFormat) => void;
  /** What the last copy took along, for a short while. */
  copied: string;
  copyWithQuestion?: () => void;
  copyFromHere?: () => void;
  select?: () => void;
  /** Puts the question into the input once more. */
  retry?: () => void;
  /** Brings back the files as they were before the question, or says why that cannot be. */
  restore?: { reason?: string; run: () => void };
  speech?: TurnSpeech & { model: string };
  performance?: { of: TurnPerformance; open: boolean; toggle: () => void };
}

const STEP_KINDS = new Set(["tool", "shell", "patch", "subtask", "file", "compaction"]);

/** One menu for the "…" button and for the turn's right click, long press and Shift+F10. */
export function turnMenu(turn: GroupedTurn, tools: TurnTools): MenuSource {
  return () =>
    buildTurnMenu(
      {
        kind: turn.kind,
        hasSteps: turn.kind === "assistant" && turn.parts.some((p) => STEP_KINDS.has(p.kind)),
        ranges: Boolean(tools.copyFromHere && tools.copyWithQuestion && tools.select),
        retry: Boolean(tools.retry),
        restore: tools.restore,
        speech: tools.speech?.state,
        performance: tools.performance,
      },
      {
        copy: tools.copy,
        copyWithQuestion: () => tools.copyWithQuestion?.(),
        copyFromHere: () => tools.copyFromHere?.(),
        select: () => tools.select?.(),
        retry: () => tools.retry?.(),
        restore: () => tools.restore?.run(),
        speech: () => tools.speech?.toggle(),
        performance: () => tools.performance?.toggle(),
      },
    );
}

/** Copies a turn, and says so for a moment. The shared status region tells it too (CopyDialogs). */
export function useTurnCopy(turn: GroupedTurn, workspaceDir: string | undefined, surfaces: GeneratedSurfaceEntry[]): Pick<TurnTools, "copy" | "copied"> {
  const [copied, setCopied] = useState("");
  const timer = useRef(0);
  useEffect(() => () => window.clearTimeout(timer.current), []);
  const copy = useCallback(
    (format: CopyFormat) => {
      const shown = surfaces.map((s): SurfaceSummary => ({ message: s.message, title: s.title, kind: s.kind }));
      void copyTurn(turn, format, { workspaceDir, surfaces: shown }).then((message) => {
        if (!message) return;
        setCopied(message);
        window.clearTimeout(timer.current);
        timer.current = window.setTimeout(() => setCopied(""), 1600);
      });
    },
    [turn, workspaceDir, surfaces],
  );
  return { copy, copied };
}

const who = (turn: GroupedTurn) => (turn.kind === "user" ? "내 메시지" : "응답");
const madeAt = (turn: GroupedTurn) => formatClockTime(turn.kind === "user" ? turn.message.created : turn.created);

/** "응답 · claude-sonnet-4-5 · 오후 03:21": a turn for who cannot see where it begins. */
export function turnName(turn: GroupedTurn): string {
  return [who(turn), turn.kind === "assistant" && turn.model && modelLabel(turn.model), madeAt(turn)].filter(Boolean).join(" · ");
}

/** The name of both menus of a turn: "응답 · 오후 03:21". */
export function turnMenuHeader(turn: GroupedTurn): string {
  return [who(turn), madeAt(turn)].filter(Boolean).join(" · ");
}

/** What the head says on a desktop, for the menu of a touch screen. */
export function turnMenuDetail(turn: GroupedTurn, provider: string, streaming?: boolean): ReactNode {
  if (turn.kind === "user") return "";
  const words = turn.performance ? performanceWords(turn.performance) : "";
  const known = [turn.model && modelLabel(turn.model), provider, tokensOf(turn), words].filter(Boolean).join(" · ");
  if (!streaming) return known;
  return (
    <>
      {known}
      <span className="block tabular-nums">
        <LivePerformance liveTiming={turn.liveTiming} created={turn.created} />
      </span>
    </>
  );
}

const tokensOf = (turn: GroupedTurn) => (turn.kind === "assistant" && turn.totalTokens > 0 ? `${formatTokens(turn.totalTokens)} tok` : "");

/** Seen while the turn is pointed at, holds the keyboard's focus or has its menu open. It can be reached at any time. */
const ON_TURN =
  "opacity-0 group-hover/turn:opacity-100 group-has-[:focus-visible]/turn:opacity-100 group-data-[state=open]/turn:opacity-100 group-has-[[data-turn-menu][data-state=open]]/turn:opacity-100 [@media(hover:none)]:opacity-100";

const buttonClass = "inline-flex items-center gap-1 h-24px px-1.5 rounded text-dim hover:text-text hover:bg-panel2 disabled:opacity-40 cursor-pointer";

interface HeadProps {
  turn: GroupedTurn;
  provider: string;
  /** The answer comes from another model than the one before: its name is always in sight. */
  modelChanged?: boolean;
  /** The answer is being written. */
  streaming?: boolean;
  tools: TurnTools;
}

/** The line above a turn on a desktop. */
export function TurnHead({ turn, provider, modelChanged, streaming, tools }: HeadProps) {
  const { copied, copy, retry, restore, speech, performance } = tools;
  const mine = turn.kind === "user";
  const busy = Boolean(copied || performance?.open || (speech && speech.state !== "idle"));
  const shown = busy ? "" : ON_TURN;
  const model = mine ? "" : turn.model;
  const words = performance ? performanceWords(performance.of) : "";
  const facts = [!mine && provider, madeAt(turn), tokensOf(turn)].filter(Boolean).join(" · ");
  return (
    <div data-turn-head className={cn("flex items-center gap-1 h-24px text-12 text-faint whitespace-nowrap select-none", mine && "justify-end")}>
      {model && (
        <span title={model} className={cn("min-w-0 truncate", modelChanged ? "text-dim" : shown)}>
          {modelLabel(model)}
        </span>
      )}
      <span className={cn("min-w-0 truncate", shown)}>{(model && facts ? "· " : "") + facts + (facts && words ? " ·" : "")}</span>
      {performance && words && (
        <PerformanceButton
          perf={performance.of}
          open={performance.open}
          onToggle={performance.toggle}
          className={cn("min-w-0 truncate h-24px px-1 rounded cursor-pointer hover:text-text hover:bg-panel2", performance.open && "text-text", shown)}
        />
      )}
      {streaming && !mine && (
        <span className={cn("min-w-0 truncate", shown)}>
          <LivePerformance liveTiming={turn.liveTiming} created={turn.created} />
        </span>
      )}
      <span className={cn("flex items-center shrink-0", !mine && "ml-auto", shown)}>
        {retry && (
          <button type="button" onClick={retry} title={CONVERSATION_TERMS.retryHint} className={buttonClass}>
            <RotateCcw size={12} />
            다시 시도
          </button>
        )}
        {restore && (
          <button type="button" onClick={restore.run} disabled={Boolean(restore.reason)} title={restore.reason || CONVERSATION_TERMS.restoreHint} className={buttonClass}>
            <History size={12} />
            {CONVERSATION_TERMS.restore}
          </button>
        )}
        {speech && (
          <button
            type="button"
            data-turn-tts
            disabled={speech.state === "loading"}
            onClick={speech.toggle}
            aria-label={speech.state === "playing" ? CONVERSATION_TERMS.speechStop : CONVERSATION_TERMS.speech}
            title={speech.state === "playing" ? CONVERSATION_TERMS.speechStop : `${CONVERSATION_TERMS.speech} · ${speech.model}`}
            className={cn(buttonClass, speech.state === "playing" && "text-accent")}
          >
            {speech.state === "playing" ? <Square size={11} className="fill-current" /> : <Volume2 size={12} />}
            {speech.state === "playing" ? "정지" : "듣기"}
          </button>
        )}
        <button
          type="button"
          onClick={() => copy("markdown")}
          aria-label={`${who(turn)} 복사 (Markdown)`}
          title={copied || `${mine ? "내 메시지를" : "응답을"} Markdown으로 복사`}
          className={buttonClass}
        >
          {copied ? <Check size={12} className="text-success" /> : <Copy size={12} />}
          {copied ? "복사됨" : "복사"}
        </button>
        <TurnMenuButton turn={turn} tools={tools} className="size-24px rounded" />
      </span>
    </div>
  );
}

function TurnMenuButton({ turn, tools, detail, className, children }: { turn: GroupedTurn; tools: TurnTools; detail?: ReactNode; className: string; children?: ReactNode }) {
  return (
    <ActionMenu
      align="end"
      header={turnMenuHeader(turn)}
      detail={detail}
      items={turnMenu(turn, tools)}
      trigger={
        <button
          type="button"
          data-turn-menu
          aria-label={`${who(turn)} 메뉴`}
          title="메뉴"
          className={cn(
            "inline-flex shrink-0 items-center justify-center text-dim hover:text-text hover:bg-panel2 data-[state=open]:bg-panel2 data-[state=open]:text-text cursor-pointer",
            className,
          )}
        >
          {children ?? <MoreHorizontal size={14} />}
        </button>
      }
    />
  );
}

/** The same on a touch screen: a button as large as a finger, and one to stop what is read aloud. */
export function TurnHeadTouch({ turn, provider, streaming, tools }: Pick<HeadProps, "turn" | "provider" | "streaming" | "tools">) {
  const { copied, speech } = tools;
  return (
    <>
      {speech && speech.state === "playing" && (
        <button type="button" data-turn-tts onClick={speech.toggle} aria-label={CONVERSATION_TERMS.speechStop} className="inline-flex size-[44px] shrink-0 items-center justify-center rounded-lg text-accent cursor-pointer">
          <Square size={14} className="fill-current" />
        </button>
      )}
      <TurnMenuButton turn={turn} tools={tools} detail={turnMenuDetail(turn, provider, streaming)} className="size-[44px] rounded-lg">
        {copied ? <Check size={16} className="text-success" /> : <MoreHorizontal size={16} />}
      </TurnMenuButton>
    </>
  );
}
