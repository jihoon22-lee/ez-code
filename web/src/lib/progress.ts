// What a session is at, in the words every list, tab and card uses. The
// Daemon sends one summary for each session (internal/progress); this file
// only sorts and words it, and never guesses from the conversation.

import type { ProgressAgents, ProgressAsk, ProgressPlan, ProgressSummary, ProgressTool } from "./types";

export const IDLE: ProgressSummary = { state: "idle" };

/** The groups of the overview, in the order the user should look at them. */
export const PROGRESS_GROUPS = [
  { id: "reply", label: "응답 필요" },
  { id: "failed", label: "실패·중단" },
  { id: "working", label: "실행 중" },
  { id: "done", label: "확인할 결과" },
  { id: "waiting", label: "기다리는 중" },
] as const;

export type ProgressGroup = (typeof PROGRESS_GROUPS)[number]["id"];

export const GROUP_LABEL = Object.fromEntries(PROGRESS_GROUPS.map((g) => [g.id, g.label])) as Record<ProgressGroup, string>;

/** A session's group and its place there: the smaller `at` comes first. */
export interface ProgressPlace {
  group: ProgressGroup;
  at: number;
  /** Unlike a permission or question, a form has no separate inbox item. */
  form?: true;
  /** The list saw the end before the Provider confirmed its outcome. */
  unconfirmed?: true;
}

/**
 * The prompts of a session wait for its Worktree to be prepared: `waiting`
 * while that runs, `failed` once it did not work out. Then the user has to
 * decide, and looking at the session changes nothing about it. What else the
 * summary tells is of an earlier run.
 */
export function unprepared(s: ProgressSummary): boolean {
  return s.wait?.kind === "prepare";
}

/** What the session waits for is no step of its plan. */
export function besidePlan(s: ProgressSummary): boolean {
  return s.wait !== undefined && s.wait.kind !== "retry";
}

/** When the work of a session ended, or when it was found that it cannot begin. */
export function endedAt(s: ProgressSummary): number {
  return (unprepared(s) ? s.since : s.ended) ?? 0;
}

/**
 * Where a session belongs; nothing for one at rest. Who has waited longest and
 * what ended last come first. Work keeps the order it began in, so that no row
 * moves away under the pointer while it runs.
 */
export function placeOf(s: ProgressSummary): ProgressPlace | undefined {
  switch (s.state) {
    case "reply":
      return { group: "reply", at: s.since ?? 0, ...(s.ask?.kind === "form" && { form: true as const }) };
    case "failed":
    case "done":
      return { group: s.state, at: -endedAt(s), ...(s.outcome === "unknown" && { unconfirmed: true as const }) };
    case "working":
      return { group: "working", at: s.started ?? 0 };
    case "waiting":
      // The model request is tried again: the work goes on.
      return s.wait?.kind === "retry" ? { group: "working", at: s.started ?? 0 } : { group: "waiting", at: s.since ?? 0 };
    default:
      return undefined;
  }
}

/**
 * Whether the row of a session says more than its title: what it does, asks or
 * waits for, or why it stopped. That it is done is told by its dot.
 */
export function hasSecondLine(place: ProgressPlace): boolean {
  return place.group !== "done";
}

/** Whether the session works, whatever it waits for meanwhile. */
export function atWork(s: ProgressSummary): boolean {
  return placeOf(s)?.group === "working";
}

const KIND_WORDS: Record<string, string> = {
  shell: "명령",
  edit: "수정",
  read: "읽기",
  web: "웹",
  agent: "서브에이전트",
  plan: "계획 정리",
  ask: "질문",
};

const SEARCH_TOOL = /grep|glob|find|search|^rg$/i;

/** A tool call in the user's words: what is done, and with what. */
export function toolWords(tool: ProgressTool): { verb: string; target: string } {
  const verb = KIND_WORDS[tool.kind];
  if (!verb) return { verb: "도구", target: [tool.name, tool.target].filter(Boolean).join(" ") };
  if (tool.kind === "read" && SEARCH_TOOL.test(tool.name)) return { verb: "찾기", target: tool.target ?? "" };
  return { verb, target: tool.target ?? "" };
}

/** Whether what the call works with is a file, and not a command or a search. */
export function isFileTool(tool: ProgressTool): boolean {
  return tool.kind === "edit" || (tool.kind === "read" && !SEARCH_TOOL.test(tool.name));
}

/** The agents go on although the run that sent them may be over: what is sent now can wait for them. */
export function agentsGoOn(s: ProgressSummary | undefined): boolean {
  return s?.phase === "agents";
}

const PHASE_WORDS: Record<string, string> = {
  model: "모델 응답을 기다리는 중",
  thinking: "생각하는 중",
  writing: "답을 쓰는 중",
  compacting: "대화를 압축하는 중",
};

/** "서브에이전트 2개 실행, 1개 대기"; empty when none is at work. */
export function agentsText(agents: ProgressAgents | undefined): string {
  const parts = [];
  if (agents?.running) parts.push(`${agents.running}개 실행`);
  if (agents?.waiting) parts.push(`${agents.waiting}개 대기`);
  if (!parts.length) return "";
  if (agents?.failed) parts.push(`${agents.failed}개 실패`);
  return `서브에이전트 ${parts.join(", ")}`;
}

export interface Doing {
  /** What is done; the whole sentence when there is no target. */
  text: string;
  /** A command, a file, an address: shown in a fixed-width face. */
  target: string;
  /** The target is a file: when there is no room its folders go first. */
  file?: boolean;
  /** Since when, for a call that takes time. */
  since?: number;
}

/** What the work is at now. */
export function doingOf(s: ProgressSummary): Doing {
  if (s.wait?.kind === "retry") return { text: "모델 요청을 다시 시도", target: "" };
  if (s.wait?.kind === "job") return { text: "백그라운드 명령", target: s.wait.text ?? "", since: s.since };
  if (unprepared(s)) return { text: "준비 명령 실행 중", target: "" };
  if (s.wait?.kind === "checks") return { text: "마친 일을 검사하는 중", target: "" };
  if (s.wait?.kind === "limit") return { text: s.wait.until ? `사용 한도가 풀리면 이어감 (${whenText(s.wait.until)})` : "사용 한도가 풀리면 이어감", target: "" };
  if (s.phase === "agents") return { text: agentsText(s.agents) || "서브에이전트의 결과를 받는 중", target: "" };
  if (s.phase === "tool" && s.tool) {
    const { verb, target } = toolWords(s.tool);
    return { text: verb, target, file: isFileTool(s.tool), since: s.tool.started };
  }
  return { text: PHASE_WORDS[s.phase ?? ""] ?? PHASE_WORDS.model, target: "" };
}

/** How many requests of the session, and of the agents below it, wait for an answer. */
export function asksOf(s: ProgressSummary): number {
  return s.asks ?? (s.ask ? 1 : 0);
}

/** What a session that asks waits for. */
export function askText(ask: ProgressAsk): string {
  const what = ask.kind === "transfer" ? "내용 전달" : ask.kind === "permission" ? "승인 요청" : ask.kind === "form" ? "입력 양식" : "질문";
  const whose = ask.agent ? "서브에이전트의 " : "";
  return ask.text ? `${whose}${what}: ${ask.text}` : `${whose}${what}`;
}

/** Why the work ended without a result. */
export function failureText(s: ProgressSummary): string {
  if (unprepared(s)) return "준비 명령이 실패해 시작하지 못했습니다";
  if (s.outcome === "cut") return "Provider가 꺼져 실행이 중단되었습니다";
  return s.note?.text || "실행이 실패했습니다";
}

/** What came of the work: "파일 5개 변경, 6분 걸림". */
export function resultText(s: ProgressSummary): string {
  if (s.outcome === "unknown") return "실행 종료 · 결과 미확인";
  const parts = [];
  if (s.files) parts.push(`파일 ${s.files}개 변경`);
  if (s.started && s.ended && s.ended > s.started) parts.push(`${durationText(s.ended - s.started)} 걸림`);
  return parts.join(", ") || "답변을 마쳤습니다";
}

/** "8초", "1분 12초" and from five minutes on "6분", "1시간 5분". */
export function durationText(ms: number): string {
  const seconds = Math.max(0, Math.floor(ms / 1000));
  if (seconds < 60) return `${seconds}초`;
  const minutes = Math.floor(seconds / 60);
  if (minutes < 5) return seconds % 60 ? `${minutes}분 ${seconds % 60}초` : `${minutes}분`;
  if (minutes < 60) return `${minutes}분`;
  const hours = Math.floor(minutes / 60);
  if (hours < 24) return minutes % 60 ? `${hours}시간 ${minutes % 60}분` : `${hours}시간`;
  const days = Math.floor(hours / 24);
  return hours % 24 ? `${days}일 ${hours % 24}시간` : `${days}일`;
}

/** Its largest unit: "8초", "1분", "6분", "1시간". */
export function shortDuration(ms: number): string {
  return durationText(ms).split(" ")[0];
}

/** "14:30" today, "12월 26일 14:30" on another day; on the clock of this browser. */
export function whenText(at: number, now = Date.now()): string {
  const day = (ms: number) => new Date(ms).toLocaleDateString("ko-KR", { month: "long", day: "numeric" });
  const clock = new Date(at).toLocaleTimeString("ko-KR", { hour: "2-digit", minute: "2-digit", hourCycle: "h23" });
  return day(at) === day(now) ? clock : `${day(at)} ${clock}`;
}

/** Work that has given no sign for this long is worth a look. */
export const QUIET_AFTER_MS = 3 * 60_000;

/** "4분째 새 신호 없음"; empty while the work gives signs. */
export function quietText(s: ProgressSummary, now: number): string {
  if (!s.signal || !atWork(s) || s.wait) return "";
  const quiet = now - s.signal;
  return quiet < QUIET_AFTER_MS ? "" : `${shortDuration(quiet)}째 새 신호 없음`;
}

export interface Remark {
  id: "agents" | "jobs" | "repeat" | "queued" | "note";
  text: string;
  warn?: boolean;
}

/** What else is worth knowing of work in progress. Mostly nothing. */
export function remarksOf(s: ProgressSummary): Remark[] {
  const out: Remark[] = [];
  const agents = s.phase === "agents" ? "" : agentsText(s.agents);
  if (agents) out.push({ id: "agents", text: agents });
  if (s.jobs && s.wait?.kind !== "job") out.push({ id: "jobs", text: `백그라운드 명령 ${s.jobs}개` });
  if (s.repeat) out.push({ id: "repeat", text: `같은 호출 ${s.repeat}회 반복`, warn: true });
  // The one prompt that waits for the preparation goes without saying.
  if (s.queued && !(unprepared(s) && s.queued === 1)) out.push({ id: "queued", text: `대기열 ${s.queued}` });
  if (s.note?.text) out.push({ id: "note", text: s.note.text, warn: true });
  return out;
}

/** The last run failed. Whether the user has seen that changes nothing about it. */
export function runFailed(s: ProgressSummary): boolean {
  return (s.state === "failed" || s.state === "idle") && s.outcome === "failed" && !unprepared(s);
}

/**
 * Whether the line above the composer has something to say. At rest it is why
 * the last run failed, and nothing else. Some things are told close by
 * already: a preparation by its strip, the usage limit by a line of its own,
 * and a run that was cut at the end of the conversation.
 */
export function lineShows(s: ProgressSummary): boolean {
  if (unprepared(s) || s.wait?.kind === "limit") return false;
  if (runFailed(s)) return s.limit === undefined;
  return s.state === "working" || s.state === "reply" || s.state === "waiting";
}

/** What of the agent's plan is still to do. */
export function planLeft(s: ProgressSummary): number {
  return s.plan ? s.plan.total - s.plan.done : 0;
}

/** The step of the plan the session is at, or the next one. */
export function planStep(plan: ProgressPlan): string {
  return plan.current || plan.next || "";
}

export interface ProgressLine extends Partial<Doing> {
  /** "3/7" of the plan. */
  count?: string;
  text: string;
}

/** A session in one line, where there is room for no more: the step of its plan, or else what it is at. */
export function lineOf(s: ProgressSummary): ProgressLine | null {
  switch (s.state) {
    case "reply":
      return { text: s.ask ? askText(s.ask) : "응답 필요" };
    case "failed":
      return { text: failureText(s) };
    case "done":
      return { text: resultText(s) };
    case "idle":
      return null;
  }
  const step = s.plan && !besidePlan(s) ? planStep(s.plan) : "";
  if (step) return { count: `${s.plan!.done}/${s.plan!.total}`, text: step };
  return doingOf(s);
}

/** The sessions of each group in the group's order; groups without any are left out. */
export function groupsOf<T extends { key: string }>(
  sessions: Iterable<T>,
  places: Readonly<Record<string, ProgressPlace>>,
): { id: ProgressGroup; label: string; sessions: T[] }[] {
  const found = new Map<ProgressGroup, T[]>();
  for (const session of sessions) {
    const place = places[session.key];
    if (!place) continue;
    const group = found.get(place.group);
    if (group) group.push(session);
    else found.set(place.group, [session]);
  }
  return PROGRESS_GROUPS.flatMap(({ id, label }) => {
    const group = found.get(id);
    if (!group) return [];
    return [{ id, label, sessions: group.sort((a, b) => places[a.key].at - places[b.key].at || a.key.localeCompare(b.key)) }];
  });
}
