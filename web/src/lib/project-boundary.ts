// The Project boundary (`project-scope-v1`): the Daemon keeps every session
// to its own Project and asks before anything from another registered
// Project reaches it. This module holds the token, the words and the request
// shapes the attention card, the composer, the session header, the Project
// settings and the Provider manager share. It imports no store or UI.

import { ApiError } from "./api";
import type { MessageKey } from "./i18n";
import type { AttentionItem, BoundaryGrant, Provider } from "./types";

/** The Daemon enforces the Project boundary and serves its routes. */
export const PROJECT_SCOPE_FEATURE = "project-scope-v1";
export const PROJECT_GRANTS_FEATURE = "project-scope-v2";

/** What the sessions of a Project may do with others (project_access.go). */
export function projectAccessPath(project: string): string {
  return `/api/projects/${encodeURIComponent(project)}/access`;
}

/** The lasting grants of before v0.15.0, which keep their scope until they are taken back. */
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
  once: "이번만 허용",
  session: "이 세션에서 허용",
  reject: "거절",
  chip: "경계 허용",
  grantsTitle: "이 세션에서 허용한 Project 경계",
  grantsHelp: "이 세션과 서브에이전트가 다른 Project의 경로를 읽을 수 있게 허용한 범위입니다. 취소하면 다음 접근부터 다시 묻습니다.",
  invalid: "무효",
  revoke: "취소",
  revokeFailed: "경계 허용 취소 실패",
  subagent: "서브에이전트",
  queueRefused: "다른 작업 경로나 세션에서 가져온 참조는 작업 중 대기열에 넣을 수 없습니다.",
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
  pickerCrossing: "허락하지 않은 프로젝트의 내용은 보내기 전에 묻습니다.",
  pickerOther: "다른 프로젝트",
  sessionResult: "세션 결과",
} as const;

/** Whether a permission request has to do with other registered Projects (attention_boundary.go marks it). */
export function isProjectBoundary(item: Pick<AttentionItem, "kind"> & { boundary?: string }): boolean {
  return item.kind === "permission" && item.boundary === "project";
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

/** The session ledger (`GET /api/sessions/{key}/boundary/grants`). */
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
export interface TransferPart {
  bytes?: number;
  included?: number;
  partial?: boolean;
  kind: "file" | "session";
  /** The file's path in its Workspace, or the key of the session whose result it is. */
  value: string;
  sourceWorkspace: string;
  target: string;
  targetName: string;
  sourceName?: string;
}

export interface TransferApproval extends TransferPart {
  id: string;
  session: string;
  preview?: string;
  items?: TransferPart[];
  status: "pending" | "approved" | "rejected" | "changed" | "used";
  created: string;
}

export function transfersPath(sessionKey: string, id?: string): string {
  const base = `/api/sessions/${encodeURIComponent(sessionKey)}/boundary`;
  return id ? `${base}/${encodeURIComponent(id)}` : base;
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

/** A single review covers exactly the displayed materials. */
export function transferParts(t: TransferApproval): TransferPart[] {
  return t.items?.length ? t.items : [t];
}

/** What a message takes along, in one sentence: its key and the values in it. */
export function transferTitle(parts: readonly TransferPart[]) {
  const files = parts.filter((part) => part.kind === "file").length;
  const results = parts.length - files;
  const key: MessageKey = files && results ? "transfer.both" : files ? "transfer.files" : results ? "transfer.results" : "transfer.any";
  return { key, names: Array.from(new Set(parts.map((part) => part.targetName))).join(", "), files, results };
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
