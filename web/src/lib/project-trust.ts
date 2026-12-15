// The repository-config trust feature: the token, the question it asks and the
// request bodies that carry the answer. Kept small and free of store or UI
// imports so the dialogs, the new-session screen and the settings can share it
// without growing the main bundle.

import { ApiError } from "./api";
import type { Project, Provider } from "./types";

/** The Daemon keeps a per-Project answer about the repository's own OpenCode config. */
export const PROJECT_TRUST_FEATURE = "project-trust-v1";
/**
 * The Daemon tells a trust that came over from before the question
 * (`configTrustCarried`) and the Providers it covers (`configTrustCarrier`).
 */
export const PROJECT_TRUST_CARRY_FEATURE = "project-trust-carry-v1";

/** The refusal of a request that needs a config-reading Provider in an untrusted Project. */
export const PROJECT_UNTRUSTED_CODE = "project-untrusted";
/** The refusal of a path that is too wide to register without a confirmation. */
export const PROJECT_PATH_WIDE_CODE = "project-path-wide";

export const TRUST_ANSWER_LABEL = "이 저장소의 OpenCode 설정을 신뢰합니다";
export const TRUST_ANSWER_HELP =
  "신뢰하면 등록하는 즉시 저장소의 .opencode 플러그인과 MCP 명령이 이 계정 권한으로 실행되고, 저장소의 권한 규칙에 따라 승인 요청 없이 진행되는 작업이 생길 수 있습니다.";
export const TRUST_ANSWER_LATER =
  "선택하지 않아도 프로젝트는 등록되지만, 프로젝트 설정에서 신뢰하기 전까지 OpenCode 세션을 시작할 수 없습니다.";
export const TRUST_ANSWER_LATER_IMPORT =
  "선택하지 않으면 기존 세션은 가져올 수 없습니다. 프로젝트 폴더는 등록되지만, 프로젝트 설정에서 신뢰하기 전까지 OpenCode 세션을 시작할 수 없습니다.";
export const TRUST_NOTICE_TITLE = "이 저장소의 OpenCode 설정을 아직 신뢰하지 않았습니다";
export const TRUST_NOTICE_BODY =
  "신뢰하면 저장소의 .opencode 플러그인과 MCP 명령이 이 계정 권한으로 실행되고, 저장소의 권한 규칙이 적용됩니다. 신뢰하기 전에는 OpenCode 세션을 시작할 수 없습니다.";
export const TRUST_CARRIED_TITLE = "이 Provider로는 이 저장소의 OpenCode 설정을 아직 확인하지 않았습니다";
export const TRUST_CARRIED_BODY =
  "이전 버전에서 신뢰한 저장소지만, 이 Provider는 그 설정을 아직 읽은 적이 없습니다. 신뢰를 확인하면 저장소의 .opencode 플러그인과 MCP 명령이 이 계정 권한으로 실행되고, 저장소의 권한 규칙이 적용됩니다.";
export const TRUST_ACCEPT_LABEL = "저장소 설정 신뢰";
export const TRUSTED_LINE = "이 저장소의 OpenCode 설정을 신뢰합니다. 신뢰를 거두려면 프로젝트 등록을 해제하세요.";
export const WIDE_CONFIRM_LABEL = "그대로 등록";
export const WIDE_CONFIRM_ADD_LABEL = "그대로 추가";
export const WIDE_CONFIRM_IMPORT_LABEL = "그대로 가져오기";

export function hasProjectTrust(features: readonly string[]): boolean {
  return features.includes(PROJECT_TRUST_FEATURE);
}

/** True when the Provider reads a repository's own config, which only `enableProjectConfig: false` turns off. */
export function readsProjectConfig(provider: Pick<Provider, "enableProjectConfig">): boolean {
  return provider.enableProjectConfig !== false;
}

/**
 * Whether the Project still waits for the answer. An older Daemon sends no
 * `configTrusted` and no token, and then nothing is asked. A Project whose
 * Providers all skip project config has nothing to trust either. A trust
 * that came over from before the question covers only the Providers that
 * read the config then, so it is asked about for any other.
 */
export function needsProjectTrust(
  features: readonly string[],
  project: Pick<Project, "configTrusted" | "configTrustCarried"> | undefined,
  providers: readonly Pick<Provider, "enableProjectConfig" | "configTrustCarrier">[],
): boolean {
  if (!project || !hasProjectTrust(features)) return false;
  if (project.configTrusted === false) return providers.some(readsProjectConfig);
  if (project.configTrusted !== true || project.configTrustCarried !== true) return false;
  if (!features.includes(PROJECT_TRUST_CARRY_FEATURE)) return false;
  return providers.some((provider) => readsProjectConfig(provider) && provider.configTrustCarrier !== true);
}

/** Whether the Project has the answer, as far as this Daemon says. */
export function projectTrusted(features: readonly string[], project: Pick<Project, "configTrusted"> | undefined): boolean {
  return Boolean(project) && hasProjectTrust(features) && project?.configTrusted === true;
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
