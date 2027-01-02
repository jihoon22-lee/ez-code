// The world screen-metrics.pw.ts looks at: six Projects and sixteen sessions,
// one of which asks for a permission and one of which asks a question. It is
// made up, and it stays as it is: the numbers of two releases can only be
// compared while they look at the same work.
import type { ContextUsage } from "../src/lib/context-usage";
import type { TelemetrySettings } from "../src/lib/diagnostics";
import type { PromptSnippet } from "../src/lib/snippets";
import type { AttentionItem, Message, Project, ProgressSummary, Provider, Session, StateSnapshot } from "../src/lib/types";
import type { GitHooks, ProjectWork, TaskRow } from "../src/lib/wire.gen";
import { usageReply } from "./usage-fixture";

export interface ScreenWorld {
  snapshot: Required<Omit<StateSnapshot, "generation">>;
  inbox: AttentionItem[];
  work: ProjectWork[];
  /** The session the screens open: it asks for a permission, and has a conversation. */
  focus: string;
  messages: Message[];
  /** The sessions whose tabs are open. */
  tabs: string[];
}

const MINUTE = 60_000;
const HOUR = 60 * MINUTE;
const DAY = 24 * HOUR;
const EPOCH = "screen-provider";

const PROJECTS: [id: string, name: string, branches: string[]][] = [
  ["pay", "결제 서비스", ["main", "feat/retry-policy", "fix/webhook-timeout"]],
  ["ez", "ez-code", ["main"]],
  ["docs", "문서 포털", ["main"]],
  ["auth", "사내 인증", ["main", "feat/passkey"]],
  ["data", "데이터 파이프라인", ["main"]],
  ["app", "모바일 앱", ["develop"]],
];

const COMMAND = "go test ./internal/payment/...";
const RETRY_DIFF =
  "@@ -18,7 +18,11 @@ func (r *Retrier) next(attempt int) time.Duration {\n-\treturn 5 * time.Second\n+\tif attempt >= len(r.steps) {\n+\t\treturn r.steps[len(r.steps)-1]\n+\t}\n+\treturn r.steps[attempt]\n }\n";
const ANSWER =
  "재시도 간격은 `internal/payment/retry.go` 한 곳에서 정하고 있습니다. 간격을 설정에서 읽도록 바꾸고, 횟수가 넘으면 마지막 값을 쓰게 했습니다.\n\n- 2초, 8초, 30초 순서로 늘어납니다\n- 설정이 비어 있으면 지금과 같은 5초를 씁니다\n\n이제 시험을 추가하겠습니다.";

function provider(id: string, name: string, protocol: string, version: string, models: string[], agents: string[], more: Partial<Provider> = {}): Provider {
  return {
    id, name, protocol, version, management: "managed", executable: `/work/bin/${id}`, profile: "", nativeConfig: "", allowEnv: [],
    startupPolicy: "auto", pluginPolicy: "", inheritPath: true, todoTool: true, demoProfile: false, defaultModel: models[0], models, agents,
    variants: { [models[0]]: ["low", "medium", "high"] }, modelSpeeds: null, health: { process: true, api: true, stream: true },
    capabilities: {
      nativeInputs: true, jobs: true, jobCancellation: true, nativeFirstToken: false, modelSpeed: false, manageSessions: true,
      verifiedDistribution: true, todoTool: true, steering: true, automations: true, sessionAssets: true, reasons: {},
    },
    pid: 100, epoch: EPOCH, lifecycle: "running", ...more,
  };
}

export function screenWorld(now: number, features: string[]): ScreenWorld {
  const projects = PROJECTS.map(([id, name, branches], order): Project => ({
    id, name, order, favorite: order === 0, configTrusted: id !== "app", directory: `/work/${id}`,
    workspaces: branches.map((branch, i) => ({ id: `${id}-w${i}`, host: "local", branch, directory: i ? `/work/${id}-${branch.split("/")[1]}` : `/work/${id}` })),
  }));
  const external = provider("ext", "사내 OpenCode", "v2", "2.4.3", ["anthropic/claude-sonnet-4-5"], ["build", "plan"], { management: "external", todoTool: false });
  external.capabilities = { ...external.capabilities, todoTool: false, verifiedDistribution: false };
  const providers = [
    provider("oc", "OpenCode", "v2", "2.6.7", ["anthropic/claude-sonnet-4-5", "openai/gpt-5"], ["build", "plan"]),
    external,
    provider("cc", "Claude Code", "claude-code", "2.1.357", ["claude-sonnet-5-6", "claude-opus-5-6"], ["default", "plan"]),
    provider("cx", "Codex", "codex-app-server", "0.180.0", ["gpt-5-codex"], ["default"]),
  ];

  const sessions: Session[] = [];
  const session = (project: string, workspace: number, from: string, title: string, status: string, ago: number, waits: Partial<Session["attention"]> = {}) => {
    const native = `ses_${String(sessions.length + 1).padStart(3, "0")}`;
    const { models, agents } = providers.find((p) => p.id === from)!;
    sessions.push({
      key: `${from}~${native}`, native, title, project, workspace: `${project}-w${workspace}`, provider: from, model: models[0], agent: agents[0],
      updated: now - ago, status, attention: { known: true, permissions: 0, questions: 0, ...waits },
    });
  };
  session("pay", 1, "oc", "결제 재시도 간격을 지수 백오프로 바꾸기", "running", 20_000, { permissions: 1 });
  session("pay", 2, "ext", "웹훅 타임아웃 원인 찾기", "running", 40_000);
  session("pay", 0, "cc", "환불 API 응답 형식 정리", "succeeded", 9 * MINUTE);
  session("pay", 0, "oc", "부분 취소 금액 계산 오류", "failed", 48 * MINUTE);
  session("pay", 0, "oc", "결제 수단별 수수료 표 만들기", "idle", 5 * HOUR);
  session("pay", 0, "cx", "카드사 점검 시간 안내 문구", "idle", 26 * HOUR);
  session("ez", 0, "oc", "사이드바 스크롤 위치 복원", "running", 65_000);
  session("ez", 0, "cc", "릴리스 노트 초안 다듬기", "running", 90_000, { questions: 1 });
  session("ez", 0, "oc", "터미널 이력 이어받기 시험 추가", "succeeded", 31 * MINUTE);
  session("ez", 0, "oc", "Playwright 시험이 가끔 실패하는 원인", "idle", 3 * HOUR);
  session("docs", 0, "cc", "검색 색인 재구성 시간 줄이기", "idle", 7 * HOUR);
  session("docs", 0, "oc", "API 문서 목차 정리", "idle", 2 * DAY);
  session("auth", 1, "ext", "패스키 등록 화면 흐름 검토", "running", 130_000);
  session("auth", 0, "ext", "토큰 만료 처리 회귀 시험", "succeeded", 2 * HOUR);
  session("auth", 0, "oc", "로그인 실패 횟수 제한", "idle", 3 * DAY);
  session("data", 0, "cx", "일별 집계 작업 재시도 추가", "idle", 28 * HOUR);
  const [retry, webhook, refund, partial, , , scroll, notes, , , , , passkey] = sessions;

  const at = (state: ProgressSummary["state"], more: Partial<ProgressSummary>): ProgressSummary =>
    ({ state, since: now - 3 * MINUTE, started: now - 6 * MINUTE, signal: now - 5000, calls: 14, files: 3, ...more });
  const progress: Record<string, ProgressSummary> = {
    [retry.key]: at("reply", { ask: { kind: "permission", text: COMMAND, since: now - 2 * MINUTE }, plan: { done: 3, total: 5, current: "재시도 시험 작성" } }),
    [webhook.key]: at("working", {
      phase: "tool", tool: { name: "bash", kind: "shell", target: "go test ./internal/webhook/... -run Timeout", started: now - 40_000 },
      plan: { done: 1, total: 4, current: "재현 시험 만들기" },
    }),
    [scroll.key]: at("working", { phase: "tool", tool: { name: "edit", kind: "edit", target: "web/src/components/LeftSidebar.tsx", started: now - 8000 } }),
    [notes.key]: at("reply", { ask: { kind: "question", text: "이번 노트에 성능 수치를 넣을까요?", since: now - 80_000 } }),
    [passkey.key]: at("working", { phase: "thinking" }),
    [refund.key]: at("done", { ended: now - 9 * MINUTE, outcome: "succeeded" }),
    [partial.key]: at("failed", { ended: now - 48 * MINUTE, outcome: "failed" }),
  };

  const waiting = { version: "v1", epoch: EPOCH, status: "pending" as const, since: now - 2 * MINUTE };
  const inbox: AttentionItem[] = [
    {
      ...waiting, id: "per_1", native: "per_1", kind: "permission", session: retry.key, project: "pay", workspace: retry.workspace, provider: "oc", title: "bash",
      resources: [COMMAND], saveResources: ["go test *"], decisions: ["once", "always", "reject"], fields: [], call: "c5", message: "a2",
    },
    {
      ...waiting, id: "q_1", native: "q_1", kind: "form", question: true, session: notes.key, project: "ez", workspace: notes.workspace, provider: "cc", title: "질문",
      resources: [], decisions: ["answer", "reject"],
      fields: [{ key: "q0", title: "성능 수치", description: "이번 노트에 성능 수치를 넣을까요?", type: "string", custom: true, options: [{ label: "넣기", value: "넣기" }, { label: "빼기", value: "빼기" }] }],
    },
  ];

  const messages: Message[] = [
    { id: "u1", role: "user", created: now - 7 * MINUTE, text: "결제 재시도가 5초 고정인데, 카드사 장애 때 요청이 몰려. 2초, 8초, 30초로 늘어나게 바꾸고 시험도 추가해줘." },
    {
      id: "a1", role: "assistant", created: now - 6.9 * MINUTE, completed: now - 4 * MINUTE, model: "anthropic/claude-sonnet-4-5", finish: "stop", text: ANSWER,
      usage: { input: 18200, output: 1430, cacheRead: 12100, total: 31730, cost: 0.09 }, timing: { ttftMs: 1200, durationMs: 172000, tokPerSec: 58, source: "live" },
      parts: [
        { id: "r1", kind: "reasoning", status: "completed", detail: "재시도 간격이 어디에서 정해지는지 먼저 확인한다.", durationMs: 4200 },
        { id: "t1", kind: "tool", call: "c1", name: "grep", status: "completed", input: { pattern: "5 \\* time.Second" }, output: "internal/payment/retry.go:19", durationMs: 90 },
        { id: "t2", kind: "tool", call: "c2", name: "read", status: "completed", path: "internal/payment/retry.go", durationMs: 40 },
        { id: "t3", kind: "tool", call: "c3", name: "edit", status: "completed", path: "internal/payment/retry.go", files: [{ path: "internal/payment/retry.go", what: "change", added: 4, deleted: 1 }], diff: RETRY_DIFF, durationMs: 120 },
        { id: "x1", kind: "text", detail: ANSWER },
      ],
    },
    { id: "u2", role: "user", created: now - 3.5 * MINUTE, text: "좋아. 시험까지 돌려줘." },
    {
      id: "a2", role: "assistant", created: now - 3.4 * MINUTE, model: "anthropic/claude-sonnet-4-5", text: "시험을 추가했고, 이제 실행해 보겠습니다.",
      parts: [
        { id: "t4", kind: "tool", call: "c4", name: "write", status: "completed", path: "internal/payment/retry_test.go", files: [{ path: "internal/payment/retry_test.go", what: "add", added: 3, deleted: 0 }], diff: "--- /dev/null\n+++ internal/payment/retry_test.go\n@@ -0,0 +1,3 @@\n+package payment\n+\n+func TestRetrySteps(t *testing.T) {}\n", durationMs: 80 },
        { id: "x2", kind: "text", detail: "시험을 추가했고, 이제 실행해 보겠습니다." },
        { id: "t5", kind: "tool", call: "c5", name: "bash", status: "running", input: { command: COMMAND } },
      ],
    },
  ];

  return {
    snapshot: { epoch: "screen", revision: 1, cloneRoot: "/work", features, projects, providers, sessions, progress, now },
    inbox, messages, work: work(now, sessions), focus: retry.key, tabs: [retry.key, webhook.key, scroll.key],
  };
}

function work(now: number, sessions: Session[]): ProjectWork[] {
  let count = 0;
  const task = (title: string, status: TaskRow["status"], more: Partial<TaskRow> = {}): TaskRow => {
    count++;
    return { id: `tsk_${String(count).padStart(16, "0")}`, number: count, title, status, priority: 0, author: "user", links: [], revision: 1, created: now - 5 * DAY, updated: now - count * HOUR, ...more };
  };
  const assigned = (i: number) => [{ kind: "session" as const, target: sessions[i].key, label: sessions[i].title, role: "assigned" as const }];
  const due = (days: number) => new Date(now + days * DAY).toISOString().slice(0, 10);
  return [
    { project: "pay", closed: 12, notes: [], tasks: [
      task("결제 재시도 간격 개선", "doing", { priority: 1, due: due(1), total: 4, met: 2, links: assigned(0) }),
      task("웹훅 타임아웃 해결", "doing", { due: due(0), total: 3, met: 0, links: assigned(1) }),
      task("환불 API 응답 형식 정리", "review", { total: 2, met: 2, links: assigned(2) }),
      task("수수료 표 관리 화면", "todo", { due: due(6) }),
    ] },
    { project: "ez", closed: 30, notes: [], tasks: [task("사이드바 스크롤 위치 복원", "doing", { links: assigned(6) }), task("디자인 정리", "todo")] },
    ...["docs", "auth", "data", "app"].map((project) => ({ project, closed: 0, notes: [], tasks: [] })),
  ];
}

/** What the Daemon answers a read of this world with; undefined for one it does not know. */
export function screenReply(world: ScreenWorld, url: URL): unknown {
  const path = decodeURIComponent(url.pathname);
  const { snapshot, inbox, focus } = world;
  const about = (tail: string) => path === `/api/sessions/${focus}/${tail}`;
  if (path === "/api/state") return snapshot;
  if (path === "/api/attention") return { items: inbox, revision: snapshot.revision };
  if (path === "/api/work") {
    const project = url.searchParams.get("project");
    return { projects: project ? world.work.filter((p) => p.project === project) : world.work };
  }
  if (path === "/api/shared") return { stores: {}, drafts: [], pins: [{ session: focus, pinned: true, revision: 1 }] };
  if (path === "/api/schedules") return { schedules: [] };
  if (path === "/api/system/updates/state") return { mode: "open" };
  if (path === "/api/ui-guide") return { enabled: true, sessions: {} };
  if (path === "/api/presets") return [];
  if (path === "/api/snippets") return [] satisfies PromptSnippet[];
  if (path === "/api/pulls") return [];
  if (path === "/api/github/hosts") return { hosts: [] };
  if (path === "/api/integrations/bench/status") return { state: "disabled", enabled: false, port: 0 };
  if (path === "/api/boundary/saved") return { providers: [], grants: [] };
  if (path === "/api/usage/summary" || path === "/api/usage/sessions") return usageReply(world, url);
  if (path === "/api/telemetry") return { enabled: false, experimental: true, endpoint: "", headers: [], since: 0 } satisfies TelemetrySettings;
  if (path === "/api/usage/budget/status") return { scope: url.searchParams.get("scope") || "global", state: "ok", autoPaused: false };
  if (path === "/api/surfaces/status") return { document: { kind: "panel", layout: "column", title: "전체 상태", blocks: [], fallback: "" }, targets: {}, revision: 1, projects: {} };
  if (about("messages")) return { epoch: EPOCH, revision: 1, messages: world.messages };
  if (about("progress")) return {
    summary: snapshot.progress[focus], agents: [], calls: [], jobs: [],
    plan: [
      { text: "재시도 위치 확인", status: "completed" }, { text: "간격을 설정으로 옮기기", status: "completed" }, { text: "기본값 유지", status: "completed" },
      { text: "재시도 시험 작성", status: "in_progress" }, { text: "문서 고치기", status: "pending" },
    ],
  };
  if (about("queue")) return { items: [], revision: 1 };
  if (about("context-usage")) return {
    session: focus, provider: "oc", compacted: false, compactionCount: 0, estimatedTotal: 30_900,
    window: { measured: 31_730, limit: 200_000, compactionTrigger: 180_000, reserve: 20_000, model: { id: "claude-sonnet-4-5", providerID: "anthropic" } },
    cache: { last: { input: 1_900, cacheRead: 29_400, cacheWrite: 430 }, session: { input: 41_000, cacheRead: 612_000, cacheWrite: 38_000 }, misses: 1 },
    buckets: [{ id: "chat", tokens: 17_200, count: 24 }, { id: "files", tokens: 8_600, count: 5 }, { id: "baseline", tokens: 4_100, count: 1 }, { id: "agents_local", tokens: 1_000, count: 1 }],
  } satisfies ContextUsage;
  if (about("boundary")) return { transfers: [], settled: {} };
  if (about("boundary/grants")) return { session: focus, limit: 20, grants: [] };
  if (about("checkpoints")) return { items: [], checkpoints: [] };
  if (about("surfaces")) return { items: [], surfaces: [] };
  if (about("insights/plan")) return { items: [] };
  if (/^\/api\/projects\/[^/]+\/surfaces$/.test(path)) return { surfaces: [] };
  if (path.endsWith("/native-choices")) return { command: [], skill: [], agent: [] };
  if (path.endsWith("/commands")) return { version: "1", commands: [{ id: "c", name: "시험", kind: "check", command: "make test" }] };
  if (path.endsWith("/github/connection")) return { remote: "origin", host: "github.com", repository: "acme/pay", status: "ready" };
  if (path.endsWith("/git/hooks")) return { enabled: false, commit: [], push: [] } satisfies GitHooks;
  if (path.endsWith("/git/branches")) return { current: "feat/retry-policy", branches: [{ name: "main" }, { name: "feat/retry-policy", current: true }] };
  if (path.endsWith("/git")) return {
    available: true, branch: "feat/retry-policy", ahead: 1, behind: 0, commits: [],
    changes: [
      { path: "internal/payment/retry.go", index: " ", worktree: "M", status: "modified" },
      { path: "internal/payment/retry_test.go", index: "?", worktree: "?", status: "untracked" },
    ],
  };
  if (path.endsWith("/flow")) return {
    git: true, repository: "acme/pay", login: true, branch: "feat/retry-policy", default: "main", baseBranch: "main", head: "a1",
    changed: { files: 2, added: 9, removed: 1 }, open: {}, checks: [{ id: "c", name: "시험" }],
  };
  if (path.endsWith("/pull")) return {
    repository: { name: "acme/pay", default: "main", writes: true, methods: ["squash"], deletes: false, read: 1 },
    pulls: [{ repository: "acme/pay", branch: "feat/retry-policy", read: 1 }],
  };
  return undefined;
}
