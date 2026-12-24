import { existsSync, readFileSync } from "node:fs";
import type { AttentionItem, ProgressSummary, Project, Provider, Session, StateSnapshot } from "../src/lib/types";
import type { StatusSurface } from "../src/lib/scoped-surfaces";

// The world session-list.pw.ts shows and the events it replays: 200 sessions
// in eight Projects, 20 of them running, and what a Daemon sends while they
// work. Everything follows from the arguments, so two runs, and two releases,
// replay the same frames.
//
// Nothing here knows how a row is drawn. Text the user must be able to read
// after an event carries a mark, `<channel><revision>#<session>`: "r12#007" is
// the twelfth revision of session 7's row. The probe looks for marks and
// nothing else, so a new kind of event is measured by putting a mark (with a
// channel letter of its own) into a text it makes the page show.

/** One frame of the event stream. */
export interface ReplayFrame {
  /** Milliseconds after the replay starts. */
  at: number;
  /** The SSE event name. */
  kind: string;
  /** The frame's data as sent. */
  data: string;
  /** What the overview must show because of this frame; a later revision counts too. */
  mark?: string;
  /** Groups the latencies in the report; the event name without one. */
  label?: string;
  /** The requests that wait for an answer from this moment on (what GET /api/attention answers). */
  inbox?: AttentionItem[];
}

/** The Daemon names the generation `epoch`. */
export type Snapshot = Required<Omit<StateSnapshot, "generation">>;

export interface Scenario {
  snapshot: Snapshot;
  /** The requests that wait for an answer when the page opens. */
  inbox: AttentionItem[];
  frames: ReplayFrame[];
}

export const GENERATION = "list-bench";
export const SESSIONS = 200;
export const RUNNING = 20;
/** Of the running ones: ask for a permission the whole time, and do nothing else. */
const WAITING = 2;
const CHILDREN = 10;
const HEARTBEAT_MS = 12_000;

const PROJECTS = ["결제 서비스", "ez-code", "문서 포털", "데이터 파이프라인", "모바일 앱", "내부 도구", "검색 색인", "배포 자동화"];
const TITLES = [
  "결제 재시도 흐름 정리", "세션 목록 스크롤 위치 복원", "Refactor the queue drain loop", "릴리스 노트 초안 작성과 검토",
  "Flaky test 원인 조사", "GitHub 이슈 분류 규칙 추가", "Fix the reconnect backoff", "색인 재구성 시간 단축",
  "권한 요청 화면의 문구 수정과 키보드 조작 점검", "Add a dry-run flag to the deploy script",
];

/** mulberry32: small, seeded, and the same in every Node version. */
function seeded(seed: number) {
  let state = seed >>> 0;
  return () => {
    state = (state + 0x6d2b79f5) >>> 0;
    let t = state;
    t = Math.imul(t ^ (t >>> 15), t | 1);
    t ^= t + Math.imul(t ^ (t >>> 7), t | 61);
    return ((t ^ (t >>> 14)) >>> 0) / 4294967296;
  };
}

const number3 = (n: number) => String(n).padStart(3, "0");

/** The capability of a Daemon that says what each session is at. */
const PROGRESS = "session-progress-v1";
const PLAN_STEPS = 7;

/**
 * What the Daemon says of a session (internal/progress). At work it runs
 * another command in every revision, and its plan moves on every few.
 */
function summary(row: Session, revision: number, at: number, began: number): ProgressSummary {
  const session = row.native.slice(-3);
  const calls = revision + 1;
  const run = { started: began, signal: at, calls, files: calls >> 2 };
  if (row.status !== "running") return { ...run, state: "done", since: at, ended: at, outcome: "succeeded" };
  const done = Math.floor(revision / 4) % PLAN_STEPS;
  const plan = { done, total: PLAN_STEPS, current: TITLES[(done + Number(session)) % TITLES.length] };
  const target = `p${revision}#${session} go test ./internal/${"abc"[revision % 3]}/...`;
  if (row.attention.permissions) return { ...run, state: "reply", since: at, plan, ask: { kind: "permission", text: "go test ./internal/...", since: at } };
  return { ...run, state: "working", since: began, phase: "tool", tool: { name: "bash", kind: "shell", target, started: at }, plan };
}

/** The capabilities the Daemon of this checkout announces: what the page asks for depends on them. */
export function daemonFeatures(): string[] {
  const source = new URL("../../internal/ade/gateway.go", import.meta.url);
  const list = existsSync(source) ? /^var daemonFeatures = \[\]string\{([^}]*)\}/m.exec(readFileSync(source, "utf8")) : null;
  const names = [...(list?.[1] ?? "").matchAll(/"([^"]+)"/g)].map((m) => m[1]);
  if (!names.length) throw Error("No daemonFeatures list in internal/ade/gateway.go");
  return names;
}

function world(now: number, features: string[]): Snapshot {
  const projects: Project[] = PROJECTS.map((name, i) => {
    const directory = `/work/project-${i + 1}`;
    const workspaces = [{ id: `w${i + 1}`, directory, host: "local", branch: "main" }];
    // Two Projects also work in a worktree.
    if (i < 2) workspaces.push({ id: `w${i + 1}b`, directory: `${directory}-worktree`, host: "local", primary: false, branch: "feat/list" });
    return { id: `p${i + 1}`, name, directory, order: i, favorite: false, workspaces } as Project;
  });
  const providers = ["2.6.3", "2.4.3"].map((version, i) => ({
    id: `provider-${i + 1}`, name: `OpenCode ${version}`, version, protocol: "v2", lifecycle: "running", epoch: `provider-epoch-${i + 1}`,
    models: ["fixture/large", "fixture/small"], agents: ["build", "plan"], health: { process: true, api: true, stream: true }, capabilities: { reasons: {} },
  }) as Provider);
  const sessions = Array.from({ length: SESSIONS }, (_, i): Session => {
    const project = projects[i % projects.length];
    const provider = providers[i % 5 === 4 ? 1 : 0];
    const native = `ses_${number3(i)}`;
    // The last ones are sub-agents of sessions that are done.
    const parent = i >= SESSIONS - CHILDREN ? i - 5 * PROJECTS.length : -1;
    return {
      ...(parent >= 0 ? { parentNative: `ses_${number3(parent)}` } : {}),
      model: i % 3 ? "fixture/large" : "fixture/small",
      workspace: project.workspaces[i % 16 < 8 ? 0 : project.workspaces.length - 1].id,
      attention: { known: true, permissions: i < WAITING ? 1 : 0, questions: 0 },
      key: `${provider.id}~${native}`,
      project: project.id,
      native,
      provider: provider.id,
      title: `r0#${number3(i)} ${TITLES[i % TITLES.length]}`,
      agent: i % 7 === 6 ? "plan" : "build",
      status: i < RUNNING ? "running" : i % 11 === 0 ? "failed" : i % 13 === 0 ? "interrupted" : i % 2 ? "succeeded" : "idle",
      // The running ones changed last; the others go back about a month.
      updated: now - (i < RUNNING ? (i + 1) * 1000 : (i + 1) * 13 * 60_000),
    };
  });
  // A sub-agent runs with its parent's Provider, in its Workspace.
  for (const row of sessions) {
    const parent = row.parentNative && sessions.find((s) => s.native === row.parentNative);
    if (parent) Object.assign(row, { project: parent.project, workspace: parent.workspace, provider: parent.provider, key: `${parent.provider}~${row.native}` });
  }
  const progress = Object.fromEntries(
    features.includes(PROGRESS) ? sessions.filter((row) => row.status === "running").map((row) => [row.key, summary(row, 0, row.updated, row.updated - 60_000)]) : [],
  );
  return { epoch: GENERATION, revision: 1, cloneRoot: "/work", features, projects, providers, sessions, progress, now };
}

function permission(row: Session, revision: number): AttentionItem {
  const session = row.native.slice(-3);
  return {
    id: `per_${session}_${revision}`, kind: "permission", session: row.key, project: row.project, workspace: row.workspace, provider: row.provider,
    epoch: row.provider.replace("-", "-epoch-"), version: `v${revision}`, status: "pending", title: "bash",
    resources: [`a${revision}#${session} go test ./internal/...`], decisions: ["once", "always", "reject"], fields: [],
  };
}

/**
 * What a Daemon sends today (internal/ade/state.go, execution_state.go,
 * attention_state.go) while the running sessions work: every `every` ms the
 * whole row of each, because something about it changed, and an `execution`
 * notice for every step of its run. In every third round one ends and another
 * starts; in every sixth one asks for a permission and is answered four
 * seconds later, which takes a row with `known: false`, the row with the
 * count, and an `attention` notice each time. A Daemon that says what each
 * session is at sends that as well, on top of the same frames: another command
 * each time, which carries a mark of its own.
 *
 * A title does not change this often, it only carries the mark of the row.
 * `updated`, which orders the lists, moves with every third row: a Daemon
 * learns it from list reads some seconds apart, and an update that leaves the
 * order alone costs the page less than one that does not.
 */
export function scenario({ now, seconds, every, features, seed = 20261223 }: {
  now: number; seconds: number; every: number; features: string[]; seed?: number;
}): Scenario {
  const random = seeded(seed);
  const snapshot = world(now, features);
  const rows = snapshot.sessions.map((row) => ({ ...row }));
  const revisions = rows.map(() => 0);
  const began = rows.map((row) => row.updated - 60_000);
  const tells = features.includes(PROGRESS);
  let inbox = rows.slice(0, WAITING).map((row) => permission(row, 0));
  const opening = inbox;
  const frames: ReplayFrame[] = [];
  const slots = Array.from({ length: RUNNING }, (_, i) => i);
  let nextIdle = RUNNING;

  const send = (at: number, kind: string, data: unknown, more: Partial<ReplayFrame> = {}) =>
    frames.push({ at: Math.round(at * 10) / 10, kind, data: JSON.stringify(data), ...more });
  /** Sends the session's whole row. Without a label it changes nothing the user can read. */
  const update = (at: number, index: number, label: string | undefined, change: Partial<Session>) => {
    const title = label ? `r${++revisions[index]}#${number3(index)} ${TITLES[index % TITLES.length]}` : rows[index].title;
    rows[index] = { ...rows[index], ...change, title };
    send(at, "session", rows[index], label ? { label, mark: title.split(" ")[0] } : {});
    if (!tells || !label) return;
    if (label === "start") began[index] = now + Math.round(at);
    const told = summary(rows[index], revisions[index], now + Math.round(at), began[index]);
    send(at + 2, "progress", { key: rows[index].key, summary: told }, told.tool ? { label: "progress", mark: told.tool.target!.split(" ")[0] } : {});
  };
  const execution = (at: number, index: number) => send(at, "execution", { session: rows[index].key });

  const busyUntil = slots.map((slot) => (slot < WAITING ? Infinity : 0));
  const end = seconds * 1000;
  for (let round = 0; (round + 1) * every <= end; round++) {
    for (let slot = 0; slot < RUNNING; slot++) {
      const at = round * every + (slot * every) / RUNNING + random() * 30;
      if (busyUntil[slot] > at) continue;
      const index = slots[slot];
      if (round % 3 === 2 && slot === WAITING + ((((round - 2) / 3) * 2) % (RUNNING - WAITING))) {
        update(at, index, "finish", { status: "succeeded", updated: now + Math.round(at) });
        execution(at + 5, index);
        const fresh = slots[slot] = nextIdle++;
        update(at + 500, fresh, "start", { status: "running", updated: now + Math.round(at + 500) });
        execution(at + 505, fresh);
        continue;
      }
      if (round % 6 === 3 && slot === WAITING + 1 + (((round - 3) / 6) * 2) && at + 4100 < end) {
        update(at, index, undefined, { attention: { known: false, permissions: 0, questions: 0 } });
        update(at + 30, index, "request", { attention: { known: true, permissions: 1, questions: 0 } });
        const asked = permission(rows[index], round);
        inbox = [...inbox, asked];
        send(at + 31, "attention", { session: rows[index].key }, { inbox, label: "request card", mark: asked.resources[0].split(" ")[0] });
        update(at + 4000, index, undefined, { attention: { known: false, permissions: 1, questions: 0 } });
        update(at + 4030, index, "answer", { attention: { known: true, permissions: 0, questions: 0 } });
        inbox = inbox.filter((item) => item !== asked);
        send(at + 4031, "attention", { session: rows[index].key }, { inbox });
        busyUntil[slot] = at + 4500;
        continue;
      }
      update(at, index, "change", (round + slot) % 3 ? {} : { updated: now + Math.round(at) });
      execution(at + 5, index);
      execution(at + 400 + random() * 200, index);
    }
  }
  for (let at = HEARTBEAT_MS; at < end; at += HEARTBEAT_MS) send(at, "heartbeat", {});
  return { snapshot, inbox: opening, frames: inOrder(frames) };
}

/** Sorted by time; frames of the same moment keep the order they were given in. */
function inOrder(frames: ReplayFrame[]): ReplayFrame[] {
  return [...frames].sort((a, b) => a.at - b.at);
}

/**
 * Adds frames from a JSON file to the replay: an array of `ReplayFrame`, whose
 * `data` may also be a value (it is sent as JSON). This is how the same
 * scenario takes an event the Daemon does not send yet, for example
 *
 *   {"at": 1200, "kind": "tasks", "mark": "t1#007", "label": "task",
 *    "data": {"session": "provider-1~ses_007", "title": "t1#007 Write the notes"}}
 */
export function withFramesFrom(file: string, base: Scenario): Scenario {
  const added = (JSON.parse(readFileSync(file, "utf8")) as (Omit<ReplayFrame, "data"> & { data: unknown })[]).map((frame) => {
    if (typeof frame.at !== "number" || !frame.kind) throw Error(`${file}: every frame needs "at" and "kind"`);
    return { ...frame, data: typeof frame.data === "string" ? frame.data : JSON.stringify(frame.data ?? null) };
  });
  return { ...base, frames: inOrder([...base.frames, ...added]) };
}

/** What the Daemon would answer `elapsed` milliseconds into the replay. */
export function serverAt(world: Scenario, elapsed: number): { snapshot: Snapshot; inbox: AttentionItem[]; status: StatusSurface } {
  const rows = new Map(world.snapshot.sessions.map((row) => [row.key, row]));
  const progress = { ...world.snapshot.progress };
  let inbox = world.inbox;
  let revision = world.snapshot.revision;
  for (const frame of world.frames) {
    if (frame.at > elapsed) break;
    revision++;
    if (frame.inbox) inbox = frame.inbox;
    if (frame.kind === "progress") {
      const { key, summary } = JSON.parse(frame.data) as { key: string; summary: ProgressSummary };
      progress[key] = summary;
    }
    if (frame.kind !== "session") continue;
    const row = JSON.parse(frame.data) as Session;
    rows.set(row.key, row);
  }
  const sessions = [...rows.values()];
  const now = world.snapshot.now + Math.max(0, elapsed);
  return { snapshot: { ...world.snapshot, revision, sessions, progress, now }, inbox, status: statusSurface(world.snapshot.projects, sessions, revision) };
}

/** The Daemon's status surface (internal/ade/status_surface.go), without marks: a title in it is no session row. */
function statusSurface(projects: Project[], sessions: Session[], revision: number): StatusSurface & Record<string, unknown> {
  const waiting = sessions
    .filter((row) => row.attention.permissions + row.attention.questions > 0 || !row.attention.known)
    .sort((a, b) => b.attention.permissions - a.attention.permissions || b.updated - a.updated || a.key.localeCompare(b.key))
    .slice(0, 12);
  const names = new Map(projects.map((project) => [project.id, project.name]));
  const permissions = sessions.reduce((sum, row) => sum + row.attention.permissions, 0);
  const unknown = sessions.filter((row) => !row.attention.known).length;
  const counts = { "권한 요청": permissions, "질문": 0, "입력 대기": 0, "요청 확인 중": unknown };
  const blocks = [
    ...Object.entries(counts).map(([label, n]) => ({ kind: "metric", label, text: String(n) })),
    ...waiting.map((row) => ({
      kind: "status", label: row.title.replace(/^\S+ /, ""),
      text: [names.get(row.project), row.attention.permissions ? `권한 ${row.attention.permissions}` : "요청 확인 중"].join(" · "),
    })),
  ];
  return {
    document: {
      kind: "panel", layout: "column", title: "전체 상태", blocks,
      fallback: `권한 요청 ${permissions}, 질문 0, 입력 대기 0, 요청 확인 중 ${unknown}`,
    },
    targets: Object.fromEntries(waiting.map((row, i) => [`block_${i + Object.keys(counts).length}`, row.key])),
    revision,
    projects: Object.fromEntries(projects.map((project) => [project.id, { surfaces: 0, pending: 0 }])),
  };
}
