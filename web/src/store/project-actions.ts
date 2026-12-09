// Project commands shared by the settings dialog and the sidebar menu.

import { api, ApiError } from "../lib/api";
import type { Project } from "../lib/types";
import { toast } from "./toast-store";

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

/** The Daemon blocks the unregistration when work is running; its reason is shown. */
export async function unregisterProject(project: Project): Promise<boolean> {
  try {
    await api(`/api/projects/${encodeURIComponent(project.id)}`, { method: "DELETE" });
    toast(`"${project.name}" 등록을 해제했습니다. 로컬 파일과 대화 기록은 보존됩니다.`, "info");
    return true;
  } catch (err) {
    toast("등록 해제 차단됨", "error", err instanceof ApiError ? err.message : undefined);
    return false;
  }
}
