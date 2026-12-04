import { create } from "zustand";

export type Provider = {
  protocol?: "v1" | "v2";
  management?: "external" | "managed" | "";
  catalogState?: "initializing" | "unavailable" | "ready" | "empty" | "error";
  modelSpeeds?: Record<string, { base: string; id: string; faster: boolean }> | null;
  variants?: Record<string,string[]>;
  id: string;
  name: string;
  version: string;
  agents: string[] | null;
  models: string[] | null;
  health: { api: boolean; stream: boolean; process: boolean };
  demoProfile?: boolean;
  configDirectory?: string;
  configRegistry?: string;
  nativeConfigFile?: string;
  capabilities?: { nativeInputs?: boolean; jobs?: boolean; jobCancellation?: boolean; nativeFirstToken?: boolean; modelSpeed?: boolean; verifiedDistribution?: boolean; reasons?: Record<string,string>; manageSessions?:boolean; scopedReview?: { available: boolean; reason?: string } };
  lifecycle:
    "starting" | "running" | "stopping" | "stopped" | "failed" | "restarting";
  error?: string;
  lastSeen?: number;
  epoch: string;
};
export type Workspace = {
  id: string;
  directory: string;
  host: string;
  previousProject?: string;
};
export type Project = {
  workspaces: Workspace[];
  id: string;
  name: string;
  directory: string;
  repository?: string;
  favorite?: boolean;
  order?: number;
  defaultProvider?: string;
  defaultModel?: string;
  defaultAgent?: string;
};
export type Session = {
 archived?:boolean;
  variant?: string;
  workspace: string;
  attention: { known: boolean; permissions: number; questions: number };
  project: string;
  key: string;
  native: string;
  title: string;
  provider: string;
  agent: string;
  model?: string;
  status: string;
  updated: number;
};
export type Snapshot = {
  features?: string[];
  projects: Project[];
  cloneRoot: string;
  epoch: string;
  revision: number;
  providers: Provider[];
  sessions: Session[];
};
export type ConversationPart = { id: string; kind: string; call?: string; name?: string; status?: string; detail?: string; path?: string; end?: number };
export type Message = { created?:number; parts?: ConversationPart[]; id: string; role: string; text: string; truncated?: boolean; unverified?: boolean };
export function hasWorkspaceRegistry(projects: unknown) {
  return (
    Array.isArray(projects) &&
    projects.every((project) => Array.isArray(project?.workspaces))
  );
}

export function findProject(projects: Project[], id: string) {
  if (!id) return undefined;
  return (
    projects.find((project) => project.id === id) ??
    projects.find((project) =>
      project.workspaces.some((workspace) => workspace.previousProject === id),
    )
  );
}

export function upsert(sessions: Session[], item: Session) {
  return [item, ...sessions.filter((s) => s.key !== item.key)].sort(
    (a, b) => b.updated - a.updated || a.key.localeCompare(b.key),
  );
}
export const useStore = create<{
  features: string[];
  projects: Project[];
  cloneRoot: string;
  providers: Provider[];
  sessions: Session[];
  connected: boolean;
  generation: string;
}>(() => ({
  features: [],
  projects: [],
  cloneRoot: "",
  providers: [],
  sessions: [],
  connected: false,
  generation: "",
}));
export async function api<T>(
  path: string,
  body?: unknown,
  signal?: AbortSignal,
  method = body === undefined ? "GET" : "POST",
): Promise<T> {
  const r = await fetch(path, {
    method,
    headers: body === undefined ? {} : { "Content-Type": "application/json" },
    body: body === undefined ? undefined : JSON.stringify(body),
    signal,
  });
  if (!r.ok) {
    const e = new Error((await r.text()).trim() || "요청에 실패했습니다.");
    Object.assign(e, { status: r.status });
    throw e;
  }
  return r.headers.get("content-type")?.includes("application/json")
    ? r.json()
    : (undefined as T);
}
export const statusText = (s: string) =>
  ({
    idle: "대기",
    busy: "실행 중",
    running: "실행 중",
    succeeded: "완료",
    interrupted: "중단",
    failed: "실패",
    retry: "재시도 중",
  })[s] ?? "확인 중";
export const running = (s: string) => ["busy", "running", "retry"].includes(s);

export function scopedReviewAvailable(provider?: Provider) {
  return provider?.capabilities?.scopedReview?.available === true;
}

export function providerOnline(provider?: Provider): provider is Provider & {
  lifecycle: "running";
  health: { api: true };
} {
  return provider?.lifecycle === "running" && provider.health.api;
}

export function sessionOptionsAvailable(session: Session, provider: Provider) {
  const models = provider.models ?? [];
  const agents = provider.agents ?? [];
  return (
    models.length > 0 &&
    agents.length > 0 &&
    (!session.model || models.includes(session.model)) &&
    (!session.agent || agents.includes(session.agent))
  );
}

export function sessionConnection(
  state: Pick<
    ReturnType<typeof useStore.getState>,
    "sessions" | "providers" | "generation"
  >,
  key: string,
) {
  const session = state.sessions.find((item) => item.key === key);
  const provider = state.providers.find(
    (item) => item.id === session?.provider,
  );
  return providerOnline(provider)
    ? `${state.generation}:${provider.epoch}:${key}`
    : "";
}

export function sessionStatus(session: Session, providers: Provider[]) {
  return observedSessionStatus(session, providers.find((p) => p.id === session.provider));
}

export function observedSessionStatus(session: Session, provider?: Provider) {
  if (!providerOnline(provider)) return "offline";
  if (session.status === "busy") return "running";
  return Object.hasOwn(statusOptions, session.status) ? session.status : "unknown";
}
export const statusOptions: Record<string, string> = {
  running: "실행 중",
  idle: "대기",
  retry: "재시도 중",
  succeeded: "완료",
  interrupted: "중단",
  failed: "실패",
  offline: "오프라인",
  unknown: "확인 중",
};
export function filterSessions(
  sessions: Session[],
  projectByID: Map<string, Project>,
  providerByID: Map<string, Provider>,
  project: string,
  status: string,
  query: string,
) {
  const needle = query.trim().toLowerCase();
  if (!project && !status && !needle) return sessions;
  return sessions.filter((session) =>
    (!project || project === session.project) &&
    (!status || observedSessionStatus(session, providerByID.get(session.provider)) === status) &&
    (!needle || [
      session.title, session.native, session.provider, projectByID.get(session.project)?.name,
    ].join(" ").toLowerCase().includes(needle)),
  );
}
