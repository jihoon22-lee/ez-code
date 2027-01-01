// The steps between the paragraphs of an answer: a quiet line each, or one
// line for several that are over. No line is a box. What a line opens stands
// indented below it. Rendered in transcript rows (lib/transcript-rows.test.ts).
import { useMemo, useState, type ReactNode } from "react";
import { AlertTriangle, ChevronDown, ChevronRight, CircleStop } from "lucide-react";
import { INTERRUPTED, stoppedCallOutput } from "../../lib/conversation-format";
import { diffSections } from "../../lib/diff-sections";
import type { StepChoices } from "../../lib/step-choices";
import { stepsTime, stepWords, type LineWords, type StepItem, type StepState } from "../../lib/tool-grouping";
import { commandOf, firstLine, linesOf, shortPath, stepsSentence, type LineCounts } from "../../lib/tool-words";
import type { ConversationPart } from "../../lib/types";
import { useT } from "../../lib/use-t";
import { cn } from "../../lib/utils";
import { Target } from "../SessionProgress";
import { BackgroundButton, ShellOutput, useEndInSight, type ShellBackground } from "../ShellToolLive";

/** What every line of a turn needs to know of its surroundings. */
export interface StepPlace {
  workspaceId: string;
  workspaceDir?: string;
  onJump: (workspaceId: string, path: string, opts?: { line?: number; diff?: boolean }) => void;
  /** Offered on a running command while its Provider can move it to the background. */
  background?: ShellBackground;
  choices: StepChoices;
}

/** One line for these steps, or for the one call among them. */
export function StepLine({ step, place, inGroup }: { step: StepItem; place: StepPlace; inGroup?: boolean }) {
  if (step.category === "reasoning") return <ThoughtLine step={step} place={place} inGroup={inGroup} />;
  if (step.part.kind === "error") return <FailedReply part={step.part} />;
  return <ToolLine step={step} place={place} inGroup={inGroup} />;
}

/** Open or not: as the reader chose, and until then as the line itself is at. */
function useStepOpen(choices: StepChoices, line: string, initially: boolean, steps?: readonly [string, string]) {
  const [chosen, setChosen] = useState(() => choices.opened(line));
  const choose = (open: boolean) => {
    choices.set(line, open, steps);
    setChosen(open);
  };
  return { open: chosen ?? initially, chosen, choose };
}

/** One sign at the left: it opens, it runs, it needs an answer, it failed, it was cut off. The words beside it say the same. */
function Mark({ state, waits, opens, open }: { state: StepState; waits?: boolean; opens: boolean; open: boolean }) {
  if (state === "running") return <span aria-hidden className={cn("h-2 w-2 rounded-full", waits ? "bg-status-input" : "bg-status-running ez-living-dot")} />;
  if (state === "error") return <AlertTriangle size={13} className="text-danger" />;
  if (state !== "done") return <CircleStop size={13} className="text-faint" />;
  if (!opens) return <span aria-hidden className="h-1 w-1 rounded-full bg-faint" />;
  return open ? <ChevronDown size={13} /> : <ChevronRight size={13} />;
}

function Line({
  state,
  waits,
  open,
  onToggle,
  title,
  end,
  children,
}: {
  state: StepState;
  /** It is held up until somebody answers. */
  waits?: boolean;
  open: boolean;
  /** Left out when there is nothing to open. */
  onToggle?: () => void;
  title?: string;
  /** What stands at the right end, outside the button. */
  end?: ReactNode;
  children: ReactNode;
}) {
  const Head = onToggle ? "button" : "div";
  const Chevron = open ? ChevronDown : ChevronRight;
  return (
    <div className="group/line flex items-center gap-2 min-w-0 text-13 leading-[20px] text-dim">
      <Head
        {...(onToggle && { type: "button" as const, "aria-expanded": open, onClick: onToggle })}
        title={title || undefined}
        className={cn(
          "flex flex-1 items-center min-w-0 min-h-24px max-md:min-h-[44px] pointer-coarse:min-h-[44px] text-left",
          onToggle && "cursor-pointer hover:text-text",
        )}
      >
        <span className="flex items-start gap-1.5 min-w-0">
          <span className="flex h-[20px] w-[16px] shrink-0 items-center justify-center">
            <Mark state={state} waits={waits} opens={Boolean(onToggle)} open={open} />
          </span>
          {children}
          {onToggle && state !== "done" && (
            <Chevron
              size={13}
              className={cn(
                "mt-[3.5px] shrink-0",
                !open && "opacity-0 group-hover/line:opacity-100 group-focus-within/line:opacity-100 [@media(hover:none)]:opacity-100",
              )}
            />
          )}
        </span>
      </Head>
      {end}
    </div>
  );
}

/** What a line opens, under its words. */
function Opened({ children, ...data }: { children: ReactNode; "data-tool-cluster-items"?: boolean }) {
  return (
    <div {...data} className="ml-[22px] pt-1 pb-2 space-y-2">
      {children}
    </div>
  );
}

function Counts({ lines }: { lines?: LineCounts }) {
  if (!lines || (lines.added === 0 && lines.deleted === 0)) return null;
  return (
    <span className="shrink-0 font-mono text-12 tabular-nums whitespace-nowrap">
      {lines.added > 0 && <span className="text-success">+{lines.added.toLocaleString("ko-KR")}</span>}
      {lines.added > 0 && lines.deleted > 0 && " "}
      {lines.deleted > 0 && <span className="text-danger">−{lines.deleted.toLocaleString("ko-KR")}</span>}
    </span>
  );
}

/** `beside`: what the line says when there is room. */
function Words({ words, lines, beside }: { words: LineWords; lines?: LineCounts; beside?: string }) {
  return (
    <span className="flex items-baseline gap-1.5 min-w-0">
      <Target doing={words} className="text-12 text-text" />
      <span className={words.target ? "shrink-0" : "min-w-0 [overflow-wrap:anywhere]"}>{words.verb}</span>
      <Counts lines={lines} />
      {words.note && <span className="shrink-0">· {words.note}</span>}
      {words.reason && <span className="min-w-0 truncate text-danger">· {words.reason}</span>}
      {beside && <span className="shrink-[20] min-w-0 truncate max-sm:hidden">· {beside}</span>}
    </span>
  );
}

const linkClass = "shrink-0 min-h-24px max-md:min-h-[44px] pointer-coarse:min-h-[44px] text-12 text-accent hover:underline cursor-pointer whitespace-nowrap";

/** An input longer than this many letters does not fit its line, and is shown whole below it. */
const LINE_FITS = 80;

/** One call: what it did, and below it, when opened, all that is known of it. */
function ToolLine({ step, place, inGroup }: { step: StepItem; place: StepPlace; inGroup?: boolean }) {
  const { t } = useT();
  const { part, category, state, waitsFor, current, thoughts = [] } = step;
  const { workspaceId, workspaceDir, onJump, choices } = place;
  const words = stepWords(step, workspaceDir);
  const shell = category === "shell";
  // Native's closing words of a call that was cut off are not its error.
  const cut = state === "stopped" || state === "unfinished";
  const output = cut ? stoppedCallOutput(part) : outputOf(part);
  const error = cut ? "" : part.error;
  const runs = shell && state === "running" && !waitsFor;
  const background = runs ? place.background : undefined;
  // A command is watched while it prints, and read until the next step begins.
  // One that is over at once stays a line.
  const [watched, setWatched] = useState(false);
  if (runs && output && !watched) setWatched(true);
  const command = shell ? commandOf(part) : "";
  const whole = command.includes("\n") || command.length > LINE_FITS;
  const input = useMemo(() => inputLines(part, shell, words.target), [part, shell, words.target]);

  const places: { path: string; line?: number; added?: number; deleted?: number }[] =
    (part.files?.length ?? 0) > 1 ? part.files! : (part.locations ?? []).filter((at) => at.path);
  const file = places.length > 1 ? "" : places[0]?.path ?? (category === "read" || category === "edit" ? part.files?.[0]?.path ?? part.path : "");
  const line = places.length === 1 && places[0].line ? places[0].line : undefined;
  const diff = category === "edit" && !line;
  const jump = (path: string, opts: { line?: number; diff?: boolean }) => onJump(workspaceId, shortPath(path, workspaceDir), opts);

  const opens = Boolean(thoughts.length || part.intent || places.length > 1 || whole || input || part.diff || error || output);
  const { open, chosen, choose } = useStepOpen(
    choices,
    part.id,
    cut ? Boolean(output) : watched && (runs || current),
    inGroup ? undefined : [(thoughts[0] ?? step).part.id, part.id],
  );
  const shown = opens && open;
  const time = stepsTime([step]);

  return (
    <div
      data-tool-card
      data-tool-status={state}
      data-tool-call={part.call || undefined}
      data-tool-shell={shell || undefined}
      data-line
      className="min-w-0"
    >
      <Line
        state={state}
        waits={Boolean(waitsFor)}
        open={shown}
        onToggle={opens ? () => choose(!open) : undefined}
        title={[words.target, words.verb].filter(Boolean).join(" ") + (time && ` · ${time}`)}
        end={
          <>
            {background && <BackgroundButton pending={background.pending} onClick={background.run} />}
            {part.auto && (
              <span data-tool-auto={part.auto} title={t(`approval.auto.${part.auto}`)} className="shrink-0 text-12">
                {t("approval.auto")}
              </span>
            )}
            {file && (
              <button
                type="button"
                title={line ? `${shortPath(file, workspaceDir)}:${line}` : shortPath(file, workspaceDir)}
                onClick={() => jump(file, { line, diff })}
                className={cn(linkClass, !shown && "opacity-0 group-hover/line:opacity-100 focus-visible:opacity-100 [@media(hover:none)]:hidden")}
              >
                {diff ? "Diff 열기" : "파일 열기"}
              </button>
            )}
          </>
        }
      >
        {/* What stands whole below the line is not said in it too. */}
        <Words
          words={shown ? { ...words, reason: undefined } : words}
          lines={state === "done" ? linesOf([part]) : undefined}
          beside={shown ? undefined : part.intent || (part.kind === "retry" ? firstLine(part.detail ?? "") : undefined)}
        />
      </Line>

      {shown && (
        <Opened>
          {thoughts.length > 0 && (
            <div>
              {thoughts.map((thought) => (
                <ThoughtLine key={thought.part.id} step={thought} place={place} inGroup />
              ))}
            </div>
          )}
          {part.intent && (
            <p data-tool-intent className="text-13 text-dim">
              {part.intent}
            </p>
          )}
          {places.length > 1 && (
            <div data-tool-locations className="flex flex-wrap items-center gap-x-4">
              {places.map((at, i) => (
                <button
                  key={`${at.path}:${at.line ?? 0}:${i}`}
                  type="button"
                  onClick={() => jump(at.path, { line: at.line || undefined, diff: category === "edit" && !at.line })}
                  className={cn(linkClass, "inline-flex items-center gap-1.5 min-w-0 shrink font-mono")}
                >
                  <span className="truncate">{shortPath(at.path, workspaceDir) + (at.line ? `:${at.line}` : "")}</span>
                  {at.added !== undefined && at.deleted !== undefined && <Counts lines={{ added: at.added, deleted: at.deleted }} />}
                </button>
              ))}
            </div>
          )}
          {whole && <pre className={cn(boxClass, "text-text whitespace-pre-wrap [overflow-wrap:anywhere] max-h-60")}>{command}</pre>}
          {input && (
            <pre data-tool-input className={cn(boxClass, "text-dim whitespace-pre-wrap [overflow-wrap:anywhere] max-h-36")}>
              {input}
            </pre>
          )}
          {part.diff && <DiffText diff={part.diff} folder={workspaceDir} />}
          {error && <pre className="p-2 rounded bg-danger/10 text-12 font-mono text-danger whitespace-pre-wrap [overflow-wrap:anywhere] overflow-y-auto max-h-48">{error}</pre>}
          {output &&
            (category === "note" ? (
              <Thought text={output} />
            ) : shell ? (
              // Who scrolls back in it is reading: it stays open when the command ends.
              <ShellOutput text={output} live={runs} onRead={() => chosen === undefined && choose(true)} />
            ) : (
              <pre className={cn(boxClass, "text-dim whitespace-pre-wrap [overflow-wrap:anywhere] max-h-60")}>{output}</pre>
            ))}
        </Opened>
      )}
    </div>
  );
}

const boxClass = "p-2 rounded bg-code-bg text-12 font-mono overflow-x-hidden overflow-y-auto";

/** What a call answered. The detail of a tool repeats its input. */
function outputOf(part: ConversationPart): string {
  return part.output || (part.kind === "tool" || part.kind === "shell" ? "" : part.detail) || "";
}

/** Inputs that the diff shows as what came of them. */
const WRITTEN = new Set(["content", "newString", "oldString", "new_string", "old_string", "newText", "oldText", "patch", "patchText", "input", "edits", "diff"]);
/** What a command was given beside itself. */
const AROUND_COMMAND = new Set(["workdir", "cwd"]);

/** The inputs the line does not show already. */
function inputLines(part: ConversationPart, shell: boolean, target: string): string {
  return Object.entries(part.input ?? {})
    .filter(([key, value]) => {
      if (value === undefined || value === null || value === "" || value === target || value === part.path) return false;
      return shell ? AROUND_COMMAND.has(key) : !(part.diff && WRITTEN.has(key));
    })
    .slice(0, 8)
    .map(([key, value]) => {
      const text = typeof value === "string" ? value : JSON.stringify(value);
      return `${key}: ${text.length > 240 ? `${text.slice(0, 240)}…` : text}`;
    })
    .join("\n");
}

function DiffText({ diff, folder }: { diff: string; folder?: string }) {
  const sections = useMemo(() => diffSections(diff), [diff]);
  return (
    <pre className="p-2 rounded bg-code-bg text-12 leading-relaxed font-mono overflow-auto max-h-60">
      <div className="w-max min-w-full">
        {sections.map((section, i) => (
          <div key={i} className={cn(i > 0 && "mt-2")}>
            {sections.length > 1 && <div className="text-text">{shortPath(section.name, folder)}</div>}
            {section.lines.map((text, j) => (
              <div
                key={j}
                className={cn(
                  text.startsWith("+") && "bg-success/15 text-success",
                  text.startsWith("-") && "bg-danger/15 text-danger",
                  text.startsWith("@@") && "text-faint",
                )}
              >
                {text || " "}
              </div>
            ))}
          </div>
        ))}
      </div>
    </pre>
  );
}

/** What was thought, or a summary of the conversation: read as text. While it is written its end stays in sight. */
function Thought({ text, live = false, onRead }: { text: string; live?: boolean; onRead?: () => void }) {
  const end = useEndInSight<HTMLDivElement>(text, live, onRead);
  return (
    <div {...end} className="text-13 text-dim whitespace-pre-wrap [overflow-wrap:anywhere] leading-relaxed max-h-64 overflow-y-auto">
      {text}
    </div>
  );
}

function ThoughtLine({ step, place, inGroup }: { step: StepItem; place: StepPlace; inGroup?: boolean }) {
  const { part, state, first } = step;
  const running = state === "running";
  const text = (part.detail ?? "").trim();
  // The first one is what there is to see of an answer that has just begun.
  const { open, chosen, choose } = useStepOpen(place.choices, part.id, running && first, inGroup ? undefined : [part.id, part.id]);
  const shown = open && Boolean(text);
  return (
    <div data-reasoning-card data-line className="min-w-0">
      <Line state={state} open={shown} onToggle={text ? () => choose(!open) : undefined}>
        <span className="flex items-baseline gap-1.5 min-w-0">
          <span className="shrink-0">{running ? "생각하는 중" : "생각"}</span>
          {!shown && text && <span className="min-w-0 truncate text-faint">{text.split("\n", 2).join(" ").replaceAll("**", "")}</span>}
        </span>
      </Line>
      {shown && (
        <Opened>
          <Thought text={text} live={running} onRead={() => chosen === undefined && choose(true)} />
        </Opened>
      )}
    </div>
  );
}

/** Several steps that are over, in one sentence. */
export function StepGroup({ id, steps, place }: { id: string; steps: StepItem[]; place: StepPlace }) {
  const { open, choose } = useStepOpen(place.choices, id, false, [steps[0].part.id, steps.at(-1)!.part.id]);
  const parts = useMemo(() => steps.map((step) => step.part), [steps]);
  const sentence = useMemo(() => stepsSentence(parts, place.workspaceDir), [parts, place.workspaceDir]);
  const time = stepsTime(steps);
  return (
    <div data-tool-cluster data-tool-cluster-count={steps.length} data-line className="min-w-0">
      <Line state="done" open={open} onToggle={() => choose(!open)} title={`${steps.length}단계${time && ` · ${time}`}`}>
        <Words words={{ target: "", verb: sentence }} lines={linesOf(parts)} />
      </Line>
      {open && (
        <Opened data-tool-cluster-items>
          <div>
            {steps.map((step) => (
              <StepLine key={step.part.id} step={step} place={place} inGroup />
            ))}
          </div>
        </Opened>
      )}
    </div>
  );
}

/** The reply itself failed: all of what the Provider says about it, in sight. */
function FailedReply({ part }: { part: ConversationPart }) {
  return (
    <div data-tool-card data-tool-status="error" data-line className="min-w-0">
      <Line state="error" open={false}>
        <span className="text-danger [overflow-wrap:anywhere]">{part.name || "오류"}</span>
      </Line>
      {(part.error || part.detail) && (
        <div className="ml-[22px] pb-1 text-13 text-text whitespace-pre-wrap [overflow-wrap:anywhere]">{part.error || part.detail}</div>
      )}
    </div>
  );
}

/** The reply was stopped, by the user or with its Provider process: a quiet line, not an error. */
export function InterruptedMark() {
  return (
    <div data-turn-interrupted data-line>
      <Line state="stopped" open={false}>
        <span>
          {INTERRUPTED.label} · {INTERRUPTED.text}
        </span>
      </Line>
    </div>
  );
}
