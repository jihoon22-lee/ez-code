// What a conversation says of the agent's steps: one step in its own words,
// several in a sentence that only counts. All of it is what the Provider sent.
// What a Provider did not say is not guessed: a call whose files are unknown
// is counted as a call, and a file written whole is not called new.
import { classifyTool, plainToolName, type ToolCategory } from "./tool-category";
import type { ConversationPart } from "./types";

/** `note`: what happened to the run itself, not something the agent did. */
export type StepCategory = ToolCategory | "note";

const NOTES = new Set(["error", "retry", "compaction", "file"]);

/** What OpenCode's `read` answers when it was given a folder. */
const READ_FOLDER = "Read directory ";

export function classifyToolPart(part: ConversationPart): StepCategory {
  if (part.kind === "reasoning") return "reasoning";
  if (part.kind === "shell") return "shell";
  if (part.kind === "patch") return "edit";
  if (part.kind === "subtask") return "agent";
  if (NOTES.has(part.kind)) return "note";
  const category = classifyTool(part.name);
  return category === "read" && part.output?.startsWith(READ_FOLDER) ? "list" : category;
}

/** A path as it reads from the Workspace's folder, or whole when it is elsewhere. */
export function shortPath(path: string | undefined, folder?: string): string {
  if (!path) return "";
  const root = folder?.replace(/\/+$/, "");
  return root && path.startsWith(`${root}/`) ? path.slice(root.length + 1) : path;
}

/** The first of these inputs that is a text. The Daemon tells a list only by its length ("[3 items]"). */
function inputText(part: ConversationPart, ...keys: string[]): string {
  for (const key of keys) {
    const value = part.input?.[key];
    if (typeof value === "string" && value.trim() && !/^\[\d+ items\]$/.test(value)) return value.trim();
  }
  return "";
}

/** The command of a shell call. Antigravity has a name of its own for it, and OpenCode's `execute` runs code. */
export function commandOf(part: ConversationPart): string {
  if (part.kind === "shell") return part.name?.trim() ?? "";
  return inputText(part, "command", "CommandLine", "code") || part.title?.trim() || "";
}

export type FileDeed = "read" | "add" | "change" | "write" | "delete";

export interface StepFile {
  path: string;
  what: FileDeed;
  /** How many lines came and went; both are left out when that is not known. */
  added?: number;
  deleted?: number;
}

const WRITES = new Set(["write", "write_file", "write_to_file", "create_file"]);
const DELETES = new Set(["delete", "delete_file", "rm_file"]);

/** What a call does to the files it names, as far as its tool tells. */
function deedOf(part: ConversationPart): FileDeed | undefined {
  const category = classifyToolPart(part);
  if (category === "read") return "read";
  if (category !== "edit") return undefined;
  const name = plainToolName(part.name);
  return WRITES.has(name) ? "write" : DELETES.has(name) ? "delete" : "change";
}

/** The Daemon passes on this many places of a call: so many may be more. */
const PLACES = 16;

/** The files a call read or changed, or undefined when its Provider does not say which. */
export function filesOf(part: ConversationPart): StepFile[] | undefined {
  if (part.files?.length) return part.files;
  const what = deedOf(part);
  const places = part.locations ?? [];
  if (!what || places.length >= PLACES) return undefined;
  const named = new Set(places.map((place) => place.path).filter(Boolean));
  if (named.size < 2 && part.path) return [{ path: part.path, what }];
  return named.size ? [...named].map((path) => ({ path, what })) : undefined;
}

export interface LineCounts {
  added: number;
  deleted: number;
}

/** The lines all changes of these steps added and took away; undefined when there is none or one of them is not known. */
export function linesOf(parts: readonly ConversationPart[]): LineCounts | undefined {
  const sum = { added: 0, deleted: 0 };
  let changes = 0;
  for (const part of parts) {
    if (classifyToolPart(part) !== "edit") continue;
    for (const file of part.files ?? [undefined]) {
      if (file?.added === undefined || file.deleted === undefined) return undefined;
      sum.added += file.added;
      sum.deleted += file.deleted;
      changes++;
    }
  }
  return changes ? sum : undefined;
}

type Deed = FileDeed | Exclude<ToolCategory, "reasoning" | "edit">;

/** "파일 2개를 확인하고", "파일 2개를 확인했습니다" */
const ENDINGS: Record<Deed, [on: string, end: string]> = {
  read: ["확인하고", "확인했습니다"],
  list: ["확인하고", "확인했습니다"],
  search: ["검색하고", "검색했습니다"],
  add: ["추가하고", "추가했습니다"],
  change: ["고치고", "고쳤습니다"],
  write: ["쓰고", "썼습니다"],
  delete: ["삭제하고", "삭제했습니다"],
  shell: ["실행하고", "실행했습니다"],
  web: ["조회하고", "조회했습니다"],
  browser: ["사용하고", "사용했습니다"],
  agent: ["부르고", "불렀습니다"],
  plan: ["갱신하고", "갱신했습니다"],
  ask: ["질문하고", "질문했습니다"],
  other: ["사용하고", "사용했습니다"],
};

interface Tally {
  calls: number;
  paths: Set<string>;
  /** One of the calls does not say which files it is about. */
  unknown?: boolean;
}

const ofFiles = (deed: Deed) => deed === "read" || deed === "add" || deed === "change" || deed === "write" || deed === "delete";

function objectOf(deed: Deed, tally: Tally, only: boolean): string {
  const { calls, paths, unknown } = tally;
  switch (deed) {
    case "list":
      return unknown ? `폴더를 ${calls}번` : `폴더 ${paths.size}개를`;
    case "search":
    case "ask":
      return `${calls}번`;
    case "shell":
      return `명령 ${calls}개를`;
    case "web":
      return `웹을 ${calls}번`;
    case "browser":
      return `브라우저를 ${calls}번`;
    case "agent":
      return `서브에이전트를 ${calls}번`;
    case "plan":
      return calls > 1 ? `계획을 ${calls}번` : "계획을";
    case "other":
      return `${only ? "도구를" : "다른 도구를"} ${calls}번`;
    default:
      return unknown ? `파일을 ${calls}번` : `파일 ${paths.size}개를`;
  }
}

/**
 * What these steps did, in numbers and in the order in which each kind came up
 * first: "파일 2개를 확인하고 1개를 고쳤습니다". Files are counted once each.
 */
export function stepsSentence(parts: readonly ConversationPart[], folder?: string): string {
  const tallies = new Map<Deed, Tally>();
  const tally = (deed: Deed) => {
    const known = tallies.get(deed);
    if (known) return known;
    const fresh: Tally = { calls: 0, paths: new Set() };
    tallies.set(deed, fresh);
    return fresh;
  };
  const made = new Set<string>();
  let thoughts = 0;
  for (const part of parts) {
    const category = classifyToolPart(part);
    if (category === "reasoning") thoughts++;
    if (category === "reasoning" || category === "note") continue;
    if (category !== "read" && category !== "edit" && category !== "list") {
      tally(category).calls++;
      continue;
    }
    const files: { path: string; what: Deed }[] | undefined =
      category === "list" ? (part.path ? [{ path: part.path, what: "list" }] : undefined) : filesOf(part);
    if (!files) {
      const t = tally(category === "list" ? "list" : deedOf(part)!);
      t.calls++;
      t.unknown = true;
      continue;
    }
    for (const what of new Set(files.map((file) => file.what))) tally(what).calls++;
    for (const { path: full, what } of files) {
      const path = shortPath(full, folder);
      // A file that was made here and then worked on is one file, not two.
      if (what === "change" && made.has(path)) continue;
      if (what === "add" || what === "write") made.add(path);
      tally(what).paths.add(path);
    }
  }
  const told = [...tallies].filter(([deed, t]) => t.unknown || t.paths.size > 0 || !(ofFiles(deed) || deed === "list"));
  if (told.length === 0) return thoughts > 1 ? `생각 ${thoughts}번` : "생각";

  const clauses: { object: string; deed: Deed; files: boolean }[] = [];
  const looks = told.filter(([deed, t]) => (deed === "read" || deed === "list") && !t.unknown);
  for (const [deed, t] of told) {
    if (looks.length === 2 && deed === looks[1][0]) continue; // said with the first
    if (looks.length === 2 && deed === looks[0][0]) {
      const [first, second] = looks.map(([d, one]) => objectOf(d, one, false));
      clauses.push({ object: `${first.slice(0, -1)}와 ${second}`, deed, files: false });
      continue;
    }
    const counted = ofFiles(deed) && !t.unknown;
    const object = objectOf(deed, t, told.length === 1);
    // "파일 2개를 확인하고 1개를 고쳤습니다": right after files, the number is of files too.
    clauses.push({ object: counted && clauses.at(-1)?.files ? object.replace("파일 ", "") : object, deed, files: counted });
  }
  return clauses.map(({ object, deed }, i) => `${object} ${ENDINGS[deed][i === clauses.length - 1 ? 1 : 0]}`).join(" ");
}

export interface CallWords {
  /** What the call works with: a file, a command, an address. Empty when that is not known. */
  target: string;
  /** The target is a file: without room, its folders go first. */
  file?: boolean;
  /** What is done with it. "중" or "실패" can follow. */
  verb: string;
}

/** Tools with a word of their own, and the inputs that say what they are about: ez-code's own, and those of agents for what their list shows. */
const OWN: Record<string, [verb: string, ...target: string[]]> = {
  ez_surface: ["카드 표시"],
  ez_surface_remove: ["카드 제거", "slot"],
  ez_tasks: ["작업 확인", "task", "query"],
  ez_task_update: ["작업 갱신", "task"],
  ez_task_propose: ["작업 제안", "title"],
  ez_notes: ["메모 확인", "query"],
  ez_note_write: ["메모 작성", "title"],
  skill: ["스킬 사용", "name", "skill"],
  skills: ["스킬 사용", "name", "skill"],
  wait_agent: ["서브에이전트 대기"],
  interrupt_agent: ["서브에이전트 중단"],
  agent_finished: ["서브에이전트 완료", "name"],
};

const FILE_VERB: Record<FileDeed, string> = { read: "확인", add: "추가", change: "수정", write: "작성", delete: "삭제" };

export const firstLine = (text: string) => text.trim().split("\n", 1)[0].trim();
export const lastLine = (text: string) => text.trim().split("\n").at(-1)!.trim();

/** The name of a tool as its server and itself: "github/create_issue". */
const toolName = (part: ConversationPart) => (part.name ?? "").replace(/^mcp__(.+?)__/, "$1/") || part.title || part.kind;

/** What a call does and with what, for a line of its own: "retry_test.go" "추가". `over`: it did, and a count of its files can say so. */
export function callWords(part: ConversationPart, folder?: string, over = true): CallWords {
  const named = (target: string, verb: string, bare: string, file?: boolean): CallWords => (target ? { target, verb, file } : { target: "", verb: bare });
  const category = classifyToolPart(part);
  switch (category) {
    case "reasoning":
      return { target: "", verb: "생각" };
    case "read":
    case "edit": {
      const files = filesOf(part);
      const verb = FILE_VERB[files?.[0].what ?? deedOf(part)!];
      if (files && files.length > 1) return { target: "", verb: over ? stepsSentence([part], folder) : `파일 ${files.length}개 ${verb}` };
      return named(shortPath(files?.[0].path ?? part.title, folder), verb, `파일 ${verb}`, true);
    }
    case "list": {
      const path = part.path ?? "";
      return named(path && path.replace(/\/+$/, "") === folder?.replace(/\/+$/, "") ? path.replace(/\/+$/, "").split("/").at(-1)! : shortPath(path, folder), "폴더 확인", "폴더 확인");
    }
    case "search":
      return named(inputText(part, "pattern", "query", "Query"), "검색", "검색");
    case "shell":
      return named(commandOf(part), "실행", "명령 실행");
    case "web": {
      const url = inputText(part, "url", "Url", "uri");
      return url ? { target: url, verb: "조회" } : named(inputText(part, "query"), "웹 검색", "웹 조회");
    }
    case "agent":
      return named(firstLine(inputText(part, "description", "name", "prompt") || part.detail || ""), "서브에이전트 실행", "서브에이전트 실행");
    case "plan":
      return { target: "", verb: "계획 갱신" };
    case "ask":
      return named(firstLine(inputText(part, "question", "title")), "질문", "질문");
    case "note":
      return NOTE_WORDS[part.kind](part, folder);
    case "browser":
      return { target: toolName(part), verb: "사용" };
    case "other": {
      const [verb, ...keys] = OWN[plainToolName(part.name)] ?? [];
      if (!verb) return { target: toolName(part), verb: "사용" };
      const task = part.input?.task;
      return named(keys.includes("task") && typeof task === "number" ? `#${task}` : firstLine(inputText(part, ...keys)), verb, verb);
    }
  }
}

const NOTE_WORDS: Record<string, (part: ConversationPart, folder?: string) => CallWords> = {
  error: (part) => ({ target: "", verb: part.name || "오류" }),
  retry: () => ({ target: "", verb: "모델 요청 다시 시도" }),
  compaction: () => ({ target: "", verb: "대화 압축" }),
  file: (part, folder) => ({ target: shortPath(part.name || part.path, folder), verb: "첨부", file: true }),
};
