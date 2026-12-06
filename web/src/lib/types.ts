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
  workspaces: Workspace[];
}

export interface ProviderHealth {
  process?: boolean;
  api?: boolean;
  events?: boolean;
  eventsError?: string;
}

export interface ProviderCapabilities {
  nativeInputs?: boolean;
  jobs?: boolean;
  jobCancellation?: boolean;
  nativeFirstToken?: boolean;
  modelSpeed?: boolean;
  manageSessions?: boolean;
  verifiedDistribution?: boolean;
  scopedReview?: {
    available: boolean;
    mode?: string;
    operations?: string[];
    reason?: string;
  };
  reasons?: Record<string, string>;
}

export interface Provider {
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
  allowEnv?: string[];
  inheritPath?: boolean;
  enableProjectConfig?: boolean;
  demoProfile?: boolean;
  defaultModel?: string;
  lifecycle: "running" | "starting" | "restarting" | "stopping" | "stopped" | "failed";
  error?: string;
  lastSeen?: number;
  pid?: number;
  epoch: string;
  models: string[];
  agents: string[];
  variants?: Record<string, string[]>;
  modelSpeeds?: Record<string, { base: string; id: string; faster: boolean }>;
  health: ProviderHealth;
  capabilities?: ProviderCapabilities;
  catalogState?: string;
}

export interface SessionAttention {
  known: boolean;
  permissions: number;
  questions: number;
}

export interface Session {
  key: string;
  native: string;
  provider: string;
  project: string;
  workspace: string;
  title: string;
  status: string;
  model?: string;
  agent?: string;
  variant?: string;
  updated: number;
  archived?: boolean;
  offline?: boolean;
  attention: SessionAttention;
}

export interface ConversationPart {
  id: string;
  kind: string;
  call?: string;
  name?: string;
  title?: string;
  status?: string;
  detail?: string;
  path?: string;
  input?: Record<string, unknown>;
  output?: string;
  error?: string;
  diff?: string;
  durationMs?: number;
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

export interface Message {
  id: string;
  role: "user" | "assistant" | "event" | "workflow";
  text: string;
  created?: number;
  model?: string;
  finish?: string;
  usage?: MessageUsage;
  truncated?: boolean;
  unverified?: boolean;
  parts?: ConversationPart[];
}

export interface AttentionOption {
  label: string;
  description?: string;
  value?: string;
}

export interface AttentionField {
  id: string;
  label: string;
  description?: string;
  type: string;
  required?: boolean;
  multiple?: boolean;
  custom?: boolean;
  options?: AttentionOption[];
  default?: unknown;
  visibleWhen?: Record<string, unknown>;
}

export interface AttentionItem {
  id: string;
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
  title?: string;
  description?: string;
  permission?: string;
  patterns?: string[];
  alwaysScope?: string;
  externalUrl?: string;
  fields?: AttentionField[];
  created?: number;
}

export interface SurfaceDocument {
  kind: "panel" | "table" | "review" | "form";
  layout?: "row" | "column";
  title: string;
  fallback: string;
  columns?: string[];
  rows?: string[][];
  sections?: { title: string; text: string }[];
  fields?: { id: string; label: string; type?: string; options?: string[] }[];
  blocks?: SurfaceBlock[];
}

export interface SurfaceBlock {
  kind: "text" | "metric" | "checklist" | "chart" | "table" | "reference";
  title?: string;
  text?: string;
  value?: string;
  unit?: string;
  delta?: string;
  items?: { label: string; done?: boolean; note?: string }[];
  chartType?: "bar" | "line";
  labels?: string[];
  series?: { name: string; values: number[]; unit?: string }[];
  columns?: string[];
  rows?: string[][];
  path?: string;
  diff?: boolean;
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
  name: string;
  description?: string;
  status?: string;
  source?: string;
}

export interface ExtensionsResponse {
  online: boolean;
  provider?: string;
  name?: string;
  version?: string;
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

export interface StateSnapshot {
  generation: string;
  cloneRoot?: string;
  projects: Project[];
  providers: Provider[];
  sessions: Session[];
  features?: Record<string, boolean>;
}
