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
   * ConfigTrustCarried says that the trust came over from before this
   * release asked about each Provider (see applyProjectConfigCarry). It
   * covers only the Providers marked configTrustCarrier.
   */
  configTrustCarried?: boolean;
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
   * Native served it.
   */
  contextUsage?: boolean;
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
  startupPolicy: string;
  pluginPolicy: string;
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
   * The Provider read the config of Projects whose trust came over from
   * before the question ("project-trust-carry-v1").
   */
  configTrustCarrier?: boolean;
  /** No config file of the user's: an isolated demo Provider. */
  demoProfile: boolean;
  defaultModel: string;
  models: string[];
  agents: string[];
  variants: Record<string, string[]> | null;
  agentFiles?: Record<string, AgentFileSupport> | null;
  modelSpeeds: Record<string, ModelSpeed> | null;
  health: ProviderHealth;
  capabilities: ProviderCapabilities;
  distribution?: ProviderDistribution;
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

export interface AttentionItem {
  version: string;
  message?: string;
  call?: string;
  id: string;
  native: string;
  kind: "permission" | "question" | "form";
  title: string;
  resources: string[];
  saveResources?: string[];
  fields: Record<string, unknown>[];
  decisions: string[];
  /** Server is the MCP server that asks for input, Prompt what it asks. */
  server?: string;
  prompt?: string;
  /**
   * Unsure: OpenCode did not say which session the request is for, and
   * another running one may have caused it (attention_global.go).
   */
  unsure?: boolean;
  /**
   * Boundary is "project" for an external_directory request that reaches
   * into a Workspace of another registered Project, which BoundaryProject
   * names (see boundary_grants.go). Other requests carry neither.
   */
  boundary?: string;
  boundaryProject?: string;
  session: string;
  project: string;
  workspace: string;
  provider: string;
  epoch: string;
  status: string;
  /** when this Daemon first saw it, in ms */
  since: number;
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
   * "scope" that the Project boundary rules could not be confirmed.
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
  kind: "permission" | "question" | "form";
  text?: string;
  since?: number;
  /** Native ID of the agent's session that asks */
  agent?: string;
}

export interface ProgressWait {
  kind: "retry" | "job";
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
