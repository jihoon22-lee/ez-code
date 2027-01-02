// Code generated from the Go structs of the Daemon. DO NOT EDIT.
// Update: go test -tags sqlite_fts5 ./internal/ade -run TestWebTypes -update-web-types

export interface Workspace {
  host: string;
  id: string;
  directory: string;
  branch?: string;
  previousProject?: string;
}

export interface Project {
  id: string;
  name: string;
  directory: string;
  repository?: string;
  defaultProvider?: string;
  defaultModel?: string;
  defaultAgent?: string;
  workspaces: Workspace[];
  order: number;
  favorite: boolean;
  /**
   * ConfigTrusted says that the user accepted the repository's own
   * OpenCode config (see configTrust). Absent from a Daemon without
   * "project-trust-v1".
   */
  configTrusted?: boolean;
  /**
   * GitHubLogin says that ez-code may ask GitHub about this repository with
   * the account the host's gh is signed in with, also when nobody looks.
   */
  githubLogin?: boolean;
  githubLoginHost?: string;
  /**
   * ConfigTrustCarried says that the trust came over from before this
   * release asked about each Provider (see applyProjectConfigCarry). It
   * covers only the Providers marked configTrustCarrier.
   */
  configTrustCarried?: boolean;
  /**
   * ConfigTrustClaude says that the user accepted what Claude Code takes
   * from the repository (hooks, MCP servers). ConfigTrusted does not say so.
   */
  configTrustClaude?: boolean;
  /**
   * Auto says that the Daemon allows what the agents ask here without showing
   * it to the user (project_auto.go). Absent from a Daemon without
   * "project-auto-v1".
   */
  auto?: boolean;
  /**
   * GitHooks says that a commit and a push from ez-code run the Git hooks of
   * the repository (hook_runs.go). Absent from a Daemon without
   * "git-hooks-v1".
   */
  gitHooks?: boolean;
}

export interface ProviderHealth {
  process: boolean;
  api: boolean;
  /** The Daemon's subscription to the Provider's event stream is live. */
  stream: boolean;
}

/**
 * providerCapabilities is what a Provider can do. Reasons says why a feature is
 * off, under the feature's key; for the to-do tool also why it is on when the
 * stored choice is off.
 */
export interface ProviderCapabilities {
  nativeInputs: boolean;
  jobs: boolean;
  jobCancellation: boolean;
  nativeFirstToken: boolean;
  modelSpeed: boolean;
  manageSessions: boolean;
  verifiedDistribution: boolean;
  readOnlyGitReview?: boolean;
  /** Native conversation compaction on request (`POST …/compact`). */
  compaction?: boolean;
  /** Moving a run's blocking tool to the background (`POST …/background`). */
  backgroundTools?: boolean;
  /**
   * A session's context window usage (`GET …/context-usage`); true once
   * Native served it or its OpenAPI schema declared it.
   */
  contextUsage?: boolean;
  /**
   * Native automations (`GET/POST/PATCH …/automation`), session media assets
   * (`GET …/asset`), and audio generation (`POST …/generate/{speech,transcription}`).
   */
  automations?: boolean;
  sessionAssets?: boolean;
  audioGeneration?: boolean;
  /**
   * A prompt can be sent into a running turn. The web reads a missing value
   * of this and the next five as true.
   */
  steering?: boolean;
  /** False where the agent offers no such choice or request. */
  modelSelection?: boolean;
  modeSelection?: boolean;
  thinkingSelection?: boolean;
  sessionFork?: boolean;
  sessionDelete?: boolean;
  /**
   * The agents have a tool to keep a to-do list with: without one, a session
   * never says how far it is.
   */
  todoTool: boolean;
  /**
   * OpenCode's own config files turned it on, where the app's switch has no
   * say.
   */
  todoToolFixed?: boolean;
  /**
   * Whether the Project boundary rules hold: "applied", "unverified" or
   * "open" (a saved grant opens another Project). Set by the Daemon, not by
   * nativeCapabilities.
   */
  projectScope?: "applied" | "unverified" | "open";
  reasons: Record<string, string>;
}

/**
 * providerDistribution is what the Daemon settled about a Provider's binary.
 * Absent from Daemons before v0.9.0.
 */
export interface ProviderDistribution {
  /** The executable is the official file of its (pinned) version. */
  verified: boolean;
  /** The reported version is one ez-code pins. */
  pinned: boolean;
  /** The pinned versions, oldest first. */
  pins: string[];
  /** The stored choice: a pinned version to treat the binary as, or "". */
  treatAs: string;
  /**
   * The pinned version whose verified features are on for the running
   * process, or "".
   */
  applied: string;
  /**
   * The pin compared with. This and the next two are present once a binary
   * that is not a pinned file was compared at start.
   */
  compared?: string;
  missing?: string[];
  problem?: string;
}

/** FeatureStatus is the evaluated status of one feature for a running Provider. */
export interface ProviderFeatureStatus {
  id: string;
  label: string;
  category: string;
  state: string;
  source: string;
  sinceVersion?: string;
  required?: boolean;
  reason?: string;
  missing?: string[];
}

/** Report is the complete evaluated compatibility report for one Provider instance. */
export interface ProviderCompatibility {
  protocol: string;
  version: string;
  parsedVersion?: string;
  major?: number;
  tier: string;
  continuous: boolean;
  inSupportedRange: boolean;
  aboveLatestVerified?: boolean;
  belowMinSupported?: boolean;
  aboveMaxMajor?: boolean;
  anchor: boolean;
  officialHash?: boolean;
  minSupported?: string;
  latestVerified?: string;
  maxMajorExclusive?: number;
  anchors?: string[];
  coreOk: boolean;
  partial: boolean;
  securityTrusted: boolean;
  /** "official_hash" | "user_trust" | "" */
  securityTrustMode?: string;
  trustRevoked?: boolean;
  trustRevokedReason?: string;
  schemaProblem?: string;
  enabledCount: number;
  totalCount: number;
  limitedCount: number;
  features: ProviderFeatureStatus[];
}

/**
 * Media blocks require an advertised capability. Text files can always be
 * represented by the text field, including on Pi RPC which takes only
 * text and images. Do not let a successful prompt hide a missing file.
 */
export interface AgentFileSupport {
  image: boolean;
  audio: boolean;
}

export interface ModelSpeed {
  base: string;
  id: string;
  faster: boolean;
}

/** providerView is one Provider as the screens see it. */
export interface Provider {
  storageScope?: string;
  id: string;
  name: string;
  version: string;
  protocol: string;
  management: string;
  executable: string;
  profile: string;
  nativeConfig: string;
  env?: Record<string, string> | null;
  sessionPath?: string;
  allowEnv: string[] | null;
  /** The user's arguments for the executable of an "acp" registration. */
  args?: string[];
  startupPolicy: string;
  pluginPolicy: string;
  boundaryPlugin?: boolean;
  /** What the Daemon applies, its default included. */
  inheritPath: boolean;
  /**
   * What the Daemon applies, its default included. The web reads a missing
   * value as on.
   */
  enableProjectConfig?: boolean;
  /**
   * The stored choice to turn OpenCode's to-do tool on. Whether the running
   * process has one is in the capabilities.
   */
  todoTool: boolean;
  /**
   * The stored choice to trust security boundaries (read-only Git review and
   * Project scope verification) on an unpinned OpenCode V2 binary.
   */
  trustSecurityBoundaries?: boolean;
  /**
   * The Provider read the config of Projects whose trust came over from
   * before the question ("project-trust-carry-v1").
   */
  configTrustCarrier?: boolean;
  /** No config file of the user's: an isolated demo Provider. */
  demoProfile: boolean;
  defaultModel: string;
  models: string[];
  agents: string[];
  /** Agents by the names their CLI gives them, where those are not the IDs. */
  agentTexts?: Record<string, {
    name: string;
    description?: string;
  }>;
  /**
   * AskingAgents are those of them in which the user is asked as before
   * although their Project goes on without asking (project_auto.go).
   */
  askingAgents?: string[];
  variants: Record<string, string[]> | null;
  agentFiles?: Record<string, AgentFileSupport> | null;
  modelSpeeds: Record<string, ModelSpeed> | null;
  health: ProviderHealth;
  capabilities: ProviderCapabilities;
  distribution?: ProviderDistribution;
  compatibility?: ProviderCompatibility;
  pid: number;
  epoch: string;
  /** Only for a Provider with a profile directory. */
  configDirectory?: string;
  configRegistry?: string;
  nativeConfigFile?: string;
  catalogState?: string;
  lifecycle?: "running" | "starting" | "restarting" | "stopping" | "stopped" | "failed";
  error?: string;
  lastSeen?: number;
  /**
   * Automatic restarts in the Daemon's current window, and when the next one
   * starts (unix ms) while it waits. Absent from Daemons before v0.8.0.
   */
  restarts?: number;
  nextRestartAt?: number;
  /**
   * The last start failed because the CLI is not signed in, which only the
   * user can change, in a terminal.
   */
  signInRequired?: boolean;
}

export interface SessionAttention {
  permissions: number;
  questions: number;
  known: boolean;
}

/** SessionRetry is the Native's next attempt at a failed model request. */
export interface SessionRetry {
  /** Attempt is the attempt about to run (2 for the first retry). */
  attempt: number;
  /** At is when it runs, in ms since the epoch. */
  at: number;
  /** HTTP status of the failure, e.g. 429. */
  status?: number;
  /** Native error type, e.g. "provider.rate-limit". */
  kind?: string;
  message?: string;
}

/**
 * SessionCompaction is the latest conversation compaction the stream showed,
 * kept until the next run starts.
 */
export interface SessionCompaction {
  state: "running" | "ended" | "failed";
  /** "manual" or "auto", or what Native says. */
  reason?: string;
  started?: number;
  ended?: number;
  message?: string;
}

export interface Session {
  storageScope?: string;
  readOnlyReview?: boolean;
  archived?: boolean;
  variant?: string;
  /** Native ID of the parent session when this is a sub-agent session. */
  parentNative?: string;
  model?: string;
  workspace: string;
  attention: SessionAttention;
  key: string;
  project: string;
  native: string;
  provider: string;
  title: string;
  agent: string;
  status: string;
  updated: number;
  /**
   * Cut says why an idle session reads "interrupted" when nobody stopped
   * it: its last run ended with the Provider process it ran in (a Daemon
   * or Provider restart), so its answer may stop in the middle. Absent from
   * Daemons before v0.9.0.
   */
  cut?: boolean;
  /**
   * Shown by the Native stream, in memory only (see native_features.go).
   * Absent unless the Native waits to retry a failed model request.
   */
  retry?: SessionRetry;
  /** Absent until a compaction was seen, and again once the next run starts. */
  compaction?: SessionCompaction;
}

export interface ToolLocation {
  path: string;
  line?: number;
}

/**
 * conversationPart is one stretch of a message: text, a tool call, a file. The
 * message's Text stays canonical for receipts and old clients, including
 * messages with mixed parts.
 */
export interface ConversationPart {
  id: string;
  kind: string;
  call?: string;
  name?: string;
  title?: string;
  intent?: string;
  status?: string;
  detail?: string;
  path?: string;
  locations?: ToolLocation[];
  input?: Record<string, unknown>;
  output?: string;
  error?: string;
  diff?: string;
  durationMs?: number;
  /** Files are the ones a finished call changed, when its Provider says which. */
  files?: {
    path: string;
    what: "add" | "change" | "delete";
    /** How many lines came and went. Both are nil when the Provider did not say. */
    added?: number;
    deleted?: number;
  }[];
  /** Exit is the code a command ended with, when its Provider says so. */
  exit?: number;
  /** Auto is why the user was not asked about it (attention_auto.go). */
  auto?: "access" | "auto" | "turn";
  /**
   * Where a text part ends in the message's text, as an offset in the
   * browser's UTF-16 string.
   */
  end?: number;
}

export interface MessageUsage {
  input?: number;
  output?: number;
  reasoning?: number;
  cacheRead?: number;
  cacheWrite?: number;
  total?: number;
  cost?: number;
}

/**
 * messageTiming carries per-assistant-message latency and throughput metrics
 * returned on GET /api/sessions/{key}/messages.
 */
export interface MessageTiming {
  completed?: number;
  firstTokenAt?: number;
  firstTextAt?: number;
  durationMs?: number;
  ttftMs?: number;
  ttfaMs?: number;
  toolMs?: number;
  modelMs?: number;
  genMs?: number;
  tokPerSec?: number;
  source?: "live" | "estimated";
}

export interface Message {
  created?: number;
  completed?: number;
  id: string;
  role: "user" | "assistant" | "event";
  text: string;
  truncated?: boolean;
  unverified?: boolean;
  model?: string;
  finish?: string;
  usage?: MessageUsage;
  timing?: MessageTiming;
  parts?: ConversationPart[];
}

/**
 * This is the exact, user-visible scope of a proposed grant. It is included
 * in the card version and recalculated from Native on reply.
 */
export interface ProjectGrantTarget {
  project: string;
  workspace: string;
  directory: string;
  action: "files" | "shell";
}

/**
 * Durable consent belongs to a direction, one provider store and the target
 * registration. A later Worktree or a path registered again has a new ID.
 */
export interface ProjectGrant {
  id: string;
  project: string;
  provider: string;
  target: string;
  targetName: string;
  workspace: string;
  directory: string;
  files: boolean;
  shell: boolean;
  created: number;
}

/** boundaryGrantView is a grant as the header chip lists it. */
export interface BoundaryGrant {
  id: string;
  session: string;
  origin: string;
  project: string;
  workspace: string;
  target: string;
  /**
   * Action is the permission of the request the grant answered:
   * external_directory, whose Pattern is OpenCode's pattern for a folder
   * ("<folder>/*"), or shell, whose Pattern is "*<folder>*" for a
   * registered folder (shellGrantPattern).
   */
  action: string;
  pattern: string;
  created: number;
  /**
   * Invalid says why the grant no longer applies, after the registry
   * changed under it; such a grant stays in the ledger as 무효.
   */
  invalid?: string;
  targetName: string;
  originTitle: string;
}

/**
 * boundaryCheck is how one Provider looks at the folders of a request in the
 * Workspaces of a Project: "active" with the plugin, which knows the folders a
 * command uses, "basic" by the rules, which go by its text, and "pending"
 * where nothing has run since the Provider started.
 */
export interface BoundaryCheck {
  provider: string;
  active: number;
  basic: number;
  pending: number;
  locations: Record<string, "active" | "basic" | "pending">;
}

/** projectAccessItem is a consent as the settings list it. */
export interface ProjectAccessItem {
  target: string;
  name: string;
  kind: "use" | "send";
  created: number;
}

/**
 * projectAccessView is what the sessions of a Project may do with others
 * without a question.
 */
export interface ProjectAccess {
  access: ProjectAccessItem[];
  /**
   * Unknown is when the user allowed the commands whose folders nobody can
   * tell, in ms, and 0 when they did not.
   */
  unknown: number;
  /** Earlier are the grants of before v0.15.0, each with its own narrower scope. */
  earlier: {
    sessions: BoundaryGrant[];
    projects: ProjectGrant[];
  };
  /** Checks is how each running OpenCode looks at the folders of a request. */
  checks: BoundaryCheck[];
}

/**
 * projectAutoView is what the question before the switch is turned on says, and
 * the settings of the Project.
 */
export interface ProjectAuto {
  on: boolean;
  /** Unknown is the consent for commands whose folders nobody can tell. */
  unknown: boolean;
  /** Allowed are the Projects in which nothing is asked either. */
  allowed: {
    id: string;
    name: string;
  }[];
  /**
   * Waiting are the requests that are allowed with the switch, and
   * WaitingUnknown those that also need the consent for unknown folders.
   */
  waiting: number;
  waitingUnknown: number;
  /**
   * Silent are the Providers of the Project's sessions that ask when they see
   * fit. What they do without a question ez-code does not learn.
   */
  silent: {
    name: string;
    protocol: string;
  }[];
}

/** savedGrant is one saved grant that opens the boundary. */
export interface SavedGrant {
  id: string;
  provider: string;
  /**
   * Project and Workspace are where it was found: the sessions there are
   * the ones it opens the boundary for. Opens names the other Projects.
   */
  project: string;
  workspace: string;
  action: string;
  resource: string;
  opens: string[];
  found: number;
  removed?: number;
}

/** savedAnswer is one answer "always" as the Provider keeps it. */
export interface SavedAnswer {
  id: string;
  provider: string;
  /**
   * Action is what it allows, as its tool is called, and Resource the
   * pattern of the commands, files or addresses.
   */
  action: string;
  resource: string;
  /** Opens names the other Projects whose folders it reaches although they are not allowed. */
  opens: string[];
}

/** savedAnswers is what the user answered "always" to in a Project. */
export interface SavedAnswers {
  saved: SavedAnswer[];
  /** Removed are the ones the Daemon took away by itself since it started. */
  removed: SavedGrant[];
  /** Unread are the Providers that were not asked or did not answer. */
  unread: string[];
}

/**
 * removalBlock holds the removal back. Only a person can end it: it is their
 * run to stop or their question to answer, or nobody can say what runs.
 */
export interface RemovalBlock {
  kind: "session" | "command" | "worktree" | "trust" | "provider" | "unread";
  title: string;
  reason: string;
  /** Where it can be ended. */
  session?: string;
  provider?: string;
  workspace?: string;
}

/**
 * removalClear goes with the registration: what waits to run is dropped, and
 * what is open is closed.
 */
export interface RemovalClear {
  id: string;
  kind: "schedule" | "prompt" | "terminal" | "run";
  title?: string;
  workspace?: string;
}

/** projectRemoval is what stands between a registration and its end. */
export interface ProjectRemoval {
  blocks: RemovalBlock[];
  clears: RemovalClear[];
  /** Grants counts the consents to use other Projects that end with it. */
  grants: number;
}

/**
 * gitHookView says which hooks a commit and a push in a Workspace have,
 * whether ez-code runs them, and the run that goes on there or went wrong last.
 */
export interface GitHooks {
  enabled: boolean;
  commit: string[];
  push: string[];
  run?: HookRun;
}

/**
 * hookRunView is a commit or a push with hooks as a page shows it. It has
 * failed when Git or a hook ended it, whatever else its answer says.
 */
export interface HookRun {
  id: string;
  kind: "commit" | "push" | "pull";
  step: "commit" | "push" | "github";
  state: "running" | "done" | "failed" | "stopped";
  started: number;
  ended?: number;
  /** Message says for the user what became of one that failed or was stopped. */
  message?: string;
  output: string;
  /** there was more before that */
  cut?: boolean;
}

/**
 * hookRunAnswer is how a run stands, for a page that follows it. Once nothing of
 * it goes on, the answer to the request that began it is there, as that would
 * have been sent.
 */
export interface HookRunAnswer {
  hookRun: HookRun;
  answer?: {
    status: number;
    headers: Record<string, string>;
    body: string;
  };
}

/** attentionCall is the use of a tool that a request is about. */
export interface AttentionCall {
  tool: string;
  /**
   * Input is the whole command, or the file or folder. Dir is where a command
   * starts, when it says so.
   */
  input: string;
  dir?: string;
}

export interface AttentionItem {
  version: string;
  message?: string;
  call?: string;
  id: string;
  native: string;
  kind: "permission" | "form";
  title: string;
  resources: string[];
  saveResources?: string[];
  /** The reply verb alone does not say how long an adapter's grant lasts. */
  onceScope?: "turn";
  saveScope?: "session" | "provider";
  fields: Record<string, unknown>[];
  decisions: string[];
  /**
   * Question: the form is a question of the agent itself. The title of a field
   * is then a word on its subject, and its description what is asked.
   */
  question?: boolean;
  /** Server is the MCP server that asks for input, Prompt what it asks. */
  server?: string;
  prompt?: string;
  /**
   * Called is what OpenCode is about to do. Its own words are the parts of a
   * command, or the folder of a file.
   */
  called?: AttentionCall;
  /**
   * Unsure: OpenCode did not say which session the request is for, and
   * another running one may have caused it (attention_global.go).
   */
  unsure?: boolean;
  /**
   * Boundary is "project" when the request has to do with other registered
   * Projects (attention_boundary.go). BoundaryTargets are those it uses and the
   * user has not allowed. BoundaryUnknown says that nobody can tell which
   * folders it uses, and BoundaryExpression what makes it so.
   */
  boundary?: string;
  boundaryTargets?: {
    id: string;
    name: string;
  }[];
  boundaryUnknown?: boolean;
  boundaryExpression?: string;
  boundaryReason?: string;
  /** BoundaryInside are more of them that lie in the folder it opens. */
  boundaryInside?: {
    id: string;
    name: string;
  }[];
  /**
   * BoundaryProject are the names in one line, and BoundaryTarget is what the
   * answers "session" and "project" of a page before v0.15.0 allow.
   */
  boundaryProject?: string;
  boundaryTarget?: ProjectGrantTarget;
  /**
   * BoundaryHeld is why the Daemon did not answer a request that is only about
   * Projects the user allowed, or one of a Project whose agents go on without
   * asking (attention_auto.go).
   */
  boundaryHeld?: string;
  session: string;
  project: string;
  workspace: string;
  provider: string;
  epoch: string;
  boundaryExisting?: "shell" | "files";
  status: string;
  /** when this Daemon first saw it, in ms */
  since: number;
}

/** autoAnswer tells the pages about a mark as it is made. */
export interface AutoAnswer {
  session: string;
  message: string;
  call: string;
  reason: "access" | "auto" | "turn";
}

export interface QueueItem {
  id: string;
  session: string;
  project: string;
  workspace: string;
  epoch: string;
  generation: string;
  text: string;
  state: string;
  revision: number;
  /**
   * Why a blocked item cannot be sent, when the Daemon can tell:
   * "choices" means the session's model or agent mode is no longer offered,
   * "scope" that the Project boundary rules could not be confirmed. A
   * waiting item has "prepare" while the Worktree is being prepared, and
   * "prepare-failed" when that failed and the user has to decide.
   */
  reason?: string;
}

/**
 * State is the one word for a session. Of several that hold, the first of
 * these does.
 */
export type ProgressState = "reply" | "failed" | "done" | "working" | "waiting" | "idle";

export interface ProgressTool {
  name: string;
  kind: "shell" | "edit" | "read" | "web" | "agent" | "plan" | "ask" | "mcp" | "tool";
  target?: string;
  started?: number;
}

export interface ProgressPlan {
  done: number;
  total: number;
  current?: string;
  /** first open item when none is current */
  next?: string;
}

/** Item is an entry of the agent's plan. */
export interface ProgressItem {
  text: string;
  status: "pending" | "in_progress" | "completed" | "cancelled";
}

export interface ProgressAgents {
  running?: number;
  waiting?: number;
  failed?: number;
  done?: number;
}

/**
 * Agent is one that works for the session: a session of its own (OpenCode) or
 * one the CLI runs inside.
 */
export interface ProgressAgent {
  id: string;
  /** Native ID of its own session */
  session?: string;
  name?: string;
  kind?: string;
  task?: string;
  status: "queued" | "running" | "retry" | "succeeded" | "failed" | "interrupted";
  note?: string;
  tool?: ProgressTool;
  calls?: number;
  started?: number;
  ended?: number;
}

/** Ask is a request that waits for the user. */
export interface ProgressAsk {
  /** A form is one an agent drew in the conversation. */
  kind: "permission" | "question" | "form" | "transfer";
  text?: string;
  since?: number;
  /** Native ID of the agent's session that asks */
  agent?: string;
}

/**
 * Wait is what a waiting session waits for, or what one that cannot begin
 * would need.
 */
export interface ProgressWait {
  kind: "retry" | "job" | "prepare" | "checks" | "limit";
  until?: number;
  attempt?: number;
  text?: string;
}

export interface ProgressNote {
  level: "warning" | "error";
  text: string;
  at: number;
}

/**
 * Summary is what every list, card and notification says about a session.
 * Times are the Daemon's, in ms.
 */
export interface ProgressSummary {
  state: ProgressState;
  /** start of the state */
  since?: number;
  started?: number;
  ended?: number;
  outcome?: "succeeded" | "failed" | "interrupted" | "cut" | "unknown";
  /** last sign of the work */
  signal?: number;
  phase?: "model" | "thinking" | "writing" | "tool" | "agents" | "compacting";
  /** the call it is at: the one that has run longest */
  tool?: ProgressTool;
  /** running calls, when several */
  tools?: number;
  /** calls of this run */
  calls?: number;
  /** files it edited */
  files?: number;
  /** equal calls in a row, once that is worth telling */
  repeat?: number;
  plan?: ProgressPlan;
  agents?: ProgressAgents;
  /** commands that run on in the background */
  jobs?: number;
  /** prompts that wait for the run to end */
  queued?: number;
  ask?: ProgressAsk;
  /** requests that wait, when several */
  asks?: number;
  wait?: ProgressWait;
  note?: ProgressNote;
  /**
   * Limit is when the account's usage limit is over that the run failed at,
   * as far as the CLI says.
   */
  limit?: number;
}

export interface ProgressEvent {
  key: string;
  summary: ProgressSummary;
}

/** progressView is all of a session's work, for its own screen. */
export interface ProgressDetail {
  summary: ProgressSummary;
  plan: ProgressItem[];
  agents: ProgressAgent[];
  calls: ProgressTool[];
  jobs: {
    id: string;
    text?: string;
    started?: number;
  }[];
  files: string[];
  texts: {
    key: string;
    text: string;
  }[];
}

/** Row is a task in a list, without its text. */
export interface TaskRow {
  id: string;
  /** what people call it by: of its place, and never given twice */
  number: number;
  title: string;
  status: "proposed" | "todo" | "doing" | "review" | "done" | "held";
  priority: -1 | 0 | 1;
  /** YYYY-MM-DD */
  starts?: string;
  /** YYYY-MM-DD */
  due?: string;
  hasBody?: boolean;
  /** acceptance criteria */
  total?: number;
  /** those of them that are met */
  met?: number;
  /** a failed check goes back to the session, a few times */
  retry?: boolean;
  author: "user" | "agent";
  /**
   * Counts the changes an edit can collide with. Comments, links and what a
   * run reports only move updated.
   */
  revision: number;
  created: number;
  updated: number;
  /** when it was done */
  closed?: number;
  links: TaskLink[];
}

/** Task is a task with all that is kept of it. */
export interface Task {
  id: string;
  /** what people call it by: of its place, and never given twice */
  number: number;
  title: string;
  status: "proposed" | "todo" | "doing" | "review" | "done" | "held";
  priority: -1 | 0 | 1;
  /** YYYY-MM-DD */
  starts?: string;
  /** YYYY-MM-DD */
  due?: string;
  hasBody?: boolean;
  /** acceptance criteria */
  total?: number;
  /** those of them that are met */
  met?: number;
  /** a failed check goes back to the session, a few times */
  retry?: boolean;
  author: "user" | "agent";
  /**
   * Counts the changes an edit can collide with. Comments, links and what a
   * run reports only move updated.
   */
  revision: number;
  created: number;
  updated: number;
  /** when it was done */
  closed?: number;
  links: TaskLink[];
  /** Markdown */
  body: string;
  criteria: TaskCriterion[];
  /** oldest first */
  history: TaskEntry[];
}

/** Criterion is one thing that must hold for a task to be done. */
export interface TaskCriterion {
  /** Belongs to this text for good: another text gets another ID. */
  id: string;
  text: string;
  met: boolean;
  /** who marked it, met or not */
  by?: "user" | "agent";
  /** why */
  note?: string;
  at?: number;
}

/** Link ties a task or a note to something else. */
export interface TaskLink {
  kind: "session" | "workspace" | "issue" | "pr" | "schedule" | "note";
  target: string;
  label?: string;
  /** of the session the task was given to */
  role?: "assigned";
  created?: number;
}

/** Entry is a line of an item's history. */
export interface TaskEntry {
  id: number;
  at: number;
  actor: "user" | "agent" | "app";
  /** key of the agent's session */
  session?: string;
  /** title of that session then: it outlives the session */
  label?: string;
  kind: "created" | "proposed" | "accepted" | "status" | "edited" | "criterion" | "comment" | "linked" | "unlinked" | "assigned" | "run" | "check" | "retry";
  /**
   * accepted and status: the statuses. criterion: its text, and met or open.
   * linked and unlinked: the kind of link in to. run: how it went, in to.
   * check: how the user's check went, in to, and the ID of its run, in from.
   * retry: what became of checks that failed, in to, and the how manieth time
   * they went back to the session, in from.
   */
  from?: string;
  to?: string;
  /**
   * edited: the names of the changed fields, separated by commas. criterion:
   * the note. linked, unlinked and assigned: the label. run: what went wrong.
   * check: its name. retry: the names of the checks, or why it ended.
   */
  text?: string;
}

/** Draft is a new task. */
export interface TaskDraft {
  title: string;
  body?: string;
  priority?: -1 | 0 | 1;
  starts?: string;
  due?: string;
  /** todo when left out */
  status?: "todo" | "doing" | "held";
  criteria?: string[];
  links?: TaskLink[];
  retry?: boolean;
}

/**
 * Change is what one Update does. What is left out stays as it is; all of it
 * happens or none.
 */
export interface TaskChange {
  title?: string;
  body?: string;
  priority?: -1 | 0 | 1;
  /** "" for none */
  starts?: string;
  /** "" for none */
  due?: string;
  status?: "todo" | "doing" | "review" | "done" | "held";
  retry?: boolean;
  /**
   * The whole list in its order, new ones without an ID. Only id, text and
   * met are read.
   */
  criteria?: TaskCriterion[];
  marks?: TaskMark[];
  comment?: string;
  move?: TaskMove;
}

/** Mark says of one criterion whether it is met, and why. */
export interface TaskMark {
  id: string;
  met: boolean;
  note?: string;
}

/** Move puts a task in its place on the board. */
export interface TaskMove {
  /** where it is now when left out */
  status?: "proposed" | "todo" | "doing" | "review" | "done" | "held";
  /** the task that comes next; at the end when left out */
  before?: string;
}

/** NoteRow is a note in a list. */
export interface NoteRow {
  id: string;
  title: string;
  /** how the text begins, on one line */
  excerpt?: string;
  pinned?: boolean;
  author: "user" | "agent";
  /** user: agents only add to it */
  editor: "user" | "agent";
  revision: number;
  created: number;
  updated: number;
  links: TaskLink[];
}

/** Note is a note with its text. */
export interface Note {
  id: string;
  title: string;
  /** how the text begins, on one line */
  excerpt?: string;
  pinned?: boolean;
  author: "user" | "agent";
  /** user: agents only add to it */
  editor: "user" | "agent";
  revision: number;
  created: number;
  updated: number;
  links: TaskLink[];
  /** Markdown */
  body: string;
  /** oldest first */
  history: TaskEntry[];
}

/** NoteDraft is a new note. */
export interface NoteDraft {
  /** the first line of the text when left out */
  title?: string;
  body?: string;
  pinned?: boolean;
  links?: TaskLink[];
}

/** NoteChange is what one UpdateNote does. What is left out stays as it is. */
export interface NoteChange {
  title?: string;
  body?: string;
  pinned?: boolean;
  /** goes to the end of the text */
  append?: string;
}

/** projectWork is what is kept for one Project. */
export interface ProjectWork {
  project: string;
  /** The overview reads a subset. These are counts outside that subset. */
  omittedReview?: number;
  omittedDue?: number;
  /** the open ones in their order, then the last ones done, newest first */
  tasks: TaskRow[];
  /** pinned ones first, then newest first */
  notes: NoteRow[];
  /** how many tasks are done in all */
  closed: number;
}

/** workHit is a task or a note a search found. */
export interface WorkHit {
  project: string;
  kind: "task" | "note";
  id: string;
  /** of a task */
  number?: number;
  title: string;
  /** of a task */
  status?: "proposed" | "todo" | "doing" | "review" | "done" | "held";
  /** around the match, on one line */
  excerpt?: string;
}

/** taskAssignment is what a browser asks for. */
export interface TaskAssignment {
  /** 32 hex digits */
  requestId: string;
  /** "" opens a new one with what follows */
  session?: string;
  provider?: string;
  agent?: string;
  model?: string;
  variant?: string;
  /** whose instructions the session gets */
  preset?: string;
  workspace?: string;
  /** Makes a Worktree of the Workspace for the new session. */
  worktree?: {
    /** left out, it gets the usual name */
    branch?: string;
  };
  /** what the user adds to the task */
  text?: string;
}

/** assignedTask says who has a task now. */
export interface AssignedTask {
  session: string;
  workspace: string;
  task: Task;
}

export interface HandoffAnswer {
  note: Note;
  /** the task it is linked to */
  task?: string;
  /**
   * Asked: the session was asked to add what it knows. One without
   * ez-code's tools cannot.
   */
  asked: boolean;
}

/** sessionResume is how a session stands with the limit. */
export interface SessionResume {
  auto: boolean;
  /** when the limit is over that its last run failed at */
  limit?: number;
  /** the message that waits for that */
  schedule?: string;
  /** when it is sent */
  at?: number;
}

/** taskReview is what a browser asks for. */
export interface TaskReviewRequest {
  /** 32 hex digits */
  requestId: string;
  provider: string;
  model: string;
  variant?: string;
}

/** Named is a task by its number and title. */
export interface TaskName {
  id: string;
  number: number;
  title: string;
  status: TaskRow["status"];
}

/** Command is one registered command of a Project. */
export interface ProjectCommand {
  id: string;
  kind: "prepare" | "check";
  name: string;
  script: string;
  /** after which it is stopped */
  minutes: number;
}

/** Run is one execution of a command. It keeps the name the command had. */
export interface CommandRun {
  id: string;
  project: string;
  workspace: string;
  command: string;
  kind: "prepare" | "check";
  name: string;
  state: "waiting" | "running" | "passed" | "failed" | "timeout" | "cancelled" | "interrupted" | "skipped";
  exit?: number;
  /** why it did not run to its end, in Korean */
  reason?: string;
  /** Head and Tree are the commit and the files it ran on. */
  head?: string;
  tree?: string;
  created: number;
  started?: number;
  ended?: number;
}

/**
 * projectCommands are the commands of a Project. Version names them for the
 * change that is made from them.
 */
export interface ProjectCommands {
  version: string;
  commands: ProjectCommand[];
}

/** commandOutput is a run with the end of what it printed. */
export interface CommandOutput {
  run: CommandRun;
  output: string;
  /** there was more before that */
  cut?: boolean;
}

/**
 * workspaceFlow is how far the work in a Workspace has come: what has changed
 * since it began, whether the checks passed on that, and whether it is on
 * GitHub. The pull request of its branch comes on its own (pullView).
 */
export interface WorkspaceFlow {
  git: boolean;
  /** [host/]owner/name of registered GitHub origin */
  repository?: string;
  /** the user lets ez-code ask GitHub about it */
  login?: boolean;
  /** "" when none is checked out */
  branch?: string;
  /** the branch that work goes back to */
  default?: string;
  /** "" before the first commit */
  head?: string;
  /** the files as they are now */
  tree?: string;
  /** The work is compared with the commit Base, where it left BaseBranch. */
  base?: string;
  baseBranch?: string;
  /** commits since */
  ahead?: number;
  /** the last of them, the latest first */
  commits?: {
    hash: string;
    subject: string;
  }[];
  /** since Base, with what is not committed */
  changed: FlowNumbers;
  /** not committed */
  open: FlowNumbers;
  /** the commit origin has of the branch */
  pushed?: string;
  /** commits origin does not have */
  unpushed?: number;
  /** it is one ez-code made */
  worktree?: {
    id: string;
    /** the Workspace it was made from */
    source: string;
    status: string;
  };
  /** every registered one */
  checks: FlowCheck[];
  /** the last preparation */
  prepare?: CommandRun;
}

export interface FlowNumbers {
  files?: number;
  added?: number;
  deleted?: number;
  /** that is not all of it */
  more?: boolean;
}

export interface FlowCheck {
  id: string;
  name: string;
  /** the last one here */
  run?: CommandRun;
  /** Stale: the files are no longer those it ran on, or nobody knows. */
  stale?: boolean;
  retry?: FlowRetry;
}

/**
 * flowRetry says that a failed check goes back to the session at work on the
 * task by itself, or went there and the session is at it.
 */
export interface FlowRetry {
  /** the other checks run first, or it went */
  state: "checking" | "sent";
  try: number;
  of: number;
}

/** baseChange is one file that differs from the base. */
export interface BaseChange {
  path: string;
  status: "added" | "modified" | "deleted" | "type-changed";
  added?: number;
  deleted?: number;
  binary?: boolean;
}

/** flowChanges is the list of files that differ from a commit. */
export interface FlowChanges {
  base: string;
  tree: string;
  files: BaseChange[];
  more?: boolean;
}

/**
 * projectWorktree is a Worktree ez-code made for a Project. What becomes of it
 * is asked for at its source.
 */
export interface ProjectWorktree {
  id: string;
  source: string;
  /** while it is registered */
  workspace?: string;
  directory: string;
  status: "creating" | "ready" | "applying" | "applied" | "reclaiming" | "archived";
  /** "" when none is checked out */
  branch?: string;
  /** the branch it was made from */
  from?: string;
  /** Task is the one it was made for, or that was last tied to it. */
  task?: TaskName;
}

/** Check is one check of a pull request's last commit. */
export interface PullCheck {
  name: string;
  workflow?: string;
  state: "waiting" | "running" | "passed" | "failed" | "cancelled" | "skipped";
  /** of GitHub Actions: its log can be read */
  job?: number;
  url?: string;
  /** what the check says of itself */
  note?: string;
  started?: number;
  ended?: number;
}

/** Pull is a pull request of a branch. */
export interface PullRequest {
  repository: string;
  number: number;
  title: string;
  url: string;
  author?: string;
  state: "open" | "merged" | "closed";
  draft?: boolean;
  branch: string;
  base: string;
  /** the commit it is at */
  head: string;
  created: number;
  updated: number;
  /** merged or closed */
  ended?: number;
  conflict?: boolean;
  /** whether GitHub would merge an open one now */
  merge?: "ready" | "behind" | "blocked" | "unknown";
  review?: "approved" | "changes" | "required";
  /** that merged it */
  commit?: string;
  checks?: "running" | "passed" | "failed";
  runs: PullCheck[];
  /** checks beyond those in runs */
  more?: number;
}

/**
 * repositoryView is a repository on GitHub, and what keeps ez-code from
 * reading it.
 */
export interface PullRepository {
  /** owner/name */
  name: string;
  /** the branch new work starts from */
  default: string;
  /** the user may push to it and merge */
  writes: boolean;
  /** of merging: squash, merge, rebase */
  methods: string[];
  /** GitHub removes a merged branch itself */
  deletes: boolean;
  /** when GitHub last answered; 0: never */
  read: number;
  problem?: "missing" | "signed-out" | "limited" | "unreachable" | "not-found" | "refused";
  /** GitHub's own words */
  message?: string;
  /** limited: when it answers again */
  until?: number;
}

/** pullView is what GitHub says of a branch. Without a pull there is none. */
export interface PullView {
  repository: string;
  branch: string;
  pull?: PullRequest;
  read: number;
}

/**
 * pullUpdate is what the browsers hear of a repository. A new page gets one of
 * each.
 */
export interface PullUpdate {
  repository: PullRepository;
  pulls: PullView[];
}

export interface PullDraft {
  title: string;
  body: string;
  base: string;
  draft?: boolean;
  /**
   * Commit is the message to commit with what is not committed yet. Without
   * one that stays here.
   */
  commit?: string;
  /**
   * Follow says that the page asks again while hooks run, and SkipHooks that
   * the user was told of one and goes without.
   */
  follow?: boolean;
  skipHooks?: boolean;
}

export interface PullMerge {
  number: number;
  /** the commit the user has looked at */
  head: string;
  method: "squash" | "merge" | "rebase";
  title?: string;
  body?: string;
  /** DeleteBranch removes the branch on GitHub afterwards. */
  deleteBranch?: boolean;
}

/**
 * checkFailure is a prompt about a failed check, for the user to look at and
 * to send.
 */
export interface CheckFailure {
  text: string;
  /** the log is longer */
  cut?: boolean;
  /** it has the end of the log */
  log?: boolean;
}

export type ScheduleRepeat = "once" | "daily" | "weekdays" | "weekly" | "interval";

/** scheduleStatus is how a run went. */
export type ScheduleStatus = "" | "queued" | "deferred" | "missed" | "passed" | "ended" | "failed";

/**
 * scheduleNotice says that a schedule's target is gone (see review). Code is
 * one of the gone codes; Message says it in the user's words.
 */
export interface ScheduleNotice {
  code: string;
  message: string;
}

/**
 * schedule is a row of prompt_schedules as the API shows it. Minute is the
 * time of day in minutes after local midnight in the Daemon's time zone;
 * Days is a weekday bitmask, Sunday 1<<0 to Saturday 1<<6, for weekly; At is
 * the moment of a once schedule and of the first run of an interval one (unix
 * ms). Next is the coming due time, 0 while the schedule is off. Session "" opens
 * a new session on each run.
 */
export interface Schedule {
  id: string;
  project: string;
  workspace: string;
  session: string;
  provider: string;
  agent: string;
  model: string;
  title: string;
  text: string;
  repeat: ScheduleRepeat;
  days: number;
  minute: number;
  at: number;
  enabled: boolean;
  next: number;
  created: number;
  updated: number;
  lastAt: number;
  lastStatus: ScheduleStatus;
  lastDetail: string;
  /** of the last result; without one, where the last message went (see show) */
  lastSession: string;
  /**
   * Task is the ID of the task that every run works on, and Text is then what
   * the user adds to it.
   */
  task?: string;
  variant?: string;
  /** each new session gets one */
  worktree?: boolean;
  /** minutes, for interval */
  every?: number;
  /**
   * The schedule turns itself off after so many runs, and after its last day
   * in the Daemon's time zone (yyyy-mm-dd).
   */
  maxRuns?: number;
  runs?: number;
  until?: string;
  /** Preset is the ID of the preset that each new session gets its role from. */
  preset?: string;
  /**
   * Attention says that the schedule's target is gone (see review); the
   * API sets it, it is not stored.
   */
  attention?: ScheduleNotice;
}

export interface AgentPreset {
  id: string;
  name: string;
  provider: string;
  model: string;
  variant?: string;
  agent: string;
  instructions?: string;
  /**
   * Revision is that of the preset a change was made to: one that another
   * browser changed meanwhile is not overwritten.
   */
  revision: number;
  updated: number;
}

export interface ScheduleList {
  /** an IANA name, "" when the host does not say */
  timezone: string;
  /** now, in minutes east of UTC */
  offset: number;
  now: number;
  schedules: Schedule[];
}

/** scheduledDay is how often a schedule runs on a day, and when first. */
export interface ScheduledDay {
  schedule: string;
  /** yyyy-mm-dd in the Daemon's time zone */
  date: string;
  at: number;
  count: number;
}

export interface ScheduleCalendar {
  /** "" when the host does not say */
  timezone: string;
  /** now, in minutes east of UTC */
  offset: number;
  now: number;
  days: ScheduledDay[];
}

export interface ImportCandidate {
  native?: string;
  directory: string;
  title: string;
  projectName?: string;
  updated?: number;
  available: boolean;
  registered: boolean;
}

export interface GeneratedSurfaceEntry {
  call?: string;
  id: string;
  session: string;
  message: string;
  kind: string;
  title: string;
  fallback: string;
  state: "pending" | "ready" | "retired";
  created: number;
  version?: string;
  document?: SurfaceDocument;
  messages: Record<string, unknown>[];
  /**
   * A form an agent put in a slot of its Workspace's or Project's panel,
   * listed in the writer's timeline while it waits (scoped_surface.go).
   */
  scope?: "workspace" | "project";
  slot?: string;
}

export interface SurfaceDocument {
  kind: "panel" | "table" | "review" | "form";
  layout?: "row" | "column" | "grid";
  blocks?: SurfaceBlock[];
  state?: Record<string, unknown>;
  actions?: SurfaceCardAction[];
  title: string;
  columns?: string[];
  rows?: string[][];
  sections?: {
    title: string;
    text: string;
  }[];
  fields?: SurfaceFormField[];
  fallback: string;
}

export interface SurfaceBlock {
  labels?: string[];
  series?: {
    label: string;
    values: number[];
  }[];
  unit?: string;
  kind: "heading" | "text" | "markdown" | "card" | "status" | "metric" | "badge" | "finding" | "tool" | "workflow" | "mermaid" | "file" | "diff" | "code" | "progress" | "comparison" | "bar" | "line" | "pie" | "series" | "checklist" | "tabs" | "details" | "grid" | "slider" | "choice" | "toggle" | "editable_table" | "plan" | "decision" | "actions";
  label: string;
  text?: string;
  expr?: string;
  bind?: string;
  min?: number;
  max?: number;
  step?: number;
  options?: string[];
  multiselect?: boolean;
  keys?: string[];
  criteria?: string[];
  decisionOptions?: SurfaceDecisionOption[];
  planSteps?: SurfacePlanStep[];
  actions?: SurfaceCardAction[];
  submitLabel?: string;
  path?: string;
  line?: number;
  code?: string;
  language?: string;
  tone?: "neutral" | "good" | "warn" | "bad" | "info";
  severity?: "critical" | "high" | "medium" | "low" | "info";
  fix?: string;
  value?: number;
  points?: {
    label: string;
    value: number;
  }[];
  items?: {
    label: string;
    done: boolean;
  }[];
  steps?: SurfaceWorkflowStep[];
  tabs?: SurfaceTab[];
  blocks?: SurfaceBlock[];
  open?: boolean;
  columns?: number;
}

export interface SurfaceTab {
  label: string;
  blocks: SurfaceBlock[];
}

export interface SurfaceWorkflowStep {
  title: string;
  detail?: string;
  status?: "done" | "current" | "running" | "blocked" | "pending";
}

export interface SurfacePlanStep {
  title: string;
  detail?: string;
  files?: string[];
  risk?: "low" | "medium" | "high";
  estimate?: string;
}

export interface SurfaceDecisionOption {
  name: string;
  scores: number[];
  pros?: string[];
  cons?: string[];
}

export interface SurfaceCardAction {
  id: string;
  label: string;
  mode?: "send" | "queue" | "prefill";
  text?: string;
  variant?: "primary" | "secondary" | "destructive";
}

export interface SurfaceFormField {
  id: string;
  label: string;
  type?: string;
  options?: string[];
  min?: number;
  max?: number;
  step?: number;
  required?: boolean;
}

export interface ExtensionItem {
  id?: string;
  name: string;
  description?: string;
  status?: string;
  source?: string;
  error?: string;
  type?: string;
  origin?: string;
  editable?: boolean;
  definition?: McpDefinitionView;
}

/**
 * mcpDefinitionView is a definition with every environment and header value
 * removed. Secret-looking command arguments and the query values, fragment
 * and credential-like path segments of a URL are masked too.
 */
export interface McpDefinitionView {
  type: string;
  command?: string[];
  environment?: string[];
  url?: string;
  headers?: string[];
  oauth?: boolean;
  disabled?: boolean;
  cwd?: string;
  protocol?: string;
  timeout?: Record<string, unknown>;
}
