import { useEffect } from "react";
import { api } from "../lib/api";
import { REGISTRATION_CONTROLS } from "../lib/project-trust";
import { useRead } from "../lib/use-read";
import { streamBus, useAppStore } from "./app-store";

function note(count?: number): string {
  if (count === 0) return "";
  const size = count === undefined ? "" : ` ${count}건`;
  return `\n\n이 등록과 관련된, 다른 프로젝트를 쓰도록 한 허락${size}도 지워집니다. 다시 등록하면 처음처럼 묻습니다.`;
}

/** What is said about the consents that end with the registration of a Provider. */
export function useRemovalImpact(provider: string | undefined) {
  const enabled = useAppStore((s) => s.features.includes(REGISTRATION_CONTROLS));
  const path = enabled && provider ? `/api/boundary/removal-impact?provider=${encodeURIComponent(provider)}` : "";
  const { data, loading, error, again } = useRead(path, 0, async (signal) => {
    const { grants } = await api<{ grants: number }>(path, { signal });
    if (!Number.isInteger(grants) || grants < 0) throw new Error("허용 개수를 확인할 수 없습니다.");
    return grants;
  });
  useEffect(() => {
    if (!path) return;
    const stop = streamBus.onBoundary((e) => { if (e.project) again(); });
    const synced = streamBus.onResync(again);
    return () => { stop(); synced(); };
  }, [path, again]);
  if (!path) return { loading, note: "" };
  if (loading) return { loading, note: "\n\n관련된 허락을 확인하고 있습니다." };
  return { loading, note: error ? "\n\n관련된 허락 건수를 확인하지 못했습니다." + note() : note(data) };
}
