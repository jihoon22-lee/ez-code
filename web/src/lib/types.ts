export interface Workspace {
  id: string;
  directory: string;
  primary?: boolean;
  managed?: boolean;
  branch?: string;
}

export interface ProjectDefaults {
  provider?: string;
  model?: string;
  agent?: string;
}

export interface Project {
  id: string;
  name: string;
  directory: string;
  repository?: string;
  favorite?: boolean;
  order?: number;
  defaultProvider?: string;
  defaultModel?: string;
  defaultAgent?: string;
  /** The user accepts the repository's own OpenCode config. Absent from a Daemon without "project-trust-v1". */
  configTrusted?: boolean;
  /** The trust came over from before the question and covers only the Providers marked `configTrustCarrier`. */
  configTrustCarried?: boolean;
  workspaces: Workspace[];
}

export interface ProviderHealth {
  process?: boolean;
  api?: boolean;
  /** The Daemon's subscription to the Provider's event stream is live. */
  stream?: boolean;
}

export interface ProviderCapabilities {
  nativeInputs?: boolean;
  jobs?: boolean;
  jobCancellation?: boolean;
  nativeFirstToken?: boolean;
  modelSpeed?: boolean;
  manageSessions?: boolean;
  verifiedDistribution?: boolean;
  readOnlyGitReview?: boolean;
  /** Native conversation compaction on request (`POST …/compact`); the reason in `reasons.compaction`. */
  compaction?: boolean;
  /** Moving a run's blocking tool to the background (`POST …/background`); the reason in `reasons.backgroundTools`. */
  backgroundTools?: boolean;
  /** A session's context window usage (`GET …/context-usage`); true once Native served it, the reason in `reasons.contextUsage`. */
  contextUsage?: boolean;
  /** Whether the Project boundary rules hold: "applied", "unverified" or "open" (a saved grant opens another Project); the reason in `reasons.projectScope`. */
  projectScope?: "applied" | "unverified" | "open";
  scopedReview?: {
    available: boolean;
    mode?: string;
    operations?: string[];
    reason?: string;
  };
  reasons?: Record<string, string>;
}

/** What the Daemon settled about a Provider's binary. Absent from Daemons before v0.9.0. */
export interface ProviderDistribution {
  /** The executable is the official file of its (pinned) version. */
  verified: boolean;
  /** The reported version is one ez-code pins. */
  pinned: boolean;
  /** The pinned versions, oldest first. */
  pins: string[];
  /** The stored choice: a pinned version to treat the binary as, or "". */
  treatAs: string;
  /** The pinned version whose verified features are on for the running process, or "". */
  applied: string;
  /** Present once a binary that is not a pinned file was compared at start. */
  compared?: string;
  missing?: string[];
  problem?: string;
}

export interface Provider {
  storageScope?: string;
  id: string;
  name: string;
  version: string;
  protocol: string;
  management?: string;
  executable?: string;
  profile?: string;
  nativeConfig?: string;
  nativeConfigFile?: string;
  configDirectory?: string;
  configRegistry?: string;
  startupPolicy?: string;
  pluginPolicy?: string;
  env?: Record<string, string>;
  sessionPath?: string;
  allowEnv?: string[];
  inheritPath?: boolean;
  enableProjectConfig?: boolean;
  /** The Provider read the config of Projects whose trust came over from before the question ("project-trust-carry-v1"). */
  configTrustCarrier?: boolean;
  demoProfile?: boolean;
  defaultModel?: string;
  lifecycle: "running" | "starting" | "restarting" | "stopping" | "stopped" | "failed";
  error?: string;
  lastSeen?: number;
  // Automatic restarts in the Daemon's current window, and when the next
  // one starts (unix ms) while it waits. Absent from Daemons before v0.8.0.
  restarts?: number;
  nextRestartAt?: number;
  pid?: number;
  epoch: string;
  models: string[];
  agents: string[];
  variants?: Record<string, string[]>;
  agentFiles?: Record<string, { image: boolean; audio: boolean }> | null;
  modelSpeeds?: Record<string, { base: string; id: string; faster: boolean }>;
  health: ProviderHealth;
  capabilities?: ProviderCapabilities;
  distribution?: ProviderDistribution;
  catalogState?: string;
}

export interface SessionAttention {
  known: boolean;
  permissions: number;
  questions: number;
}

/** The Native's next attempt at a failed model request (in the Daemon's memory only). */
export interface SessionRetry {
  /** The attempt about to run (2 for the first retry). */
  attempt: number;
  /** When it runs, in ms since the epoch. */
  at: number;
  /** HTTP status of the failure, e.g. 429. */
  status?: number;
  /** Native error type, e.g. "provider.rate-limit". */
  kind?: string;
  message?: string;
}

/** The latest conversation compaction, kept until the next run starts (in the Daemon's memory only). */
export interface SessionCompaction {
  state: "running" | "ended" | "failed";
  reason?: "manual" | "auto" | string;
  started?: number;
  ended?: number;
  message?: string;
}

export interface Session {
  storageScope?: string;
  readOnlyReview?: boolean;
  key: string;
  native: string;
  provider: string;
  project: string;
  workspace: string;
  title: string;
  status: string;
  /**
   * Why an idle session reads "interrupted" when nobody stopped it: its last
   * run ended with the Provider process it ran in, so its answer may stop in
   * the middle. Absent from Daemons before v0.9.0.
   */
  cut?: boolean;
  model?: string;
  agent?: string;
  variant?: string;
  updated: number;
  archived?: boolean;
  /** Native ID of the parent session when this is a sub-agent session. */
  parentNative?: string;
  attention: SessionAttention;
  /** Absent unless the Native waits to retry a failed model request. */
  retry?: SessionRetry;
  /** Absent until a compaction was seen, and again once the next run starts. */
  compaction?: SessionCompaction;
}

export interface ToolLocation {
  path: string;
  line?: number;
}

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
  start?: number;
  end?: number;
}

export interface AgentExtensionItem {
  id: string;
  providerId: string;
  name: string;
  enabled: boolean;
  source?: string;
  description?: string;
}

export interface ProviderQuotaReport {
  provider?: string;
  window?: string;
  label?: string;
  usedPercent?: number;
  used?: number;
  limit?: number;
  resetsAt?: string;
  [key: string]: unknown;
}

export interface SessionAssetItem {
  id: string;
  messageId?: string;
  callId?: string;
  type: "image" | "video" | "audio" | "document" | string;
  source?: string;
  mime?: string;
  name?: string;
  path?: string;
  key?: string;
  unavailableReason?: string;
  width?: number;
  height?: number;
  bytes?: number;
  created?: number;
  updated?: number;
  status?: string;
  progress?: number;
  contentUrl?: string;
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
  id: string;
  role: "user" | "assistant" | "event";
  text: string;
  created?: number;
  completed?: number;
  model?: string;
  finish?: string;
  usage?: MessageUsage;
  timing?: MessageTiming;
  /** Client only: live stream start/first-token timestamps for streaming speed display. */
  liveTiming?: { startedAt?: number; firstTokenAt?: number; firstTextAt?: number };
  truncated?: boolean;
  unverified?: boolean;
  parts?: ConversationPart[];
  /** Client only: render key kept from the optimistic bubble to the canonical message. */
  clientKey?: string;
  /** Client only: delivery state of a prompt that is not in canonical history yet. */
  pending?: "sending" | "accepted" | "uncertain" | "failed";
  pendingSteer?: boolean;
  pendingError?: string;
  pendingStale?: boolean;
  /** Uncertain, and the Daemon no longer follows it: see PendingPrompt.unresolved. */
  pendingUnresolved?: boolean;
  /** A Native command. */
  pendingCommand?: boolean;
  /** Client only: a live assistant message that opens a new turn. */
  turnStart?: boolean;
}

export interface AttentionCondition {
  key: string;
  op: "eq" | "neq";
  value: unknown;
}

export interface AttentionOption {
  label: string;
  description?: string;
  value?: string;
}

export interface AttentionField {
  key: string;
  title: string;
  description?: string;
  type: "string" | "multiselect" | "boolean" | "number" | "integer" | "external" | string;
  required?: boolean;
  hidden?: boolean;
  multiple?: boolean;
  custom?: boolean;
  placeholder?: string;
  format?: string;
  minLength?: number;
  maxLength?: number;
  minimum?: number;
  maximum?: number;
  options?: AttentionOption[];
  default?: unknown;
  when?: AttentionCondition[];
}

export interface AttentionItem {
  id: string;
  native?: string;
  kind: "permission" | "question" | "form";
  session: string;
  project: string;
  workspace: string;
  provider: string;
  epoch: string;
  version: string;
  status: string;
  message?: string;
  call?: string;
  title: string;
  resources: string[];
  saveResources?: string[];
  decisions: string[];
  fields: AttentionField[];
  /** "project" for a request into another registered Project's Workspace, named by boundaryProject (`project-scope-v1`). */
  boundary?: string;
  boundaryProject?: string;
  /** What an MCP server asks, in its own words. */
  prompt?: string;
  /** The Native did not say which session the request is for, and more than one fits. */
  unsure?: boolean;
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
  /** Why a blocked item cannot be sent: "choices" = model or agent mode no longer offered, "scope" = the Project boundary rules could not be confirmed. */
  reason?: string;
}

export type SurfaceTone = "neutral" | "good" | "warn" | "bad" | "info";
export type SurfaceSeverity = "critical" | "high" | "medium" | "low" | "info";

export interface SurfaceWorkflowStep {
  title: string;
  detail?: string;
  status?: "done" | "current" | "running" | "blocked" | "pending";
}

export interface SurfaceTab {
  label: string;
  blocks: SurfaceBlock[];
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

export interface SurfaceDocument {
  kind: "panel" | "table" | "review" | "form";
  layout?: "row" | "column" | "grid";
  title: string;
  fallback: string;
  state?: Record<string, unknown>;
  actions?: SurfaceCardAction[];
  columns?: string[];
  rows?: string[][];
  sections?: { title: string; text: string }[];
  fields?: SurfaceFormField[];
  blocks?: SurfaceBlock[];
}

export interface SurfaceBlock {
  kind:
    | "heading"
    | "text"
    | "markdown"
    | "card"
    | "status"
    | "metric"
    | "badge"
    | "finding"
    | "tool"
    | "workflow"
    | "mermaid"
    | "file"
    | "diff"
    | "code"
    | "progress"
    | "comparison"
    | "bar"
    | "line"
    | "pie"
    | "series"
    | "checklist"
    | "tabs"
    | "details"
    | "grid"
    | "slider"
    | "choice"
    | "toggle"
    | "editable_table"
    | "plan"
    | "decision"
    | "actions";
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
  tone?: SurfaceTone;
  severity?: SurfaceSeverity;
  fix?: string;
  value?: number;
  points?: { label: string; value: number }[];
  items?: { label: string; done: boolean }[];
  labels?: string[];
  unit?: string;
  series?: { label: string; values: number[] }[];
  steps?: SurfaceWorkflowStep[];
  tabs?: SurfaceTab[];
  blocks?: SurfaceBlock[];
  open?: boolean;
  columns?: number;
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
  id: string;
  call?: string;
  session: string;
  message: string;
  kind: string;
  title: string;
  fallback: string;
  state: "pending" | "ready" | "retired";
  created: number;
  version?: string;
  document?: SurfaceDocument;
  /** A form in a slot of its Workspace's or Project's panel, listed in the writer's timeline while it waits. */
  scope?: "workspace" | "project";
  slot?: string;
}

export interface ProjectUsageResponse {
  project: string;
  totals: {
    inputTokens: number;
    outputTokens: number;
    reasoningTokens: number;
    cacheReadTokens: number;
    cacheWriteTokens: number;
    totalTokens: number;
    cost: number;
  };
  sessions: {
    key: string;
    title: string;
    provider: string;
    providerName: string;
    workspace: string;
    model?: string;
    status: string;
    inputTokens: number;
    outputTokens: number;
    reasoningTokens: number;
    cacheReadTokens: number;
    cacheWriteTokens: number;
    totalTokens: number;
    cost: number;
    contextItems: number;
    updated: number;
  }[];
  load: {
    daemonPID: number;
    daemonRSSKiB: number;
    heapAllocKiB: number;
    goroutines: number;
    liveStreams: number;
    replayEvents: number;
    replayBytes: number;
    providers: {
      id: string;
      name: string;
      version: string;
      lifecycle: string;
      pid?: number;
      rssKiB?: number;
      activeSessions: number;
      totalSessions: number;
    }[];
  };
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
  definition?: import("./extensions").McpDefinitionView;
}

export interface ExtensionsResponse {
  online: boolean;
  incomplete?: boolean;
  provider?: string;
  name?: string;
  version?: string;
  management?: { editable: boolean; reason?: string };
  apply?: { pending: boolean };
  mcp: ExtensionItem[];
  skills: ExtensionItem[];
  plugins: ExtensionItem[];
  agents: ExtensionItem[];
  commands: ExtensionItem[];
}

export interface LiveToolUpdate {
  key: string;
  messageID?: string;
  call: string;
  name: string;
  status: string;
  summary?: string;
  output?: string;
  error?: string;
}

/** Global `mcp` event: a Provider's MCP server changed its status or resources. */
export interface McpChangedEvent {
  provider: string;
  server: string;
}

export interface StateSnapshot {
  generation: string;
  /** Current Daemons also identify the snapshot's position on the SSE stream. */
  epoch?: string;
  revision?: number;
  cloneRoot?: string;
  projects: Project[];
  providers: Provider[];
  sessions: Session[];
  /** Capabilities of the Daemon, e.g. "terminal-cwd" (an array of names on the wire). */
  features?: string[];
}
