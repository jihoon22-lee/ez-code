// The to-dos the user writes for a session by hand. The agent's own plan is
// part of the session's progress and stands above this list (SessionBar.tsx).
import { useEffect, useMemo, useState } from "react";
import { CheckSquare, Plus, Square, Trash2 } from "lucide-react";
import { api, ApiError } from "../lib/api";
import { retryingRead, transient } from "../lib/retrying-read";
import { isImeEnter } from "../lib/shortcuts";
import type { Session } from "../lib/types";
import { cn } from "../lib/utils";
import { getCachedSessionDetail, setCachedSessionDetail, streamBus } from "../store/app-store";
import { toast } from "../store/toast-store";
import { Button, Input } from "../ui/primitives";

interface Checklist {
  revision: number;
  items: { text: string; done: boolean }[];
}

export function useChecklist(session: Session) {
  const { key, project, storageScope: scope = "" } = session;
  const [list, setList] = useState<Checklist>(() => getCachedSessionDetail(key)?.plan ?? { revision: 0, items: [] });
  // A read that fails is tried again by itself: otherwise the list stays as it
  // was until the next event, with nothing to say that it is old.
  const read = useMemo(() => {
    let latest = 0;
    return retryingRead(async () => {
      const seq = ++latest;
      const { plan } = await api<{ plan?: Checklist }>(`/api/sessions/${encodeURIComponent(key)}/insights/plan`, { sessionStore: scope });
      if (seq !== latest || !plan) return;
      setList(plan);
      setCachedSessionDetail(key, { plan }, scope);
    }, { again: transient });
  }, [key, scope]);
  useEffect(() => {
    const again = () => void read.run();
    again();
    const stops = [
      streamBus.onSurface((ev) => ev.session === key && again()),
      streamBus.onTrustAnswered((answered) => answered === project && again()),
      streamBus.onResync(again),
    ];
    return () => {
      for (const stop of stops) stop();
      read.stop();
    };
  }, [read, key, project]);

  async function save(items: Checklist["items"]) {
    try {
      setList(await api<Checklist>(`/api/sessions/${encodeURIComponent(key)}/plan`, { method: "PUT", body: { revision: list.revision, items } }));
    } catch (err) {
      toast("계획 저장 실패", "error", err instanceof ApiError ? err.message : undefined);
      void read.run();
    }
  }
  return { items: list.items, save };
}

export function SessionChecklist({ items, save }: ReturnType<typeof useChecklist>) {
  const [text, setText] = useState("");
  const done = items.filter((i) => i.done).length;
  return (
    <section className="space-y-1.5">
      <h3 className="font-semibold text-text">세션 작업 계획 ({done}/{items.length})</h3>
      {items.map((item, idx) => (
        <div key={idx} className="flex items-center gap-2">
          <button
            type="button"
            aria-pressed={item.done}
            aria-label={`${item.text} 완료`}
            onClick={() => void save(items.map((it, i) => (i === idx ? { ...it, done: !it.done } : it)))}
            className="text-dim hover:text-accent cursor-pointer shrink-0"
          >
            {item.done ? <CheckSquare size={14} className="text-success" /> : <Square size={14} />}
          </button>
          <span className={cn("flex-1 min-w-0 break-words", item.done ? "line-through text-dim" : "text-text")}>{item.text}</span>
          <button
            type="button"
            aria-label={`${item.text} 삭제`}
            onClick={() => void save(items.filter((_, i) => i !== idx))}
            className="text-faint hover:text-danger cursor-pointer shrink-0"
          >
            <Trash2 size={12} />
          </button>
        </div>
      ))}
      <form
        onSubmit={(e) => {
          e.preventDefault();
          if (!text.trim()) return;
          void save([...items, { text: text.trim(), done: false }]);
          setText("");
        }}
        className="flex gap-1.5"
      >
        <Input
          value={text}
          onChange={(e) => setText(e.target.value)}
          // The Enter that commits an IME syllable must not add half an item.
          onKeyDown={(e) => { if (e.key === "Enter" && isImeEnter(e)) e.preventDefault(); }}
          placeholder="할 일 항목 추가…"
          className="h-7 text-[12px]"
        />
        <Button type="submit" size="xs" variant="secondary" disabled={!text.trim()}>
          <Plus size={12} /> 추가
        </Button>
      </form>
    </section>
  );
}
