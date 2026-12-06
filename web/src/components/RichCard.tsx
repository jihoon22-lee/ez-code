import { useState } from "react";
import { CheckSquare, FileCode2, Send, Square, Table2 } from "lucide-react";
import { api, ApiError } from "../lib/api";
import type { GeneratedSurfaceEntry, SurfaceBlock } from "../lib/types";
import { cn } from "../lib/utils";
import { toast } from "../store/toast-store";
import { useUI } from "../store/ui-store";
import { Badge, Button, Input } from "../ui/primitives";

export function RichCard({
  entry,
  workspaceId,
  onSubmitted,
}: {
  entry: GeneratedSurfaceEntry;
  workspaceId: string;
  onSubmitted?: () => void;
}) {
  const jumpToFile = useUI((s) => s.jumpToFile);
  const [formValues, setFormValues] = useState<Record<string, string>>({});
  const [busy, setBusy] = useState(false);

  const doc = entry.document;

  async function submitForm(e: React.FormEvent) {
    e.preventDefault();
    if (busy || !entry.version) return;
    setBusy(true);
    try {
      await api(`/api/sessions/${encodeURIComponent(entry.session)}/surfaces/${encodeURIComponent(entry.id)}/actions`, {
        method: "POST",
        body: {
          action: "submit",
          version: entry.version,
          values: formValues,
        },
      });
      toast("응답을 전송했습니다", "success");
      onSubmitted?.();
    } catch (err) {
      toast("양식 전송 실패", "error", err instanceof ApiError ? err.message : undefined);
    } finally {
      setBusy(false);
    }
  }

  return (
    <div className="my-2 rounded-lg bg-panel border border-border2 overflow-hidden">
      <div className="flex items-center justify-between gap-2 px-3 py-2 bg-panel2/70 border-b border-border">
        <div className="flex items-center gap-1.5 min-w-0">
          <Table2 size={13} className="text-accent shrink-0" />
          <span className="text-[12.5px] font-semibold text-text truncate">{entry.title}</span>
        </div>
        <Badge className="text-[10.5px]">
          {entry.state === "pending" ? "응답 대기" : entry.state === "retired" ? "완료됨" : entry.kind}
        </Badge>
      </div>

      <div className="p-3 space-y-3 text-[12.5px]">
        {!doc ? (
          <p className="text-dim whitespace-pre-wrap">{entry.fallback}</p>
        ) : doc.kind === "table" && doc.columns && doc.rows ? (
          <div className="overflow-x-auto">
            <table className="w-full border-collapse text-[12px]">
              <thead>
                <tr>
                  {doc.columns.map((col) => (
                    <th key={col} className="border border-border bg-panel2 px-2.5 py-1.5 text-left font-semibold text-text">
                      {col}
                    </th>
                  ))}
                </tr>
              </thead>
              <tbody>
                {doc.rows.map((row, ri) => (
                  <tr key={ri} className="even:bg-panel2/30">
                    {row.map((cell, ci) => (
                      <td key={ci} className="border border-border px-2.5 py-1.5 text-text align-top">
                        {cell}
                      </td>
                    ))}
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        ) : doc.kind === "review" && doc.sections ? (
          <div className="space-y-2.5">
            {doc.sections.map((sec, i) => (
              <div key={i} className="rounded-md bg-panel2/50 border border-border p-2.5">
                <div className="font-semibold text-text mb-1">{sec.title}</div>
                <p className="text-dim whitespace-pre-wrap leading-relaxed">{sec.text}</p>
              </div>
            ))}
          </div>
        ) : doc.kind === "form" && doc.fields && entry.state === "pending" ? (
          <form onSubmit={submitForm} className="space-y-3">
            {doc.fields.map((field) => (
              <div key={field.id} className="space-y-1">
                <label className="text-[12px] font-medium text-text">{field.label}</label>
                {field.options && field.options.length > 0 ? (
                  <div className="flex flex-wrap gap-1.5">
                    {field.options.map((opt) => {
                      const active = formValues[field.id] === opt;
                      return (
                        <button
                          key={opt}
                          type="button"
                          onClick={() => setFormValues((p) => ({ ...p, [field.id]: opt }))}
                          className={cn(
                            "px-2.5 py-1 rounded-md border text-[12px] cursor-pointer",
                            active ? "bg-accent/15 border-accent text-text" : "bg-panel2 border-border text-dim hover:text-text",
                          )}
                        >
                          {opt}
                        </button>
                      );
                    })}
                  </div>
                ) : (
                  <Input
                    value={formValues[field.id] ?? ""}
                    onChange={(e) => setFormValues((p) => ({ ...p, [field.id]: e.target.value }))}
                    placeholder={`${field.label} 입력`}
                    required
                  />
                )}
              </div>
            ))}
            <div className="flex justify-end">
              <Button type="submit" variant="primary" size="sm" disabled={busy}>
                <Send size={12} /> {busy ? "전송 중…" : "보내기"}
              </Button>
            </div>
          </form>
        ) : doc.kind === "panel" && doc.blocks ? (
          <div className={cn("grid gap-2.5", doc.layout === "row" ? "grid-cols-1 sm:grid-cols-2" : "grid-cols-1")}>
            {doc.blocks.map((block, i) => (
              <BlockView key={i} block={block} workspaceId={workspaceId} onJump={jumpToFile} />
            ))}
          </div>
        ) : (
          <p className="text-dim whitespace-pre-wrap">{entry.fallback}</p>
        )}
      </div>
    </div>
  );
}

function BlockView({
  block,
  workspaceId,
  onJump,
}: {
  block: SurfaceBlock;
  workspaceId: string;
  onJump: (wsId: string, path: string, opts?: { diff?: boolean }) => void;
}) {
  if (block.kind === "metric") {
    return (
      <div className="rounded-md bg-panel2/60 border border-border p-2.5">
        {block.title && <div className="text-[11px] text-dim">{block.title}</div>}
        <div className="flex items-baseline gap-1.5 mt-0.5">
          <span className="text-[18px] font-bold font-mono text-text">{block.value}</span>
          {block.unit && <span className="text-[11.5px] text-dim">{block.unit}</span>}
          {block.delta && <span className="text-[11.5px] font-mono text-accent ml-auto">{block.delta}</span>}
        </div>
      </div>
    );
  }
  if (block.kind === "checklist" && block.items) {
    return (
      <div className="rounded-md bg-panel2/40 border border-border p-2.5 space-y-1.5">
        {block.title && <div className="text-[12px] font-semibold text-text">{block.title}</div>}
        {block.items.map((it, idx) => (
          <div key={idx} className="flex items-start gap-2 text-[12px]">
            {it.done ? (
              <CheckSquare size={14} className="text-success shrink-0 mt-0.5" />
            ) : (
              <Square size={14} className="text-faint shrink-0 mt-0.5" />
            )}
            <span className={it.done ? "text-dim line-through" : "text-text"}>{it.label}</span>
            {it.note && <span className="text-faint text-[11px] ml-auto">{it.note}</span>}
          </div>
        ))}
      </div>
    );
  }
  if (block.kind === "reference" && block.path) {
    return (
      <button
        type="button"
        onClick={() => onJump(workspaceId, block.path!, { diff: block.diff })}
        className="inline-flex items-center gap-1.5 px-2.5 py-1.5 rounded-md bg-panel2 border border-border hover:border-accent text-[12px] font-mono text-accent cursor-pointer"
      >
        <FileCode2 size={13} />
        <span>{block.path}</span>
      </button>
    );
  }
  if (block.kind === "chart" && block.labels && block.series && block.series.length > 0) {
    const allVals = block.series.flatMap((s) => s.values);
    const maxVal = Math.max(1, ...allVals);
    const colors = ["var(--color-accent)", "var(--color-green)", "var(--color-violet)", "var(--color-yellow)"];
    return (
      <div className="rounded-md bg-panel2/40 border border-border p-2.5 space-y-2">
        {block.title && <div className="text-[12px] font-semibold text-text">{block.title}</div>}
        <div className="space-y-1.5">
          {block.labels.map((label, li) => (
            <div key={li} className="space-y-0.5">
              <div className="flex justify-between text-[11px] text-dim">
                <span>{label}</span>
                <span className="font-mono">
                  {block.series!.map((s) => `${s.values[li] ?? 0}${s.unit ?? ""}`).join(" / ")}
                </span>
              </div>
              <div className="flex flex-col gap-0.5">
                {block.series!.map((s, si) => (
                  <div key={s.name} className="h-2 rounded-full bg-panel3 overflow-hidden">
                    <div
                      className="h-full rounded-full"
                      style={{
                        width: `${Math.min(100, Math.max(2, ((s.values[li] ?? 0) / maxVal) * 100))}%`,
                        backgroundColor: colors[si % colors.length],
                      }}
                    />
                  </div>
                ))}
              </div>
            </div>
          ))}
        </div>
      </div>
    );
  }
  if (block.kind === "table" && block.columns && block.rows) {
    return (
      <div className="overflow-x-auto">
        {block.title && <div className="text-[12px] font-semibold text-text mb-1">{block.title}</div>}
        <table className="w-full border-collapse text-[12px]">
          <thead>
            <tr>
              {block.columns.map((col) => (
                <th key={col} className="border border-border bg-panel2 px-2 py-1 text-left font-semibold">{col}</th>
              ))}
            </tr>
          </thead>
          <tbody>
            {block.rows.map((row, ri) => (
              <tr key={ri}>
                {row.map((c, ci) => (
                  <td key={ci} className="border border-border px-2 py-1">{c}</td>
                ))}
              </tr>
            ))}
          </tbody>
        </table>
      </div>
    );
  }
  return (
    <div className="text-[12.5px] text-dim whitespace-pre-wrap">
      {block.title && <div className="font-semibold text-text mb-0.5">{block.title}</div>}
      {block.text}
    </div>
  );
}
