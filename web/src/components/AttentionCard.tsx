import { useState } from "react";
import { Check, ExternalLink, HelpCircle, ShieldAlert, X } from "lucide-react";
import { api, ApiError } from "../lib/api";
import type { AttentionItem } from "../lib/types";
import { cn } from "../lib/utils";
import { useAppStore } from "../store/app-store";
import { toast } from "../store/toast-store";
import { Badge, Button, Input } from "../ui/primitives";

export function AttentionCard({
  item,
  inline,
  onOpenSession,
}: {
  item: AttentionItem;
  inline?: boolean;
  onOpenSession?: () => void;
}) {
  const projects = useAppStore((s) => s.projects);
  const sessions = useAppStore((s) => s.sessions);
  const refreshAttention = useAppStore((s) => s.refreshAttention);

  const [values, setValues] = useState<Record<string, unknown>>({});
  const [busy, setBusy] = useState(false);

  const projectName = projects.find((p) => p.id === item.project)?.name ?? item.project;
  const sessionTitle = sessions.find((s) => s.key === item.session)?.title ?? item.session;

  async function respond(reply: Record<string, unknown>) {
    if (busy) return;
    setBusy(true);
    try {
      await api(`/api/sessions/${encodeURIComponent(item.session)}/attention/${item.kind}/${encodeURIComponent(item.id)}`, {
        method: "POST",
        body: {
          epoch: item.epoch,
          version: item.version,
          ...reply,
        },
      });
      await refreshAttention();
    } catch (err) {
      toast("응답 전송 실패", "error", err instanceof ApiError ? err.message : undefined);
      await refreshAttention();
    } finally {
      setBusy(false);
    }
  }

  return (
    <div className="rounded-lg bg-panel border border-status-input/45 p-3.5 space-y-3 shadow-sm">
      <div className="flex items-start justify-between gap-2">
        <div className="flex items-start gap-2 min-w-0">
          <span className="mt-0.5 text-status-input shrink-0">
            {item.kind === "permission" ? <ShieldAlert size={16} /> : <HelpCircle size={16} />}
          </span>
          <div className="min-w-0">
            <div className="flex flex-wrap items-center gap-1.5">
              <span className="text-[13px] font-semibold text-text">
                {item.title || (item.kind === "permission" ? `권한 승인 요청 (${item.permission ?? "도구"})` : "에이전트 질문")}
              </span>
              {!inline && (
                <Badge className="text-[10.5px]">
                  {projectName} · {sessionTitle}
                </Badge>
              )}
            </div>
            {item.description && (
              <p className="text-[12.5px] text-dim mt-1 whitespace-pre-wrap">{item.description}</p>
            )}
          </div>
        </div>
        {!inline && onOpenSession && (
          <Button size="xs" variant="ghost" onClick={onOpenSession}>
            세션 열기
          </Button>
        )}
      </div>

      {item.patterns && item.patterns.length > 0 && (
        <div className="flex flex-wrap gap-1">
          {item.patterns.map((pat) => (
            <code key={pat} className="px-2 py-0.5 rounded bg-code-bg border border-border text-[11.5px] font-mono text-text">
              {pat}
            </code>
          ))}
        </div>
      )}

      {item.externalUrl && (
        <a
          href={item.externalUrl}
          target="_blank"
          rel="noopener noreferrer"
          className="inline-flex items-center gap-1.5 text-[12px] text-accent hover:underline"
        >
          <ExternalLink size={12} /> 외부 링크에서 확인
        </a>
      )}

      {/* Question / Form fields rendered as clean radio cards & inputs */}
      {item.fields && item.fields.length > 0 && (
        <div className="space-y-3">
          {item.fields.map((field) => {
            const current = values[field.id];
            if (field.options && field.options.length > 0) {
              return (
                <div key={field.id} className="space-y-1.5">
                  <div className="text-[12px] font-medium text-text">{field.label}</div>
                  {field.description && <div className="text-[11.5px] text-dim">{field.description}</div>}
                  <div className="grid grid-cols-1 gap-1.5">
                    {field.options.map((opt) => {
                      const optVal = opt.value ?? opt.label;
                      const selected = field.multiple
                        ? Array.isArray(current) && current.includes(optVal)
                        : current === optVal;
                      return (
                        <button
                          key={optVal}
                          type="button"
                          onClick={() => {
                            setValues((prev) => {
                              if (field.multiple) {
                                const list = Array.isArray(prev[field.id]) ? [...(prev[field.id] as string[])] : [];
                                const idx = list.indexOf(optVal);
                                if (idx >= 0) list.splice(idx, 1);
                                else list.push(optVal);
                                return { ...prev, [field.id]: list };
                              }
                              return { ...prev, [field.id]: optVal };
                            });
                          }}
                          className={cn(
                            "text-left px-3 py-2 rounded-md border transition-colors cursor-pointer",
                            selected
                              ? "bg-accent/14 border-accent text-text"
                              : "bg-panel2/60 border-border hover:border-border2 text-dim",
                          )}
                        >
                          <div className="text-[12.5px] font-medium text-text">{opt.label}</div>
                          {opt.description && <div className="text-[11.5px] text-dim mt-0.5">{opt.description}</div>}
                        </button>
                      );
                    })}
                  </div>
                </div>
              );
            }
            return (
              <div key={field.id} className="space-y-1">
                <label className="text-[12px] font-medium text-text">{field.label}</label>
                <Input
                  value={String(current ?? "")}
                  onChange={(e) => setValues((prev) => ({ ...prev, [field.id]: e.target.value }))}
                  placeholder={field.description ?? "답변 입력…"}
                />
              </div>
            );
          })}
        </div>
      )}

      {/* Action Buttons */}
      <div className="flex flex-wrap items-center gap-2 pt-1">
        {item.kind === "permission" ? (
          <>
            <Button size="sm" variant="primary" disabled={busy} onClick={() => void respond({ decision: "once" })}>
              <Check size={13} /> 이번만 허용
            </Button>
            <Button size="sm" variant="secondary" disabled={busy} onClick={() => void respond({ decision: "always" })}>
              항상 허용 {item.alwaysScope ? `(${item.alwaysScope})` : ""}
            </Button>
            <Button size="sm" variant="danger" disabled={busy} onClick={() => void respond({ decision: "reject" })}>
              <X size={13} /> 거절
            </Button>
          </>
        ) : (
          <>
            <Button
              size="sm"
              variant="primary"
              disabled={busy}
              onClick={() => void respond({ action: "submit", answers: values, values })}
            >
              <Check size={13} /> 답변 보내기
            </Button>
            <Button size="sm" variant="ghost" disabled={busy} onClick={() => void respond({ action: "reject" })}>
              취소/거절
            </Button>
          </>
        )}
      </div>
    </div>
  );
}
