// How an answer reads from top to bottom: its paragraphs, and between them the
// steps the agent took. Steps that are over become one line; a step that runs,
// failed or was cut off keeps a line of its own.
import { formWaits, requestPlace, surfacePlace } from "./card-sights";
import { CUT_RUN, INTERRUPTED, isInterruptPart, partFailed, type StoppedCallKind } from "./conversation-format";
import { formatDurationShort } from "./performance";
import type { ScopedSurface } from "./scoped-surfaces";
import type { StepChoices } from "./step-choices";
import { callWords, classifyToolPart, firstLine, lastLine, type CallWords, type StepCategory } from "./tool-words";
import type { AttentionItem, ConversationPart, GeneratedSurfaceEntry } from "./types";

/** `stopped`: it ran when the reply was stopped. `unfinished`: when its Provider process ended. */
export type StepState = "done" | "running" | "error" | "unfinished" | "stopped";

export interface StepItem {
  part: ConversationPart;
  category: StepCategory;
  state: StepState;
  /** Nothing of the turn comes before it. */
  first: boolean;
  /** The step a turn that is being written is at. */
  current: boolean;
  /** What the agent thought right before the call, when one line stands for both. */
  thoughts?: StepItem[];
}

export type AssistantTimelineEntry =
  | { kind: "prose"; id: string; text: string }
  | { kind: "step"; id: string; step: StepItem }
  | { kind: "group"; id: string; steps: StepItem[] }
  | { kind: "interrupted"; id: string }
  | { kind: "surface"; id: string; entry: GeneratedSurfaceEntry }
  | { kind: "panel"; id: string; panel: ScopedSurface }
  | { kind: "attention"; id: string; item: AttentionItem };

const UNSETTLED = new Set(["running", "pending", "streaming"]);

function stateOf(part: ConversationPart, category: StepCategory, stop: StoppedCallKind | undefined, cutShort: boolean, current: boolean): StepState {
  if (stop) return stop === "cut" ? "unfinished" : "stopped";
  if (partFailed(part)) return "error";
  // Nobody says when a thought ends: it goes on while nothing follows it.
  if (category === "reasoning") return current ? "running" : "done";
  if (UNSETTLED.has(part.status ?? "")) return cutShort ? "unfinished" : "running";
  return part.exit ? "error" : "done";
}

/** What an answer shows, from top to bottom. */
export function buildAssistantTimeline({
  parts,
  turnText,
  stopped,
  cutShort,
  live,
  choices,
  surfaces,
  panels,
  attentionItems,
  askedElsewhere,
}: {
  parts: ConversationPart[];
  turnText: string;
  stopped: Map<string, StoppedCallKind>;
  cutShort: boolean;
  /** The turn is being written. */
  live: boolean;
  /** What the reader opened stays as it is. */
  choices: StepChoices;
  surfaces: GeneratedSurfaceEntry[];
  panels: ScopedSurface[];
  attentionItems: AttentionItem[];
  /** Calls whose card stands below the conversation, not here. */
  askedElsewhere: readonly string[];
}): AssistantTimelineEntry[] {
  const entries: AssistantTimelineEntry[] = [];
  const attached = new Set<string>();
  let over: StepItem[] = [];

  const alone = (step: StepItem) => entries.push({ kind: "step", id: `step:${step.part.id}`, step });
  const fold = () => {
    const calls = over.filter((step) => step.category !== "reasoning");
    if (over.length === 1) alone(over[0]);
    else if (calls.length === 1 && over.at(-1) === calls[0]) alone({ ...calls[0], thoughts: over.slice(0, -1) });
    else if (over.length > 1) entries.push({ kind: "group", id: `group:${over[0].part.id}`, steps: over });
    over = [];
  };
  const proseOf = (part: ConversationPart) => {
    const start = Math.max(0, part.start ?? 0);
    return turnText.slice(start, Math.min(turnText.length, Math.max(start, part.end ?? turnText.length)));
  };

  let at = parts.length - 1;
  while (at >= 0 && parts[at].kind === "text" && !proseOf(parts[at]).trim()) at--;

  parts.forEach((part, index) => {
    if (part.kind === "text") {
      const text = proseOf(part);
      if (!text.trim()) return;
      fold();
      entries.push({ kind: "prose", id: `text:${part.id}`, text });
      return;
    }
    if (isInterruptPart(part)) {
      fold();
      entries.push({ kind: "interrupted", id: `stop:${part.id}` });
      return;
    }

    const category = classifyToolPart(part);
    const current = live && index === at;
    const state = stateOf(part, category, stopped.get(part.id), cutShort, current);
    // A Provider can keep what was thought to itself.
    if (category === "reasoning" && state === "done" && !part.detail?.trim()) return;
    const fresh = part.call && !attached.has(part.call) ? part.call : undefined;
    const asks = fresh ? attentionItems.filter((item) => item.call === fresh) : [];
    const shownSurfaces = fresh ? surfaces.filter((s) => s.call === fresh) : [];
    const shownPanels = fresh ? panels.filter((p) => p.call === fresh) : [];
    const step: StepItem = { part, category, state, current, first: entries.length === 0 && over.length === 0 };

    if (state === "running" && (asks.length > 0 || shownSurfaces.some(formWaits) || (part.call && askedElsewhere.includes(part.call)))) {
      // It waits for an answer. Its card says all of it, and stands for it until then.
      fold();
    } else if (state !== "done" || category === "note" || current) {
      // The step a live turn is at keeps its line when it is over, until the next
      // one begins: work that goes from call to call changes a line, and does not
      // make one come and go.
      fold();
      alone(step);
    } else {
      if (choices.begins(part.id)) fold();
      over.push(step);
      if (choices.ends(part.id)) fold();
    }

    if (!fresh || shownSurfaces.length + shownPanels.length + asks.length === 0) return;
    // What a call drew or asks stands where the call does.
    attached.add(fresh);
    fold();
    for (const entry of shownSurfaces) entries.push({ kind: "surface", id: surfacePlace(entry), entry });
    for (const panel of shownPanels) entries.push({ kind: "panel", id: `panel:${panel.id}`, panel });
    for (const item of asks) entries.push({ kind: "attention", id: requestPlace(item), item });
  });
  fold();

  if (parts.length === 0 && turnText) {
    entries.push({ kind: "prose", id: "plain-text", text: turnText });
  }
  const loose = (call?: string) => !call || !attached.has(call);
  for (const entry of surfaces) if (loose(entry.call)) entries.push({ kind: "surface", id: surfacePlace(entry), entry });
  for (const panel of panels) if (loose(panel.call)) entries.push({ kind: "panel", id: `panel:${panel.id}`, panel });
  for (const item of attentionItems) if (loose(item.call)) entries.push({ kind: "attention", id: requestPlace(item), item });
  return entries;
}

export interface LineWords extends CallWords {
  /** How it ended: "종료 코드 2", "중단됨". */
  note?: string;
  /** Why it failed, in the Provider's words. */
  reason?: string;
}

/** The line of one step: "go test ./..." "실행 실패" "종료 코드 2". */
export function stepWords({ part, category, state }: StepItem, folder?: string): LineWords {
  const words = callWords(part, folder, state === "done");
  const exit = part.exit ? `종료 코드 ${part.exit}` : "";
  switch (state) {
    case "running":
      return category === "reasoning" ? { ...words, verb: "생각하는 중" } : { ...words, verb: `${words.verb} 중` };
    case "error":
      if (category === "note") return words;
      // A command that ran to its end and says no: its code tells that.
      if (!partFailed(part)) return { ...words, note: exit };
      // Before the reason of a command stands what it printed.
      return { ...words, verb: `${words.verb} 실패`, ...(exit ? { note: exit } : { reason: (category === "shell" ? lastLine : firstLine)(part.error ?? "") }) };
    case "unfinished":
      return { ...words, note: CUT_RUN.step };
    case "stopped":
      return { ...words, note: INTERRUPTED.label };
    default:
      return words;
  }
}

/** How long these steps took together, for who asks. */
export function stepsTime(steps: readonly StepItem[]): string {
  const ms = steps.reduce((sum, { part }) => sum + Math.max(0, part.durationMs ?? 0), 0);
  return ms > 0 ? formatDurationShort(ms) : "";
}
