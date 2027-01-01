// What a task's history says in words.
import { STATUS_LABEL, type TaskEntry, type TaskLink, type TaskStatus } from "../../lib/work";

const HANGUL = 0xac00;
const RIEUL = 8;
/** The number of the last syllable's final consonant, 0 for none. "PR" is read 피알. */
const final = (word: string) => {
  if (word.endsWith("R")) return RIEUL;
  const code = word.charCodeAt(word.length - 1) - HANGUL;
  return code >= 0 && code < 11172 ? code % 28 : 0;
};

const object = (word: string) => `${word}${final(word) ? "을" : "를"}`;
const into = (word: string) => `${word}${final(word) && final(word) !== RIEUL ? "으로" : "로"}`;

/** How often failed checks go back for one assignment (check_rounds.go). */
export const RETRIES = 3;

const FIELDS: Record<string, string> = { title: "제목", body: "내용", priority: "우선순위", starts: "시작일", due: "마감일", criteria: "완료 조건", retry: "검사 재시도 설정" };

export const LINK_KIND: Record<TaskLink["kind"], string> = { session: "세션", workspace: "작업 경로", issue: "이슈", pr: "PR", schedule: "예약", note: "메모" };

const quoted = (text: string | undefined, limit = 60) => (text ? `‘${text.length > limit ? `${text.slice(0, limit).trimEnd()}…` : text}’ ` : "");
const status = (id: string | undefined) => STATUS_LABEL[id as TaskStatus] ?? id ?? "";
const linkKind = (id: string | undefined) => LINK_KIND[id as TaskLink["kind"]] ?? "연결";

export interface EntryWords {
  /** Who or what the sentence begins with; it leads to the session when there is one. */
  lead: string;
  rest: string;
}

/** One sentence of an entry that is no comment. */
export function entryWords(e: TaskEntry): EntryWords {
  if (e.kind === "run") {
    const lead = e.label ? `‘${e.label}’` : "맡은";
    if (e.to === "succeeded") return { lead, rest: " 세션의 실행이 끝났습니다" };
    if (e.to === "failed") return { lead, rest: ` 세션의 실행이 실패했습니다${e.text ? `: ${e.text}` : ""}` };
    return { lead, rest: ` 세션의 실행이 ${e.to === "interrupted" || e.to === "cut" ? "중단되었습니다" : "끝났습니다"}` };
  }
  if (e.kind === "check") {
    const how = e.to === "passed" ? "검사를 통과했습니다" : e.to === "timeout" ? "검사가 제한 시간을 넘겨 멈췄습니다" : "검사가 실패했습니다";
    return { lead: `‘${e.text ?? ""}’`, rest: ` ${how}` };
  }
  // The app gives a task to a session only for a schedule.
  if (e.kind === "assigned" && e.actor === "app") return { lead: "예약", rest: `이 ${quoted(e.text)}세션에 맡겼습니다` };
  const [lead, particle] = { user: ["내", "가"], agent: ["에이전트", "가"], app: ["ez-code", "가"] }[e.actor];
  return { lead, rest: `${particle} ${deed(e)}` };
}

export interface ShownEntry {
  entry: TaskEntry;
  /** How often it happened in a row; `entry` is the last time. */
  times: number;
}

/** The entries with edits of the same thing, one after another, told once. */
export function foldEdits(history: readonly TaskEntry[]): ShownEntry[] {
  const out: ShownEntry[] = [];
  for (const entry of history) {
    const last = out.at(-1);
    if (entry.kind === "edited" && last?.entry.kind === "edited" && last.entry.actor === entry.actor && last.entry.text === entry.text) {
      out[out.length - 1] = { entry, times: last.times + 1 };
    } else out.push({ entry, times: 1 });
  }
  return out;
}

/** What became of checks that ran by themselves after the session was through. */
function retried(e: TaskEntry): string {
  switch (e.to) {
    case "sent":
      return `실패한 검사 ${quoted(e.text)}결과를 맡은 세션에 돌려보냈습니다 (${RETRIES}번 중 ${e.from}번째)`;
    case "spent":
      return `검사를 더 돌려보내지 않았습니다. ${RETRIES}번 고친 뒤에도 실패했습니다${e.text ? `: ${e.text}` : ""}`;
    case "paused":
      return `예산 한도에 도달해 실패한 검사 ${quoted(e.text)}결과를 돌려보내지 않았습니다`;
    case "shared":
      return "검사를 실행하지 않았습니다. 같은 작업 경로에서 다른 세션도 일하고 있습니다";
    default:
      return "검사가 끝까지 실행되지 않아 결과를 돌려보내지 않았습니다";
  }
}

function deed(e: TaskEntry): string {
  switch (e.kind) {
    case "created":
      return "작업을 만들었습니다";
    case "proposed":
      return "작업을 제안했습니다";
    case "accepted":
      return e.to === "todo" ? "제안을 받아들였습니다" : `제안을 받아들여 ${into(status(e.to))} 바꿨습니다`;
    case "status":
      return `상태를 ${status(e.from)}에서 ${into(status(e.to))} 바꿨습니다`;
    case "edited":
      return `${object((e.text ?? "").split(",").map((f) => FIELDS[f] ?? f).join(", "))} 바꿨습니다`;
    case "criterion":
      return `${quoted(e.from)}조건을 ${e.to === "met" ? "충족" : "미충족"}으로 표시했습니다${e.text ? `: ${e.text}` : ""}`;
    case "linked":
      return `${quoted(e.text)}${object(linkKind(e.to))} 연결했습니다`;
    case "unlinked":
      return `${quoted(e.text)}${linkKind(e.to)} 연결을 끊었습니다`;
    case "assigned":
      return `${quoted(e.text)}세션에 맡겼습니다`;
    case "retry":
      return retried(e);
    case "comment":
    case "run":
    case "check":
      return e.text ?? "";
  }
}
