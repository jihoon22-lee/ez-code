import { useEffect, useMemo, useState } from "react";
import { api, ApiError } from "./api";
import { isOpenCode263Provider } from "./provider-version";
import type { Provider, Session } from "./types";

export type VoiceKind = "speech" | "transcription";
type Catalog = Record<VoiceKind, string[]>;
type Selected = Record<VoiceKind, string>;

const empty: Catalog = { speech: [], transcription: [] };

export function useSessionAudio(session: Session, provider: Provider | undefined, enabled: boolean) {
  const ready = enabled && isOpenCode263Provider(provider) && provider?.lifecycle === "running" && provider.health?.api;
  const { project, workspace, storageScope = "" } = session;
  const scope = ready ? JSON.stringify([session.key, project, workspace, storageScope, provider?.epoch]) : "";
  const url = `/api/providers/${encodeURIComponent(session.provider)}/audio/models?${new URLSearchParams({ project, workspace })}`;
  const [reload, setReload] = useState(0);
  const [loaded, setLoaded] = useState<{ scope: string; reload: number; models: Catalog; error?: string }>();
  const [selection, setSelection] = useState<{ scope: string; values: Partial<Selected> }>();

  useEffect(() => {
    if (!scope) return;
    const controller = new AbortController();
    let timer: ReturnType<typeof setTimeout> | undefined;
    async function refresh(retry: boolean) {
      try {
        const models = await api<Catalog>(url, { signal: controller.signal, sessionStore: storageScope });
        if (controller.signal.aborted) return;
        // A newly started server briefly returns an empty catalog.
        if (retry && !models.speech.length && !models.transcription.length) {
          timer = setTimeout(() => void refresh(false), 1800);
          return;
        }
        setLoaded({ scope, reload, models });
      } catch (err) {
        if (!controller.signal.aborted)
          setLoaded({ scope, reload, models: empty, error: err instanceof ApiError ? err.message : "음성 모델을 확인할 수 없습니다." });
      }
    }
    void refresh(true);
    return () => {
      clearTimeout(timer);
      controller.abort();
    };
  }, [scope, url, reload, storageScope]);

  return useMemo(() => {
    if (!scope) return undefined;
    const data = loaded?.scope === scope && loaded.reload === reload ? loaded : undefined;
    const models = data?.models ?? empty;
    const choices = selection?.scope === scope ? selection.values : {};
    function selected(kind: VoiceKind) {
      const model = choices[kind] ?? (models[kind].length === 1 ? models[kind][0] : "");
      return models[kind].includes(model) ? model : "";
    }
    return {
      scope, models, loading: !data, error: data?.error,
      selected: { speech: selected("speech"), transcription: selected("transcription") },
      choose: (kind: VoiceKind, model: string) => setSelection({ scope, values: { ...choices, [kind]: model } }),
      reload: () => setReload((n) => n + 1),
    };
  }, [scope, reload, loaded, selection]);
}

export type SessionAudio = NonNullable<ReturnType<typeof useSessionAudio>>;
