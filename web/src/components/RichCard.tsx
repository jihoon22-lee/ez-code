import { useMemo, useState } from "react";
import { CheckSquare, FileCode2, Send, Square, Table2 } from "lucide-react";
import { ApiError } from "../lib/api";
import { scopeLabel } from "../lib/scoped-surfaces";
import { formDraftKey, formDrafts, formValuesFor, type SurfaceField } from "../lib/surface-form";
import type { GeneratedSurfaceEntry, SurfaceBlock } from "../lib/types";
import { cn } from "../lib/utils";
import { sendSurfaceAnswer } from "../store/scoped-surfaces";
import { toast } from "../store/toast-store";
import { useUI } from "../store/ui-store";
import { Badge, Button, Input, Select } from "../ui/primitives";

const NOTHING_ENTERED: Readonly<Record<string, string>> = {};
const NO_FIELDS: readonly SurfaceField[] = [];

export function RichCard({
  entry,
  workspaceId,
  onSubmitted,
  answerRoute = "session",
}: {
  entry: GeneratedSurfaceEntry;
  workspaceId: string;
  onSubmitted?: () => void;
  /** "panel": a form shown in the tools tab answers through the surface's own route. */
  answerRoute?: "session" | "panel";
}) {
  const jumpToFile = useUI((s) => s.jumpToFile);
  const [busy, setBusy] = useState(false);

  const doc = entry.document;

  // What the user entered, per surface version. The values shown are derived
  // from it, so a refetch (a new `doc` object) never resets the form.
  const draftKey = formDraftKey(entry);
  const [typed, setTyped] = useState(() => ({ key: draftKey, entered: formDrafts.get(draftKey) ?? NOTHING_ENTERED }));
  const entered = typed.key === draftKey ? typed.entered : formDrafts.get(draftKey) ?? NOTHING_ENTERED;
  const fields = doc?.kind === "form" ? doc.fields : undefined;
  const formValues = useMemo(() => formValuesFor(fields ?? NO_FIELDS, entered), [fields, entered]);
  const setField = (id: string, value: string) => {
    const next = { ...(formDrafts.get(draftKey) ?? entered), [id]: value };
    formDrafts.set(draftKey, next);
    setTyped({ key: draftKey, entered: next });
  };

  async function submitForm(e: React.FormEvent) {
    e.preventDefault();
    if (busy || !entry.version) return;
    setBusy(true);
    try {
      await sendSurfaceAnswer(entry, answerRoute, formValues);
      formDrafts.delete(draftKey);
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
        <div className="flex items-center gap-1 shrink-0">
          {entry.scope && answerRoute === "session" && (
            // A form in a panel, waiting in this timeline: say where else it shows.
            <span data-surface-scope={entry.scope} title={`${scopeLabel(entry.scope)} 화면 · ${entry.slot ?? ""}`} className="min-w-0">
              <Badge className="text-[10.5px] max-w-[14rem] truncate">
                {scopeLabel(entry.scope)} · {entry.slot}
              </Badge>
            </span>
          )}
          <Badge className="text-[10.5px]">
            {entry.state === "pending" ? "응답 대기" : entry.state === "retired" ? "완료됨" : entry.kind}
          </Badge>
        </div>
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
          <form onSubmit={submitForm} data-answer-route={answerRoute} className="space-y-3">
            {doc.fields.map((field) => {
              if (field.type === "checkbox") {
                return (
                  <label key={field.id} className="flex items-center gap-2 text-[12px] text-text cursor-pointer">
                    <input
                      type="checkbox"
                      checked={formValues[field.id] === "true"}
                      onChange={(e) => setField(field.id, e.target.checked ? "true" : "false")}
                      className="accent-accent"
                    />
                    <span>{field.label}</span>
                  </label>
                );
              }
              if (field.type === "select" && field.options && field.options.length > 0) {
                return (
                  <div key={field.id} className="space-y-1">
                    <label className="text-[12px] font-medium text-text">{field.label}</label>
                    <Select
                      value={formValues[field.id] ?? field.options[0]}
                      onChange={(e) => setField(field.id, e.target.value)}
                      className="w-full"
                    >
                      {field.options.map((opt) => (
                        <option key={opt} value={opt}>{opt}</option>
                      ))}
                    </Select>
                  </div>
                );
              }
              if (field.options && field.options.length > 0) {
                return (
                  <div key={field.id} className="space-y-1">
                    <div className="text-[12px] font-medium text-text">{field.label}</div>
                    <div className="flex flex-wrap gap-1.5">
                      {field.options.map((opt) => {
                        const active = formValues[field.id] === opt;
                        return (
                          <button
                            key={opt}
                            type="button"
                            onClick={() => setField(field.id, opt)}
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
                  </div>
                );
              }
              return (
                <div key={field.id} className="space-y-1">
                  <label className="text-[12px] font-medium text-text">{field.label}</label>
                  <Input
                    value={formValues[field.id] ?? ""}
                    onChange={(e) => setField(field.id, e.target.value)}
                    placeholder={`${field.label} 입력`}
                    required
                  />
                </div>
              );
            })}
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
  if (block.kind === "heading") {
    return (
      <div className="pt-1">
        <div className="text-[13px] font-semibold text-text">{block.label}</div>
        {block.text && <div className="text-[12px] text-dim mt-0.5">{block.text}</div>}
      </div>
    );
  }
  if (block.kind === "metric") {
    return (
      <div className="rounded-md bg-panel2/60 border border-border p-2.5">
        <div className="text-[11px] text-dim">{block.label}</div>
        <div className="text-[18px] font-bold font-mono text-text mt-0.5">{block.text}</div>
      </div>
    );
  }
  if (block.kind === "badge" || block.kind === "status") {
    return (
      <div className="inline-flex items-center gap-1.5 rounded-md bg-panel2/60 border border-border px-2.5 py-1.5">
        <span className="text-[11px] text-dim">{block.label}</span>
        <Badge className="text-[11px] text-text">{block.text}</Badge>
      </div>
    );
  }
  if (block.kind === "progress" && block.value !== undefined) {
    const pct = Math.min(100, Math.max(0, block.value));
    return (
      <div className="rounded-md bg-panel2/50 border border-border p-2.5 space-y-1.5">
        <div className="flex items-center justify-between text-[12px]">
          <span className="font-medium text-text">{block.label}</span>
          <span className="font-mono text-accent">{pct.toFixed(0)}%</span>
        </div>
        <div className="h-2 rounded-full bg-panel3 overflow-hidden">
          <div className="h-full rounded-full bg-accent" style={{ width: `${pct}%` }} />
        </div>
      </div>
    );
  }
  if (block.kind === "checklist" && block.items) {
    return (
      <div className="rounded-md bg-panel2/40 border border-border p-2.5 space-y-1.5">
        <div className="text-[12px] font-semibold text-text">{block.label}</div>
        {block.items.map((it, idx) => (
          <div key={idx} className="flex items-start gap-2 text-[12px]">
            {it.done ? (
              <CheckSquare size={14} className="text-success shrink-0 mt-0.5" />
            ) : (
              <Square size={14} className="text-faint shrink-0 mt-0.5" />
            )}
            <span className={it.done ? "text-dim line-through" : "text-text"}>{it.label}</span>
          </div>
        ))}
      </div>
    );
  }
  if ((block.kind === "file" || block.kind === "diff" || block.kind === "code") && block.path) {
    return (
      <button
        type="button"
        onClick={() => onJump(workspaceId, block.path!, { diff: block.kind === "diff" })}
        className="inline-flex items-center gap-1.5 px-2.5 py-1.5 rounded-md bg-panel2 border border-border hover:border-accent text-[12px] font-mono text-accent cursor-pointer text-left"
      >
        <FileCode2 size={13} className="shrink-0" />
        <span className="truncate">{block.label}: {block.path}</span>
      </button>
    );
  }
  if ((block.kind === "comparison" || block.kind === "bar" || block.kind === "line" || block.kind === "pie") && block.points) {
    const maxVal = Math.max(1, ...block.points.map((p) => p.value));
    const colors = ["var(--color-accent)", "var(--color-success)", "var(--color-violet)", "var(--color-warning)"];
    return (
      <div className="rounded-md bg-panel2/40 border border-border p-2.5 space-y-2">
        <div className="text-[12px] font-semibold text-text">{block.label}</div>
        <div className="space-y-1.5">
          {block.points.map((pt, i) => (
            <div key={pt.label} className="space-y-0.5">
              <div className="flex justify-between text-[11px] text-dim">
                <span>{pt.label}</span>
                <span className="font-mono text-text">{pt.value}</span>
              </div>
              <div className="h-2 rounded-full bg-panel3 overflow-hidden">
                <div
                  className="h-full rounded-full"
                  style={{
                    width: `${Math.min(100, Math.max(2, (pt.value / maxVal) * 100))}%`,
                    backgroundColor: colors[i % colors.length],
                  }}
                />
              </div>
            </div>
          ))}
        </div>
      </div>
    );
  }
  if (block.kind === "series" && block.labels && block.series && block.series.length > 0) {
    const allVals = block.series.flatMap((s) => s.values);
    const maxVal = Math.max(1, ...allVals);
    const colors = ["var(--color-accent)", "var(--color-success)", "var(--color-violet)", "var(--color-warning)"];
    return (
      <div className="rounded-md bg-panel2/40 border border-border p-2.5 space-y-2">
        <div className="flex items-center justify-between text-[12px]">
          <span className="font-semibold text-text">{block.label}</span>
          {block.unit && <span className="text-[11px] text-faint font-mono">{block.unit}</span>}
        </div>
        <div className="flex flex-wrap gap-2 text-[11px] text-dim">
          {block.series.map((s, si) => (
            <span key={s.label} className="inline-flex items-center gap-1">
              <span className="h-2 w-2 rounded-full" style={{ backgroundColor: colors[si % colors.length] }} />
              {s.label}
            </span>
          ))}
        </div>
        <div className="space-y-1.5">
          {block.labels.map((label, li) => (
            <div key={li} className="space-y-0.5">
              <div className="flex justify-between text-[11px] text-dim">
                <span>{label}</span>
                <span className="font-mono">
                  {block.series!.map((s) => `${s.values[li] ?? 0}`).join(" / ")}
                  {block.unit ? ` ${block.unit}` : ""}
                </span>
              </div>
              <div className="flex flex-col gap-0.5">
                {block.series!.map((s, si) => (
                  <div key={s.label} className="h-2 rounded-full bg-panel3 overflow-hidden">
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
  return (
    <div className="rounded-md bg-panel2/35 border border-border p-2.5 text-[12.5px] text-dim whitespace-pre-wrap">
      {block.label && <div className="font-semibold text-text mb-0.5">{block.label}</div>}
      {block.text}
    </div>
  );
}
