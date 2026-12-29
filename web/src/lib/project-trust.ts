// The repository-config trust feature: the token, the question it asks and the
// request bodies that carry the answer. Kept small and free of store or UI
// imports so the dialogs, the new-session screen and the settings can share it
// without growing the main bundle.

import { ApiError } from "./api";
import { CLAUDE_CODE } from "./provider-protocols";
import type { Project, Provider } from "./types";

/** The Daemon keeps a per-Project answer about the repository's own agent config. */
export const PROJECT_TRUST_FEATURE = "project-trust-v1";
export const REGISTRATION_CONTROLS = "registration-controls-v1";
/**
 * The Daemon tells a trust that came over from before the question
 * (`configTrustCarried`) and the Providers it covers (`configTrustCarrier`).
 */
export const PROJECT_TRUST_CARRY_FEATURE = "project-trust-carry-v1";

/** The refusal of a request that needs a config-reading Provider in an untrusted Project. */
export const PROJECT_UNTRUSTED_CODE = "project-untrusted";
/** The refusal of a path that is too wide to register without a confirmation. */
export const PROJECT_PATH_WIDE_CODE = "project-path-wide";

export const TRUST_ANSWER_LABEL = "이 저장소의 에이전트 설정을 신뢰합니다";
export const TRUST_ANSWER_HELP =
  "신뢰하면 등록하는 즉시 저장소에 든 플러그인과 MCP 명령(.opencode 등)이 이 계정 권한으로 실행되고, 저장소의 권한 규칙에 따라 승인 요청 없이 진행되는 작업이 생길 수 있습니다.";
export const TRUST_ANSWER_LATER =
  "선택하지 않아도 프로젝트는 등록되지만, 프로젝트 설정에서 신뢰하기 전까지 저장소 설정을 읽는 에이전트의 세션은 시작할 수 없습니다.";
export const TRUST_ANSWER_LATER_IMPORT =
  "선택하지 않으면 기존 세션은 가져올 수 없습니다. 프로젝트 폴더는 등록되지만, 프로젝트 설정에서 신뢰하기 전까지 저장소 설정을 읽는 에이전트의 세션은 시작할 수 없습니다.";
export const TRUST_NOTICE_TITLE = "이 저장소의 에이전트 설정을 아직 신뢰하지 않았습니다";
export const TRUST_NOTICE_BODY =
  "신뢰하면 저장소에 든 플러그인과 MCP 명령(.opencode 등)이 이 계정 권한으로 실행되고, 저장소의 권한 규칙이 적용됩니다. 신뢰하기 전에는 저장소 설정을 읽는 에이전트의 세션을 시작할 수 없습니다.";
export const TRUST_CLAUDE_TITLE = "이 저장소의 Claude Code 설정을 아직 신뢰하지 않았습니다";
export const TRUST_CLAUDE_BODY =
  "신뢰하면 Claude Code가 이 폴더와 상위 폴더의 .claude/settings.json, .claude/settings.local.json, .mcp.json을 따릅니다. 여기에 적힌 Hook과 MCP 서버는 첫 메시지를 보내기 전부터 이 계정 권한으로 실행됩니다. 권한 모드, 허용 규칙, 저장소의 에이전트와 스킬에 따라 승인 요청 없이 진행되는 작업이 생길 수 있습니다. 신뢰하기 전에는 이 저장소에서 Claude Code 세션을 시작할 수 없습니다.";
export const TRUST_CARRIED_TITLE = "이 Provider로는 이 저장소의 에이전트 설정을 아직 확인하지 않았습니다";
export const TRUST_CARRIED_BODY =
  "이전 버전에서 신뢰한 저장소지만, 이 Provider는 그 설정을 아직 읽은 적이 없습니다. 신뢰를 확인하면 저장소에 든 플러그인과 MCP 명령(.opencode 등)이 이 계정 권한으로 실행되고, 저장소의 권한 규칙이 적용됩니다.";
export const TRUST_ACCEPT_LABEL = "저장소 설정 신뢰";
export const WIDE_CONFIRM_LABEL = "그대로 등록";
export const WIDE_CONFIRM_ADD_LABEL = "그대로 추가";
export const WIDE_CONFIRM_IMPORT_LABEL = "그대로 가져오기";

export function hasProjectTrust(features: readonly string[]): boolean {
  return features.includes(PROJECT_TRUST_FEATURE);
}

/**
 * What the user is asked about. Claude Code runs hooks and servers the usual
 * question does not name, so it has an answer of its own.
 */
export type TrustQuestion = "repository" | "claude";

type AsksFor = Pick<Provider, "enableProjectConfig" | "configTrustCarrier"> & Partial<Pick<Provider, "protocol">>;

/** True when the usual question is about the Provider: it reads a repository's own config, which only `enableProjectConfig: false` turns off. */
export function readsProjectConfig(provider: AsksFor): boolean {
  return provider.enableProjectConfig !== false && provider.protocol !== CLAUDE_CODE;
}

/** The questions about the Project that these Providers still wait for. */
export function pendingTrust(
  features: readonly string[],
  project: Pick<Project, "configTrusted" | "configTrustCarried" | "configTrustClaude"> | undefined,
  providers: readonly AsksFor[],
): TrustQuestion[] {
  const due: TrustQuestion[] = [];
  if (repositoryTrustDue(features, project, providers)) due.push("repository");
  if (project && project.configTrustClaude !== true && providers.some((p) => p.protocol === CLAUDE_CODE)) due.push("claude");
  return due;
}

/**
 * Whether the Project still waits for the usual answer. An older Daemon sends no
 * `configTrusted` and no token, and then nothing is asked. A Project whose
 * Providers all skip project config has nothing to trust either. A trust
 * that came over from before the question covers only the Providers that
 * read the config then, so it is asked about for any other.
 */
function repositoryTrustDue(
  features: readonly string[],
  project: Pick<Project, "configTrusted" | "configTrustCarried"> | undefined,
  providers: readonly AsksFor[],
): boolean {
  if (!project || !hasProjectTrust(features)) return false;
  if (project.configTrusted === false) return providers.some(readsProjectConfig);
  if (project.configTrusted !== true || project.configTrustCarried !== true) return false;
  if (!features.includes(PROJECT_TRUST_CARRY_FEATURE)) return false;
  return providers.some((provider) => readsProjectConfig(provider) && provider.configTrustCarrier !== true);
}

/** What the user has trusted of the Project, and how to take it back; "" for nothing. */
export function trustedLine(features: readonly string[], project: Pick<Project, "configTrusted" | "configTrustClaude"> | undefined): string {
  const what = [
    hasProjectTrust(features) && project?.configTrusted === true && "에이전트 설정",
    project?.configTrustClaude === true && "Claude Code 설정",
  ].filter(Boolean);
  if (!what.length) return "";
  const how = features.includes(REGISTRATION_CONTROLS) ? "" : " 신뢰를 거두려면 프로젝트 등록을 해제하세요.";
  return `이 저장소의 ${what.join("과 ")}을 신뢰합니다.${how}`;
}

export interface TrustAnswer {
  /** The registration checkbox; left out where the route does not take it. */
  trust?: boolean;
  /** Set after the Daemon called the path wide and the user confirmed it. */
  confirmWide?: boolean;
}

/**
 * Adds the answer to a request body, but only for a Daemon with the token: an
 * older one refuses unknown fields, so without it the body stays as it was.
 * `confirmWide` is sent only when it is true.
 */
export function withTrustAnswer<T extends object>(
  features: readonly string[],
  body: T,
  answer: TrustAnswer,
): T & TrustAnswer {
  if (!hasProjectTrust(features)) return body;
  const out: T & TrustAnswer = { ...body };
  if (answer.trust !== undefined) out.trust = answer.trust;
  if (answer.confirmWide) out.confirmWide = true;
  return out;
}

export type RegistrationTab = "local" | "new" | "github";

export interface RegistrationFields {
  directory: string;
  repository: string;
  useGitHubLogin: boolean;
  githubHost?: string;
}

/**
 * The request the registration dialog sends for a tab. `/api/projects/new`
 * takes `trust` but not `confirmWide`, so that field is dropped there.
 */
export function registrationRequest(
  tab: RegistrationTab,
  fields: RegistrationFields,
  answer: TrustAnswer,
  features: readonly string[],
): { endpoint: string; body: Record<string, unknown> } {
  const endpoint = tab === "new" ? "/api/projects/new" : "/api/projects";
  const base: Record<string, unknown> =
    tab === "github"
      ? { repository: fields.repository.trim(), useGitHubLogin: fields.useGitHubLogin }
      : { directory: fields.directory.trim() };
  if (tab === "github" && fields.githubHost && features.includes("github-hosts-v1")) base.githubHost = fields.githubHost;
  const scoped = tab === "new" ? { trust: answer.trust } : answer;
  return { endpoint, body: withTrustAnswer(features, base, scoped) };
}

/** Whether the route can be asked again with `confirmWide`. */
export function wideConfirmable(tab: RegistrationTab | "import" | "worktree"): boolean {
  return tab !== "new";
}

/**
 * The Daemon's sentence when it called the path wide, so the caller can turn
 * the submit into an explicit confirmation; "" for any other failure. Without
 * the token `confirmWide` cannot be sent, so there is nothing to confirm.
 */
export function wideRefusal(features: readonly string[], err: unknown): string {
  if (!hasProjectTrust(features)) return "";
  if (err instanceof ApiError && err.status === 409 && err.code === PROJECT_PATH_WIDE_CODE) return err.message;
  return "";
}

/** The daemon checks the selected workspace and every registered parent
 * folder. Match path components, never a sibling with the same prefix. */
export function blockingTrust(
  features: readonly string[], projects: readonly Project[], project: Project | undefined,
  workspace: string | undefined, provider: Provider | undefined,
) {
  if (!project || !provider) return;
  const own = pendingTrust(features, project, [provider])[0];
  if (own) return { project, question: own };
  const directory = project.workspaces.find((w) => w.id === workspace)?.directory;
  if (!directory?.startsWith("/") || !features.includes(REGISTRATION_CONTROLS)) return;
  let parent: { project: Project; question: TrustQuestion; above: { path: string; provider: string; alternative: boolean } } | undefined;
  for (const candidate of projects) {
    if (candidate.id === project.id) continue;
    const question = pendingTrust(features, candidate, [provider])[0];
    if (!question) continue;
    for (const w of candidate.workspaces) {
      const path = w.directory.replace(/\/+$/, "") || "/";
      if (directory.startsWith(path === "/" ? "/" : path + "/") && (!parent || path.length > parent.above.path.length)) {
        parent = { project: candidate, question, above: { path, provider: provider.name, alternative: provider.protocol === "v2" } };
      }
    }
  }
  return parent;
}
