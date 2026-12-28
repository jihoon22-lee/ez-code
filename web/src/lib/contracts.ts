import type { AttentionItem, QueueItem, Session } from "./types";

export interface AttentionReplyBody {
  epoch: string;
  version: string;
  action: string;
  answers?: Record<string, unknown>;
  grantFiles?: boolean;
  grantShell?: boolean;
}

/** The Daemon binds the destination to the version of the displayed card. */
export function buildProjectReply(item: Pick<AttentionItem, "epoch" | "version">, grantFiles: boolean, grantShell: boolean): AttentionReplyBody {
  return { epoch: item.epoch, version: item.version, action: "project", grantFiles, grantShell };
}

export function buildPermissionReply(
  item: Pick<AttentionItem, "epoch" | "version">,
  // "session" only for a request the Daemon marked as a Project boundary.
  action: "once" | "session" | "always" | "reject",
): AttentionReplyBody {
  return {
    epoch: item.epoch,
    version: item.version,
    action,
  };
}

export function buildFormReply(
  item: Pick<AttentionItem, "epoch" | "version">,
  action: "answer" | "reject",
  answers?: Record<string, unknown>,
): AttentionReplyBody {
  if (action === "reject") {
    return { epoch: item.epoch, version: item.version, action: "reject" };
  }
  return {
    epoch: item.epoch,
    version: item.version,
    action: "answer",
    answers: answers ?? {},
  };
}

export function buildQueueMutation(params: {
  id: string;
  session: Pick<Session, "project" | "workspace">;
  epoch: string;
  generation: string;
  action: "add" | "edit" | "remove" | "resume" | "up" | "down";
  text?: string;
  revision?: number;
}) {
  const body: Record<string, unknown> = {
    id: params.id,
    project: params.session.project,
    workspace: params.session.workspace,
    epoch: params.epoch,
    generation: params.generation,
    action: params.action,
  };
  if (params.text !== undefined) body.text = params.text;
  if (params.revision !== undefined) body.revision = params.revision;
  return body;
}

export function parseQueueResponse(raw: unknown): QueueItem[] {
  if (Array.isArray(raw)) return raw as QueueItem[];
  if (raw && typeof raw === "object" && Array.isArray((raw as { items?: unknown }).items)) {
    return (raw as { items: QueueItem[] }).items;
  }
  return [];
}

export function buildNativePromptBody(params: {
  text: string;
  requestId: string;
  session: Pick<Session, "project" | "workspace">;
  epoch: string;
  generation: string;
  attachments?: { name: string; mime: string; data: string }[];
  /**
   * A reference without `workspace` is in the session's own Workspace. One
   * with another Workspace, and a session's result, exist only with a Daemon
   * that announces `project-scope-v1` (the composer offers them only then).
   */
  references?: { kind: "file" | "agent" | "skill" | "command" | "session"; value: string; workspace?: string }[];
  delivery?: "steer";
  /** Approvals of references from another Project (`project-scope-v1`). */
  grants?: string[];
}) {
  const body: Record<string, unknown> = {
    text: params.text,
    requestId: params.requestId,
    project: params.session.project,
    workspace: params.session.workspace,
    epoch: params.epoch,
    generation: params.generation,
  };
  if (params.attachments && params.attachments.length > 0) {
    body.attachments = params.attachments;
  }
  const refs = (params.references ?? []).map((r) => ({
    kind: r.kind,
    value: r.value,
    workspace: r.workspace || params.session.workspace,
  }));
  const grants = params.grants ?? [];
  if (refs.length > 0 || params.delivery || grants.length > 0) {
    const native: Record<string, unknown> = {};
    if (refs.length > 0) native.references = refs;
    if (params.delivery) native.delivery = params.delivery;
    if (grants.length > 0) native.grants = grants;
    body.native = native;
  }
  return body;
}

/**
 * Body of the session controls (`POST …/interrupt`, `…/compact`,
 * `…/background`): the Provider process and the Daemon state the browser saw.
 */
export function buildSessionControlBody(epoch: string, generation: string) {
  return { epoch, generation };
}

export function buildSurfaceAnswerBody(version: string, values: Record<string, string>) {
  return {
    action: "submit" as const,
    version,
    values,
  };
}

/** POST /api/surfaces/{id}/action: a button of a panel, pressed against the version shown, under one request ID. */
export function buildSurfaceActionBody(action: string, version: string, request: string) {
  return { action, version, request };
}

export function buildImportApplyBody(
  provider: string,
  epoch: string,
  items: { directory: string; native?: string }[],
) {
  return {
    provider,
    epoch,
    items: items.map((it) => (it.native ? { directory: it.directory, native: it.native } : { directory: it.directory })),
  };
}
