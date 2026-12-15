// Approvals of content from another Project that the user gave in this page
// (lib/project-boundary.ts). The Daemon refuses a prompt that carries such
// content until the user approves it once; the prompt sent again names the
// approval. They are kept per session until the Daemon would drop them.
import { grantsFor, type TransferApproval } from "../lib/project-boundary";
import { keepsSessionState } from "./session-lifecycle";

/** How long the Daemon keeps an approval (transferLife). */
export const APPROVAL_LIFE_MS = 15 * 60_000;

type Approved = Pick<TransferApproval, "id" | "kind" | "value" | "sourceWorkspace"> & { at: number };

const approved = new Map<string, Approved[]>();

function live(session: string, now: number): Approved[] {
  const list = (approved.get(session) ?? []).filter((a) => now - a.at < APPROVAL_LIFE_MS);
  if (list.length > 0) approved.set(session, list);
  else approved.delete(session);
  return list;
}

/** Notes an approval the user gave on a session's card. */
export function rememberApproval(t: Pick<TransferApproval, "id" | "session" | "kind" | "value" | "sourceWorkspace">, now = Date.now()) {
  const list = live(t.session, now).filter((a) => a.id !== t.id);
  list.push({ id: t.id, kind: t.kind, value: t.value, sourceWorkspace: t.sourceWorkspace, at: now });
  approved.set(t.session, list);
}

/** The approvals a prompt of the session names for its references. */
export function approvedGrants(
  session: string,
  references: readonly { kind: string; value: string; workspace?: string }[],
  now = Date.now(),
): string[] {
  return grantsFor(references, live(session, now));
}

export function hasApprovals(session: string, now = Date.now()): boolean {
  return live(session, now).length > 0;
}

keepsSessionState({ name: "boundary approvals", drop: (key) => void approved.delete(key), sessions: () => approved.keys() });
