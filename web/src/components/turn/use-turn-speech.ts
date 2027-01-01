import { useCallback, useEffect, useRef, useState } from "react";
import { toast } from "../../store/toast-store";

/** What reads an answer aloud: the speech model chosen for the session. */
export interface TurnSpeechTarget {
  providerId: string;
  model: string;
  storageScope: string;
  project: string;
  workspace: string;
}

export interface TurnSpeech {
  state: "idle" | "loading" | "playing";
  toggle: () => void;
}

/** Reads the text aloud. It stops when the text is another one, or its row is no longer drawn. */
export function useTurnSpeech(text: string, target: TurnSpeechTarget | undefined): TurnSpeech {
  const [state, setState] = useState<TurnSpeech["state"]>("idle");
  const audioRef = useRef<HTMLAudioElement | null>(null);
  const urlRef = useRef<string>("");
  const pending = useRef<AbortController | null>(null);

  const cleanup = useCallback(() => {
    pending.current?.abort();
    pending.current = null;
    if (audioRef.current) {
      audioRef.current.pause();
      audioRef.current.onended = null;
      audioRef.current.onerror = null;
      audioRef.current = null;
    }
    if (urlRef.current) {
      URL.revokeObjectURL(urlRef.current);
      urlRef.current = "";
    }
    setState("idle");
  }, []);

  useEffect(() => cleanup, [cleanup, target, text]);

  async function toggle() {
    if (!target || state === "loading") return;
    if (state === "playing") {
      cleanup();
      return;
    }
    if (new TextEncoder().encode(text.trim()).length > 8192) {
      toast("음성으로 읽을 수 있는 응답은 최대 8,192바이트입니다", "info");
      return;
    }
    setState("loading");
    const controller = new AbortController();
    pending.current = controller;
    try {
      const res = await fetch(`/api/providers/${encodeURIComponent(target.providerId)}/audio/speech`, {
        method: "POST",
        credentials: "same-origin",
        signal: controller.signal,
        headers: { "Content-Type": "application/json", "X-Ez-Session-Store": "v1:" + target.storageScope },
        body: JSON.stringify({
          text: text.trim(),
          model: target.model,
          project: target.project,
          workspace: target.workspace,
        }),
      });
      if (!res.ok) {
        const msg = (await res.text().catch(() => "")).trim() || `요청 실패 (${res.status})`;
        toast("음성 재생 실패", "error", msg);
        setState("idle");
        return;
      }
      const blob = await res.blob();
      if (controller.signal.aborted) return;
      const url = URL.createObjectURL(blob);
      const audio = new Audio(url);
      urlRef.current = url;
      audioRef.current = audio;
      audio.onended = cleanup;
      audio.onerror = () => {
        toast("오디오를 재생하지 못했습니다", "error");
        cleanup();
      };
      setState("playing");
      await audio.play();
    } catch {
      if (controller.signal.aborted) return;
      toast("음성 재생에 실패했습니다", "error");
      cleanup();
    }
  }

  return { state, toggle: () => void toggle() };
}
