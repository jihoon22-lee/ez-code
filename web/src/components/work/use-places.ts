import { useMemo } from "react";
import { useAppStore } from "../../store/app-store";

/** The names of the Projects, where the list shows more than one. */
export function usePlaces(project: string): ReadonlyMap<string, string> {
  const projects = useAppStore((s) => s.projects);
  return useMemo(() => new Map(project || projects.length < 2 ? [] : projects.map((p) => [p.id, p.name])), [project, projects]);
}
