// "묻지 않고 진행" of a Project: its agents go on without asking
// (internal/ade/project_auto.go).
import { api, ApiError } from "../lib/api";
import type { MessageKey } from "../lib/i18n";
import type { Project, Provider } from "../lib/types";
import { toast } from "./toast-store";

type Translate = (key: MessageKey, params?: Record<string, string | number>) => string;

export function projectPath(project: string): string {
  return `/api/projects/${encodeURIComponent(project)}`;
}

/** The agents ask again from the next request on. That needs no question, unlike turning it on (ProjectAuto.tsx). */
export async function stopAuto(project: Pick<Project, "id" | "name">, t: Translate): Promise<void> {
  try {
    await api(projectPath(project.id), { method: "PATCH", body: { auto: false } });
    toast(t("auto.stopped", { name: project.name }), "success");
  } catch (err) {
    toast(t("auto.failed"), "error", err instanceof ApiError ? err.message : undefined);
  }
}

/** Whether a mode is there to plan or to read: its requests are asked about in any Project. */
export function asksInMode(provider: Pick<Provider, "askingAgents"> | undefined, mode: string): boolean {
  return provider?.askingAgents?.includes(mode) ?? false;
}
