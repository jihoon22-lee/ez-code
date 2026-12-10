// Native session controls: compacting a conversation on request and moving
// the tool that blocks a run to the background. The Daemon announces each
// with a feature token; an older Daemon has neither route, and then neither
// control is shown at all. Whether a Provider can do them is its capability
// (`compaction`, `backgroundTools`), with the reason when it cannot.

import { create } from "zustand";
import { useAppStore } from "../store/app-store";
import { toast } from "../store/toast-store";
import { api, ApiError } from "./api";
import { buildSessionControlBody } from "./contracts";
import { hasBackground, hasCompaction, SESSION_CONTROL_TERMS } from "./session-control-features";
import type { Provider, Session } from "./types";
import { isRunningStatus } from "./utils";

export {
  BACKGROUND_FEATURE,
  COMPACT_FEATURE,
  hasBackground,
  hasCompaction,
  SESSION_CONTROL_TERMS,
} from "./session-control-features";

/**
 * Why the session's conversation cannot be compacted now, or undefined when
 * it can. Mirrors the Daemon's refusals. A manual compaction is a run of its
 * own, so a compaction in progress is named before the run it makes.
 */
export function compactionBlock(session: Session, provider: Provider | undefined): string | undefined {
  if (provider?.capabilities?.compaction !== true) {
    return provider?.capabilities?.reasons?.compaction || SESSION_CONTROL_TERMS.compactUnavailable;
  }
  if (session.offline) return SESSION_CONTROL_TERMS.offline;
  if (session.compaction?.state === "running") return SESSION_CONTROL_TERMS.compactBusy;
  if (isRunningStatus(session.status)) return SESSION_CONTROL_TERMS.compactRunning;
  return undefined;
}

/** The "대화 압축" entry of a session menu. */
export interface CompactionMenuState {
  /** The Daemon has the route; without it the menus have no entry. */
  offered: boolean;
  /** Why the entry is disabled. */
  reason?: string;
}

/** State of the "대화 압축" entry, read from the store when a menu opens. */
export function compactionMenuState(sessionKey: string): CompactionMenuState {
  const { features, providers, sessionsByKey } = useAppStore.getState();
  const session = sessionsByKey[sessionKey];
  if (!hasCompaction(features) || !session) return { offered: false };
  return { offered: true, reason: compactionBlock(session, providers.find((p) => p.id === session.provider)) };
}

/**
 * Whether the running shell tools of the session offer "백그라운드로 전환":
 * the Daemon has the route, the Provider can, and the session runs.
 */
export function backgroundOffered(features: readonly string[], provider: Provider | undefined, session: Session): boolean {
  return hasBackground(features) && provider?.capabilities?.backgroundTools === true && isRunningStatus(session.status) && !session.offline;
}

function controlBody(session: Session) {
  const { providers, generation } = useAppStore.getState();
  return buildSessionControlBody(providers.find((p) => p.id === session.provider)?.epoch ?? "", generation);
}

/** Starts a compaction of the session's conversation (202 with its ID). */
export function compactSession(session: Session): Promise<{ id?: string } | undefined> {
  return api<{ id?: string } | undefined>(`/api/sessions/${encodeURIComponent(session.key)}/compact`, {
    method: "POST",
    body: controlBody(session),
  });
}

/** Moves the tool that blocks the session's run to the background (204). */
export function moveToBackground(session: Session): Promise<void> {
  return api<void>(`/api/sessions/${encodeURIComponent(session.key)}/background`, {
    method: "POST",
    body: controlBody(session),
  });
}

interface SessionControlState {
  /** The session whose compaction waits for the user's answer ("" for none); AppShell asks. */
  confirmCompaction: string;
  /** Sessions with a background request in flight. */
  background: Record<string, boolean>;
}

export const useSessionControls = create<SessionControlState>(() => ({ confirmCompaction: "", background: {} }));

const errorText = (err: unknown) => (err instanceof ApiError ? err.message : undefined);

/** Asks the user to confirm compacting the session's conversation. */
export function askCompaction(sessionKey: string) {
  useSessionControls.setState({ confirmCompaction: sessionKey });
}

export function cancelCompaction() {
  useSessionControls.setState({ confirmCompaction: "" });
}

/**
 * Compacts the conversation the user agreed to. A refusal is reported with
 * the Daemon's words. Never throws, and the question is closed either way.
 */
export async function confirmCompaction(): Promise<boolean> {
  const key = useSessionControls.getState().confirmCompaction;
  const session = key ? useAppStore.getState().sessionsByKey[key] : undefined;
  try {
    if (!session) return false;
    await compactSession(session);
    return true;
  } catch (err) {
    toast(SESSION_CONTROL_TERMS.compactFailed, "error", errorText(err));
    return false;
  } finally {
    if (useSessionControls.getState().confirmCompaction === key) cancelCompaction();
  }
}

function setBackground(sessionKey: string, pending: boolean) {
  useSessionControls.setState((s) => {
    const background = { ...s.background };
    if (pending) background[sessionKey] = true;
    else delete background[sessionKey];
    return { background };
  });
}

/**
 * Moves the session's blocking tool to the background and says how it went.
 * One request per session at a time. Never throws.
 */
export async function requestBackground(sessionKey: string): Promise<boolean> {
  const session = useAppStore.getState().sessionsByKey[sessionKey];
  if (!session || useSessionControls.getState().background[sessionKey]) return false;
  setBackground(sessionKey, true);
  try {
    await moveToBackground(session);
    toast(SESSION_CONTROL_TERMS.backgroundDone, "success");
    return true;
  } catch (err) {
    toast(SESSION_CONTROL_TERMS.backgroundFailed, "error", errorText(err));
    return false;
  } finally {
    setBackground(sessionKey, false);
  }
}
