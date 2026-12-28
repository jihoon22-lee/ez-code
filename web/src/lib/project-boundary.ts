// The Project boundary (`project-scope-v1`): the Daemon keeps every session
// to its own Project and asks before anything from another registered
// Project reaches it. This module holds the token, the words and the request
// shapes the attention card, the composer, the session header, the Project
// settings and the Provider manager share. It imports no store or UI.

import { ApiError } from "./api";
import type { AttentionItem, Provider } from "./types";

/** The Daemon enforces the Project boundary and serves its routes. */
export const PROJECT_SCOPE_FEATURE = "project-scope-v1";
export const PROJECT_GRANTS_FEATURE = "project-scope-v2";

export function projectGrantsPath(project: string): string {
  return `/api/projects/${encodeURIComponent(project)}/boundary/grants`;
}
/** A prompt carried something from another Project without an approval; the approval's ID is in `Ez-Approval`. */
export const PROJECT_BOUNDARY_CODE = "project-boundary";
/** The Daemon could not confirm the session's boundary rules and sent nothing. */
export const PROJECT_SCOPE_UNVERIFIED_CODE = "project-scope-unverified";

export function hasProjectScope(features: readonly string[]): boolean {
  return features.includes(PROJECT_SCOPE_FEATURE);
}

export const BOUNDARY_TERMS = {
  badge: "Project 경계",
  once: "이번만 허용",
  session: "이 세션에서 허용",
  project: "이 프로젝트에서 계속 허용…",
  projects: "프로젝트 간 접근 권한",
  files: "파일 읽기·쓰기",
  shell: "셸 명령",
  reject: "거절",
  wide: "요청한 범위가 넓어 이 세션 전체에는 허용할 수 없습니다. 이번만 허용하거나 거절하세요.",
  everywhere: "요청한 범위가 모든 경로를 포함합니다.",
  chip: "경계 허용",
  grantsTitle: "이 세션에서 허용한 Project 경계",
  grantsHelp: "이 세션과 서브에이전트가 다른 Project의 경로를 읽을 수 있게 허용한 범위입니다. 취소하면 다음 접근부터 다시 묻습니다.",
  grantsEmpty: "허용한 경계가 없습니다.",
  invalid: "무효",
  revoke: "취소",
  revokeFailed: "경계 허용 취소 실패",
  subagent: "서브에이전트",
  transferTitle: "다른 Project의 내용 전달",
  transferApproved: "허용했습니다. 메시지를 다시 보내면 함께 전달됩니다.",
  transferFailed: "응답 전송 실패",
  queueRefused: "다른 작업 경로나 세션에서 가져온 참조는 작업 중 대기열에 넣을 수 없습니다. 즉시 전달(Steer)로 보내거나 완료 후 전송하세요.",
  scopeRow: "Project 경계",
  scopeApplied: "적용",
  scopeUnverified: "확인 안 됨",
  scopeOpen: "저장된 허용으로 열림",
  savedTitle: "다른 Project를 열어 둔 ‘항상 허용’",
  savedHelp: "OpenCode에 저장된 ‘항상 허용’이 다른 Project의 경로를 묻지 않고 열어 둡니다. 취소하면 다음 접근부터 다시 묻습니다.",
  savedRemovedTitle: "자동으로 지운 ‘항상 허용’",
  savedRemovedHelp: "ez-code가 관리하는 Provider에서 다른 Project의 경로를 열어 두던 ‘항상 허용’을 찾아 지웠습니다.",
  savedRevokeFailed: "‘항상 허용’ 취소 실패",
  savedReadFailed: "저장된 ‘항상 허용’을 읽지 못했습니다.",
  pickerTitle: "다른 작업 경로·세션에서 참조",
  pickerButton: "다른 작업 경로·세션의 내용 참조",
  pickerFiles: "파일",
  pickerSessions: "세션 결과",
  pickerWorkspace: "작업 경로",
  pickerSearch: "파일 이름 검색…",
  pickerSessionSearch: "세션 제목 검색…",
  pickerNoFiles: "찾은 파일이 없습니다.",
  pickerNoSessions: "참조할 수 있는 세션이 없습니다.",
  pickerNoWorkspaces: "참조할 수 있는 다른 작업 경로가 없습니다.",
  pickerCrossing: "다른 Project의 내용은 보내기 전에 허락을 받습니다.",
  sessionResult: "세션 결과",
} as const;

/** The approval card's sentence for a request into another Project's Workspace. */
export function boundaryMessage(project: string): string {
  if (!project) return "접근할 프로젝트를 확인할 수 없습니다. 요청에 포함된 경로를 확인하세요.";
  return `다른 Project ‘${project || "알 수 없음"}’의 경로에 접근하려고 합니다. 허용하면 그 내용이 이 세션의 모델로 전달됩니다.`;
}

/** Whether a permission request reaches into another registered Project (a Daemon with the token marks it). */
export function isProjectBoundary(item: Pick<AttentionItem, "kind"> & { boundary?: string }): boolean {
  return item.kind === "permission" && item.boundary === "project";
}

// Whether a requested pattern names no folder of its own ("*", or one that
// starts with a wildcard), so it reaches every path, other Projects included.
export function reachesEverywhere(resources: readonly string[]): boolean {
  return resources.some((r) => {
    const literal = r.split(/[*?]/, 1)[0] ?? "";
    return !literal.startsWith("/") || literal.replace(/\/+$/, "") === "";
  });
}

/** A Provider's `projectScope` capability as its card shows it; null from a Daemon without it. */
export interface ProjectScopeView {
  state: "applied" | "unverified" | "open";
  label: string;
  reason?: string;
}

export function projectScopeView(provider: Pick<Provider, "capabilities">): ProjectScopeView | null {
  const caps = provider.capabilities;
  // A state this page does not know is left out rather than guessed at.
  const state: unknown = caps?.projectScope;
  if (state !== "applied" && state !== "unverified" && state !== "open") return null;
  const reason = caps?.reasons?.projectScope || undefined;
  const label = state === "applied" ? BOUNDARY_TERMS.scopeApplied : state === "open" ? BOUNDARY_TERMS.scopeOpen : BOUNDARY_TERMS.scopeUnverified;
  return { state, label, reason };
}

/** A grant of the session ledger (`GET /api/sessions/{key}/boundary/grants`). */
export interface BoundaryGrant {
  id: string;
  /** The root session the grant belongs to. */
  session: string;
  /** The session whose request it answered (the root or one of its subagents). */
  origin: string;
  project: string;
  workspace: string;
  /** The other Project the pattern opens, and its name. */
  target: string;
  targetName: string;
  pattern: string;
  created: number;
  /** Why the grant no longer applies, after the Projects changed under it. */
  invalid?: string;
  originTitle?: string;
}

export interface BoundaryGrants {
  session: string;
  limit: number;
  grants: BoundaryGrant[];
}

export function grantsPath(sessionKey: string): string {
  return `/api/sessions/${encodeURIComponent(sessionKey)}/boundary/grants`;
}

/** The grants that still apply; the chip counts these. */
export function activeGrants(grants: readonly BoundaryGrant[]): BoundaryGrant[] {
  return grants.filter((g) => !g.invalid);
}

/** A pending or answered approval of content from another Project (`GET /api/sessions/{key}/boundary`). */
export interface TransferApproval {
  id: string;
  session: string;
  kind: "file" | "session";
  /** The file's path in its Workspace, or the key of the session whose result it is. */
  value: string;
  sourceWorkspace: string;
  target: string;
  targetName: string;
  sourceName?: string;
  status: "pending" | "approved" | "rejected" | "used";
  created: string;
}

export function transfersPath(sessionKey: string, id?: string): string {
  const base = `/api/sessions/${encodeURIComponent(sessionKey)}/boundary`;
  return id ? `${base}/${encodeURIComponent(id)}` : base;
}

export function transferMessage(t: Pick<TransferApproval, "kind" | "value" | "targetName" | "sourceName">): string {
  const what = t.kind === "session" ? `세션 ‘${t.sourceName || t.value}’ 결과를` : `파일 ‘${t.value}’ 내용을`;
  return `다른 Project ‘${t.targetName}’의 ${what} 이 세션으로 보내려고 합니다. 허용하면 그 내용이 이 세션의 모델로 전달됩니다.`;
}

/** The approval a refused prompt needs, or "" for any other failure. */
export function transferApprovalOf(err: unknown): string {
  if (err instanceof ApiError && err.code === PROJECT_BOUNDARY_CODE) return err.approval ?? "";
  return "";
}

/**
 * Whether the composer offers references to other Workspaces' files and to
 * session results: only with the token (an older Daemon refuses them), from
 * a Provider whose sessions the Daemon manages (it reads them there), and
 * not in a read-only review.
 */
export function offersCrossReferences(
  features: readonly string[],
  provider: Pick<Provider, "capabilities"> | undefined,
  session: { readOnlyReview?: boolean },
): boolean {
  return hasProjectScope(features) && Boolean(provider?.capabilities?.manageSessions) && !session.readOnlyReview;
}

/** A composer reference to another Workspace's file or to a session's result. */
export interface CrossReference {
  kind: "file" | "session";
  value: string;
  workspace: string;
}

/** The most grants one prompt may name (the Daemon refuses more). */
export const GRANTS_PER_PROMPT = 8;

/**
 * The approved approvals that cover these references, for the prompt that
 * carries them. Each approval is for one reference of one session.
 */
export function grantsFor(
  references: readonly { kind: string; value: string; workspace?: string }[],
  approved: readonly Pick<TransferApproval, "id" | "kind" | "value" | "sourceWorkspace">[],
): string[] {
  const out: string[] = [];
  for (const ref of references) {
    if (ref.kind !== "file" && ref.kind !== "session") continue;
    const match = approved.find((a) => a.kind === ref.kind && a.value === ref.value && a.sourceWorkspace === ref.workspace && !out.includes(a.id));
    if (match) out.push(match.id);
  }
  return out.slice(0, GRANTS_PER_PROMPT);
}

/** A saved OpenCode grant that opens another Project (`GET /api/boundary/saved`). */
export interface SavedGrant {
  id: string;
  provider: string;
  /** Where it was found: the sessions of that Workspace are the ones it opens the boundary for. */
  project: string;
  workspace: string;
  action: string;
  resource: string;
  /** The names of the other Projects it opens. */
  opens: string[];
  found: number;
  removed?: number;
}

export interface SavedGrants {
  open: SavedGrant[];
  removed: SavedGrant[];
}

export const SAVED_GRANTS_PATH = "/api/boundary/saved";

export function savedGrantPath(g: Pick<SavedGrant, "provider" | "id">): string {
  return `${SAVED_GRANTS_PATH}/${encodeURIComponent(g.provider)}/${encodeURIComponent(g.id)}`;
}

/** What a saved grant opens, in one line. */
export function savedGrantLine(g: Pick<SavedGrant, "opens">): string {
  return g.opens.length > 0 ? `다른 Project ${g.opens.map((n) => `‘${n}’`).join(", ")}을(를) 묻지 않고 엽니다.` : "";
}
