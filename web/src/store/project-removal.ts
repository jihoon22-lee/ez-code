// Taking a Project, or one folder of it, off the list. The Daemon tells what
// holds that back and what goes along. Only what the user was shown goes.
import { useCallback, useEffect, useState, useSyncExternalStore } from "react";
import { api, ApiError } from "../lib/api";
import { createKeyedQuery } from "../lib/keyed-query";
import type { Project, Provider, Session } from "../lib/types";
import type { ProjectRemoval } from "../lib/wire.gen";
import { streamBus, useAppStore } from "./app-store";
import { toast } from "./toast-store";
import { useUI } from "./ui-store";

/** What is to go: a Project, or only one Workspace of it. */
export interface Leaving {
  project: string;
  workspace?: string;
}

const path = ({ project }: Leaving) => `/api/projects/${encodeURIComponent(project)}/removal`;

const registered = ({ project, workspace }: Leaving) =>
  useAppStore.getState().projects.some((p) => p.id === project && (!workspace || p.workspaces.some((w) => w.id === workspace)));

export const lookAtRemoval = (of: Leaving, signal?: AbortSignal) =>
  api<ProjectRemoval>(path(of) + (of.workspace ? `?workspace=${encodeURIComponent(of.workspace)}` : ""), { signal });

/** What there is now, where the Daemon refused because that is not what the user was shown. */
export function changedRemoval(err: unknown): ProjectRemoval | undefined {
  if (!(err instanceof ApiError) || err.code !== "removal-changed") return undefined;
  return (err.payload as { removal?: ProjectRemoval } | undefined)?.removal;
}

/** Ends the registration, with what was `shown` to go along. Throws where it stays, or where no answer tells. */
export async function unregister(of: Leaving, shown: ProjectRemoval): Promise<void> {
  const name = useAppStore.getState().projects.find((p) => p.id === of.project)?.name ?? "";
  try {
    await api(path(of), { method: "POST", body: { workspace: of.workspace ?? "", clear: shown.clears.map((item) => item.id) } });
  } catch (err) {
    // Another browser was first, or the answer got lost on its way here.
    const over = err instanceof ApiError && (err.status === 404 || (err.status === 0 && !registered(of)));
    if (!over) throw err;
  }
  unregistered(of, name);
}

/** Says that it is done, and leaves the settings of a Project that has none any more. */
export function unregistered(of: Leaving, name: string) {
  if (of.workspace) return toast("작업 경로의 연결을 해제했습니다", "info");
  toast(`"${name}" 등록을 해제했습니다`, "info", "로컬 파일과 대화 기록은 보존됩니다.");
  const { mainView, projectShown, openOverview } = useUI.getState();
  if (mainView === "project" && projectShown.id === of.project) openOverview();
}

/** What the page knows that a removal depends on: what is at work in the Project, who can be asked, and where the trust is missing. */
const known = ({ sessions, providers, projects }: { sessions: Session[]; providers: Provider[]; projects: Project[] }, project: string) =>
  JSON.stringify([
    sessions.flatMap((s) => (s.project === project ? [s.key, s.status, s.attention] : [])),
    providers.map((p) => [p.id, p.lifecycle, p.health?.api]),
    projects.map((p) => [p.id, p.configTrusted, p.configTrustCarried, p.configTrustClaude, p.workspaces.map((w) => w.id)]),
  ]);

/**
 * What stands in its way and what goes along, looked at again when something of
 * it may have changed. A look takes long where a Provider does not answer: a
 * change meanwhile does not begin it anew, another one follows. `first` is what
 * was just found.
 */
export function useRemoval(of: Leaving, first?: ProjectRemoval) {
  const { project } = of;
  const key = [project, of.workspace].join(" ");
  const [looks] = useState(() => {
    const query = createKeyedQuery<ProjectRemoval>((_, signal) => lookAtRemoval(of, signal), 500);
    if (first) query.put(key, first);
    return query;
  });
  const subscribe = useCallback((listener: () => void) => looks.subscribe(key, listener), [looks, key]);
  const { data: look, error, loading } = useSyncExternalStore(subscribe, () => looks.get(key));
  useEffect(() => {
    const again = () => looks.invalidate(key);
    let before = known(useAppStore.getState(), project);
    const stops = [
      useAppStore.subscribe((s) => {
        const now = known(s, project);
        if (now !== before) again();
        before = now;
      }),
      streamBus.onResync(again),
      streamBus.onQueue(again),
      streamBus.onSurfaceForms(again),
      streamBus.onBoundary(again),
    ];
    return () => stops.forEach((stop) => stop());
  }, [looks, key, project]);
  return { look, error, loading, again: () => void looks.reload(key), found: (now: ProjectRemoval) => looks.put(key, now) };
}
