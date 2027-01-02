// Project commands shared by the settings dialog and the sidebar menu.

import { api, ApiError } from "../lib/api";
import type { TrustQuestion } from "../lib/project-trust";
import type { Project } from "../lib/types";
import { useAppStore } from "./app-store";
import { toast } from "./toast-store";

const ANSWERS: Record<TrustQuestion, { configTrusted?: true; configTrustClaude?: true }> = {
  repository: { configTrusted: true },
  claude: { configTrustClaude: true },
  both: { configTrusted: true, configTrustClaude: true },
};

/** The returned Project goes into the store at once: what shows it need not wait for the `projects` event. */
async function change(id: string, body: object) {
  const updated = await api<Project>(`/api/projects/${encodeURIComponent(id)}`, { method: "PATCH", body });
  if (updated && typeof updated === "object" && updated.id === id) {
    useAppStore.setState((s) => ({ projects: s.projects.map((p) => (p.id === id ? updated : p)) }));
  }
}

/** Whether commits and pushes from ez-code run the hooks of the repository. Turning that on is asked about first (ProjectHooks.tsx). */
export const setGitHooks = (project: string, gitHooks: boolean) => change(project, { gitHooks });

/**
 * Records that the user accepts the repository's own agent config. Only
 * `true` is sent here. Withdrawal has a separate idle check.
 */
export async function trustProjectConfig(project: Pick<Project, "id" | "name">, question: TrustQuestion = "repository"): Promise<boolean> {
  try {
    await change(project.id, ANSWERS[question]);
    toast(`"${project.name}" 저장소의 ${question === "claude" ? "Claude Code 설정" : "에이전트 설정"}을 신뢰했습니다`, "success");
    return true;
  } catch (err) {
    toast("저장소 설정 신뢰 실패", "error", err instanceof ApiError ? err.message : undefined);
    return false;
  }
}

export async function setProjectFavorite(project: Project, favorite: boolean): Promise<boolean> {
  try {
    await api(`/api/projects/${encodeURIComponent(project.id)}`, { method: "PATCH", body: { favorite } });
    toast(favorite ? `"${project.name}"을 즐겨찾기에 추가했습니다` : `"${project.name}" 즐겨찾기를 해제했습니다`, "success");
    return true;
  } catch (err) {
    toast("즐겨찾기 변경 실패", "error", err instanceof ApiError ? err.message : undefined);
    return false;
  }
}
