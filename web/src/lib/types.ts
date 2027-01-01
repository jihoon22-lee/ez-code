// What the Daemon sends is described by its Go structs: wire.gen.ts is generated
// from them (TestWebTypes in internal/ade). This file is what the app imports. It
// re-exports those types, extends the ones the browser adds to, and keeps by
// hand, at the end, the payloads that have no Go struct yet.
import type * as wire from "./wire.gen";

export type {
  BoundaryCheck,
  BoundaryGrant,
  ExtensionItem,
  ImportCandidate,
  McpDefinitionView,
  MessageTiming,
  MessageUsage,
  ProgressAgent,
  ProgressAgents,
  ProgressAsk,
  ProgressDetail,
  ProgressEvent,
  ProgressPlan,
  ProgressState,
  ProgressSummary,
  ProgressTool,
  Project,
  ProjectAccess,
  ProjectAuto,
  ProjectGrant,
  ProjectGrantTarget,
  ProviderCapabilities,
  ProviderCompatibility,
  ProviderDistribution,
  ProviderFeatureStatus,
  ProviderHealth,
  QueueItem,
  SavedAnswer,
  SavedAnswers,
  SavedGrant,
  Session,
  SessionAttention,
  SessionCompaction,
  SessionRetry,
  SurfaceBlock,
  SurfaceCardAction,
  SurfaceDecisionOption,
  SurfaceDocument,
  SurfaceFormField,
  SurfacePlanStep,
  SurfaceTab,
  SurfaceWorkflowStep,
  ToolLocation,
  Workspace,
} from "./wire.gen";
import type { ExtensionItem, Project, Session, SurfaceBlock } from "./wire.gen";

/**
 * The Daemon also sends the form as A2UI `messages`. The page draws `document`
 * instead, and builds entries of its own without them.
 */
export type GeneratedSurfaceEntry = Omit<wire.GeneratedSurfaceEntry, "messages">;

export type SurfaceTone = NonNullable<SurfaceBlock["tone"]>;
export type SurfaceSeverity = NonNullable<SurfaceBlock["severity"]>;

export interface Provider extends wire.Provider {
  /** Optional in Go only for a State built by hand: a running Daemon manages every Provider it lists. */
  lifecycle: NonNullable<wire.Provider["lifecycle"]>;
}

export interface ConversationPart extends wire.ConversationPart {
  /** Client only: where a text part starts in the merged text of a turn (normalizeMessageParts). */
  start?: number;
}

export interface Message extends wire.Message {
  parts?: ConversationPart[];
  /** Client only: live stream start/first-token timestamps for streaming speed display. */
  liveTiming?: { startedAt?: number; firstTokenAt?: number; firstTextAt?: number };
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

export interface AttentionItem extends Omit<wire.AttentionItem, "fields"> {
  /** The Daemon passes these on as maps (see AttentionField below). */
  fields: AttentionField[];
}

// ---------------------------------------------------------------------------
// By hand: the Daemon builds these as maps, or passes them through, so there is
// no Go struct to generate them from.
// ---------------------------------------------------------------------------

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
  custom?: boolean;
  placeholder?: string;
  format?: string;
  minItems?: number;
  maxItems?: number;
  minLength?: number;
  maxLength?: number;
  minimum?: number;
  maximum?: number;
  options?: AttentionOption[];
  default?: unknown;
  when?: AttentionCondition[];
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
  /** What each session that did something is at. */
  progress?: Record<string, wire.ProgressSummary>;
  /** The Daemon's time, in ms. */
  now?: number;
}
