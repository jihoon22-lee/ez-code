// What the sessions of a Project may do with others without a question
// (project_access.go).
import { useEffect } from "react";
import { api } from "../lib/api";
import { projectAccessPath } from "../lib/project-boundary";
import type { ProjectAccess } from "../lib/types";
import { useRead } from "../lib/use-read";
import { streamBus, useAppStore } from "../store/app-store";

/** Read again whenever it changes, on another device too. An empty ID reads nothing. */
export function useProjectAccess(project: string) {
  const projects = useAppStore((s) => s.projects);
  const path = project && projectAccessPath(project);
  const read = useRead(path, projects, (signal) => api<ProjectAccess>(path, { signal }));
  const { again } = read;
  useEffect(() => {
    if (!path) return;
    // A grant for one session tells the session only.
    const changed = streamBus.onBoundary((e) => {
      if (e.project === project || (e.session && useAppStore.getState().sessionsByKey[e.session]?.project === project)) again();
    });
    const resync = streamBus.onResync(again);
    return () => { changed(); resync(); };
  }, [path, project, again]);
  return read;
}
