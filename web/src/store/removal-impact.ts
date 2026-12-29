import { useEffect } from "react";
import { api } from "../lib/api";
import { REGISTRATION_CONTROLS } from "../lib/project-trust";
import { useRead } from "../lib/use-read";
import { streamBus, useAppStore } from "./app-store";

type Owner = { project: string; workspace?: string } | { provider: string };

function impactPath(owner: Owner) {
  return "/api/boundary/removal-impact?" + new URLSearchParams(owner);
}

export function removalNote(count?: number): string {
  if (count === 0) return "";
  const size = typeof count === "number" ? ` ${count}건이` : "이";
  return `\n\n이 등록과 관련된 프로젝트 간 접근 권한${size} 삭제됩니다. 다시 등록하면 새로 허용해야 합니다.`;
}

export async function removalImpact(owner: Owner, signal?: AbortSignal) {
  const result = await api<{ grants: number }>(impactPath(owner), { signal });
  if (!Number.isInteger(result.grants) || result.grants < 0) throw new Error("허용 개수를 확인할 수 없습니다.");
  return result.grants;
}

export function useRemovalImpact(owner: Owner | null) {
  const enabled = useAppStore((s) => s.features.includes(REGISTRATION_CONTROLS));
  const path = enabled && owner ? impactPath(owner) : "";
  const { data, loading, error, again } = useRead(path, 0, (signal) => removalImpact(owner!, signal));
  useEffect(() => {
    if (!path) return;
    const stop = streamBus.onBoundary((e) => { if (e.project) again(); });
    const synced = streamBus.onResync(again);
    return () => { stop(); synced(); };
  }, [path, again]);
  const note = !path ? "" : loading ? "\n\n관련 접근 권한을 확인하고 있습니다." :
    error ? "\n\n관련 허용 건수를 확인하지 못했습니다." + removalNote() : removalNote(data);
  return { loading, note };
}
