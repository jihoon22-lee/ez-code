// The panels of a Project and its Workspaces, read once for everything that
// shows them (the tools tab's Surface panel, the chips in a conversation),
// and the app's status surface for the overview. Each is read again when
// the Daemon says it changed and when the event stream comes back.
//
// Nothing here is asked of a Daemon without scoped-surfaces-v1: the hooks
// read nothing when `enabled` is false.
import { useCallback, useSyncExternalStore } from "react";
import { api, ApiError } from "../lib/api";
import { buildSurfaceActionBody, buildSurfaceAnswerBody } from "../lib/contracts";
import { createKeyedQuery, type QueryState } from "../lib/keyed-query";
import {
  projectSurfacesPath,
  STATUS_SURFACE_PATH,
  surfaceActionPath,
  surfaceAnswerPath,
  surfaceRemovePath,
  type ScopedSurface,
  type StatusSurface,
  type SurfaceAction,
} from "../lib/scoped-surfaces";
import type { GeneratedSurfaceEntry } from "../lib/types";
import { newRequestID } from "../request-id";
import { streamBus, useAppStore } from "./app-store";

/**
 * One read per Project and Workspace: the Project's panels and that
 * Workspace's. "" (nothing is read) when the Daemon does not serve them.
 */
export function panelQueryKey(project: string | undefined, workspace: string | undefined, enabled: boolean): string {
  return enabled && project ? `${project}\n${workspace ?? ""}` : "";
}
const panelKeys = new Set<string>();

export const projectPanels = createKeyedQuery<ScopedSurface[]>(async (key, signal) => {
  const [project, workspace] = key.split("\n");
  const res = await api<{ surfaces?: ScopedSurface[] }>(projectSurfacesPath(project, workspace), { signal });
  return res.surfaces ?? [];
});

/** Listens to a panel read; the first listener reads it. */
export function watchProjectPanels(key: string, listener: () => void): () => void {
  if (key) panelKeys.add(key);
  return projectPanels.subscribe(key, listener);
}

/** Every panel read of the Project, for a change the event or an answer reported. */
export function invalidateProjectPanels(project: string) {
  for (const key of panelKeys) if (key.startsWith(project + "\n")) projectPanels.invalidate(key);
}

/** The status surface is read at most once a second, however often it changes. */
const STATUS = "status";
export const statusSurface = createKeyedQuery<StatusSurface>((_key, signal) => api<StatusSurface>(STATUS_SURFACE_PATH, { signal }), 1_000);

/** Start the overview read in parallel with mounting the authenticated UI.
 * The first subscriber shares this read through the existing query. */
export function preloadStatusSurface() {
  return statusSurface.reload(STATUS);
}

streamBus.onScopedSurface((event) => {
  invalidateProjectPanels(event.project);
  statusSurface.invalidate(STATUS);
});
streamBus.onSurfaceForms(() => statusSurface.invalidate(STATUS));
streamBus.onResync(() => {
  projectPanels.invalidateAll();
  statusSurface.invalidateAll();
});
// Permission requests, questions and a session's status arrive with the
// sessions and the attention list.
useAppStore.subscribe((state, previous) => {
  if (state.sessions !== previous.sessions || state.attention !== previous.attention) statusSurface.invalidate(STATUS);
});

/** The panels of a Project and of one of its Workspaces; nothing is read while `enabled` is false. */
export function useProjectPanels(project: string | undefined, workspace: string | undefined, enabled: boolean): QueryState<ScopedSurface[]> {
  const key = panelQueryKey(project, workspace, enabled);
  const subscribe = useCallback((listener: () => void) => watchProjectPanels(key, listener), [key]);
  const read = () => projectPanels.get(key);
  return useSyncExternalStore(subscribe, read, read);
}

export function useStatusSurface(enabled: boolean): QueryState<StatusSurface> {
  const key = enabled ? STATUS : "";
  const subscribe = useCallback((listener: () => void) => statusSurface.subscribe(key, listener), [key]);
  const read = () => statusSurface.get(key);
  return useSyncExternalStore(subscribe, read, read);
}

export type SurfaceRequestResult = { ok: true; session?: string } | { ok: false; status: number; message: string };

function refused(err: unknown, fallback: string): { ok: false; status: number; message: string } {
  if (err instanceof ApiError) return { ok: false, status: err.status, message: err.message || fallback };
  return { ok: false, status: 0, message: fallback };
}

/** The Daemon answered: the request was refused, not lost. */
const answered = (err: unknown) => err instanceof ApiError && err.status > 0 && err.status < 500;

// A press waits for its answer under one request ID. Pressed again after a
// failure that may not have reached the Daemon (no answer, a 5xx), it goes
// out under the same ID, so the writer's queue gets it once.
const pressIDs = new Map<string, string>();

export function pressKey(panel: Pick<ScopedSurface, "id" | "version">, action: Pick<SurfaceAction, "id">): string {
  return `${panel.id}\n${panel.version}\n${action.id}`;
}

/** The request ID the next press of the button goes out under (kept after a failure). */
export function pendingPressID(panel: Pick<ScopedSurface, "id" | "version">, action: Pick<SurfaceAction, "id">): string | undefined {
  return pressIDs.get(pressKey(panel, action));
}

/**
 * Queues the button's prompt for the session that wrote the panel. A
 * refusal (a newer revision, a writer that is gone) reads the panel again,
 * so what is shown is what the Daemon has.
 */
export async function pressSurfaceAction(panel: ScopedSurface, action: SurfaceAction): Promise<SurfaceRequestResult> {
  const key = pressKey(panel, action);
  const request = pressIDs.get(key) ?? newRequestID();
  pressIDs.set(key, request);
  try {
    const res = await api<{ session?: string }>(surfaceActionPath(panel.id), {
      method: "POST",
      body: buildSurfaceActionBody(action.id, panel.version, request),
    });
    pressIDs.delete(key);
    return { ok: true, session: res.session };
  } catch (err) {
    if (answered(err)) {
      pressIDs.delete(key);
      invalidateProjectPanels(panel.project);
    }
    return refused(err, "동작을 보내지 못했습니다.");
  }
}

/** Removes the slot, if it still shows the revision the user saw. A form in it is answered by nobody. */
export async function removeScopedSurface(panel: ScopedSurface): Promise<SurfaceRequestResult> {
  try {
    await api(surfaceRemovePath(panel.id, panel.version), { method: "DELETE" });
    invalidateProjectPanels(panel.project);
    return { ok: true };
  } catch (err) {
    if (answered(err)) invalidateProjectPanels(panel.project);
    return refused(err, "화면을 지우지 못했습니다.");
  }
}

/**
 * Answers a waiting form against the version shown: through the panel's own
 * route from the tools tab, through the writer's session from its timeline.
 */
export async function sendSurfaceAnswer(
  entry: Pick<GeneratedSurfaceEntry, "session" | "id" | "version">,
  route: "session" | "panel",
  values: Record<string, string>,
): Promise<void> {
  await api(surfaceAnswerPath(entry, route), { method: "POST", body: buildSurfaceAnswerBody(entry.version ?? "", values) });
}
