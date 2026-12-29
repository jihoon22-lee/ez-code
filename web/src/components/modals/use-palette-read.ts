import { useEffect, useEffectEvent, useState } from "react";
import { ApiError } from "../../lib/api";

interface Reply<T> {
  key: string;
  attempt: number;
  data?: T;
  error?: string;
}

// File search and the conversation index can fail independently. Suppress
// the previous answer immediately, including while debouncing and while a
// click in the command list holds the presentation of network results.
export function usePaletteRead<T>(
  key: string,
  read: (signal: AbortSignal) => Promise<T>,
  publish: (apply: () => void) => void,
) {
  const [reply, setReply] = useState<Reply<T>>();
  const [attempt, setAttempt] = useState(0);
  const request = useEffectEvent(read);
  const show = useEffectEvent(publish);
  useEffect(() => {
    if (!key) {
      setReply(undefined);
      return;
    }
    const controller = new AbortController();
    const commit = (result: Reply<T>) => {
      if (controller.signal.aborted) return;
      show(() => {
        if (!controller.signal.aborted) setReply(result);
      });
    };
    const timer = window.setTimeout(() => {
      void request(controller.signal).then(
        (data) => commit({ data, key, attempt }),
        (err) => commit({ key, attempt, error: err instanceof ApiError ? err.message || "응답 오류" : "응답을 확인할 수 없습니다." }),
      );
    }, 180);
    return () => {
      window.clearTimeout(timer);
      controller.abort();
    };
  }, [key, attempt]);
  const latest = key && reply?.key === key && reply.attempt === attempt ? reply : undefined;
  return { data: latest?.data, error: latest?.error, loading: !!key && !latest, retry: () => setAttempt((n) => n + 1) };
}
