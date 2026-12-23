import { useState } from "react";
import { safeStorage, trySetItem } from "../../lib/safe-storage";
import { useAppStore } from "../../store/app-store";

const STORAGE_KEY = "ez-code-work-project-v1";

/** The Project a new task goes to: `fixed`, or else the one chosen last on this browser. */
export function useAddProject(fixed: string): [string, (project: string) => void] {
  const projects = useAppStore((s) => s.projects);
  const [chosen, setChosen] = useState(() => safeStorage()?.getItem(STORAGE_KEY) ?? "");
  const known = projects.some((p) => p.id === chosen) ? chosen : (projects[0]?.id ?? "");
  return [
    fixed || known,
    (project) => {
      setChosen(project);
      trySetItem(safeStorage(), STORAGE_KEY, project);
    },
  ];
}
