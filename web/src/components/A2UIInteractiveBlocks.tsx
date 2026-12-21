import { useMemo, useState } from "react";
import { Check, CheckCircle2, MessageSquarePlus, Plus, Scale, Send, SlidersHorizontal, Trash2, Trophy } from "lucide-react";
import { interpolateA2UIText, type A2UIState } from "../lib/a2ui-expr";
import type { SurfaceBlock, SurfaceCardAction } from "../lib/types";
import { cn } from "../lib/utils";
import { Badge, Button, Input } from "../ui/primitives";

export interface InlineCardActionEvent {
  mode: "send" | "prefill";
  text: string;
}

export function SliderBlockView({
  block,
  state,
  setStateKey,
}: {
  block: SurfaceBlock;
  state: A2UIState;
  setStateKey: (key: string, value: unknown) => void;
}) {
  const bind = block.bind ?? "";
  const min = block.min ?? 0;
  const max = block.max ?? 100;
  const step = block.step ?? 1;
  const raw = state[bind];
  const current = typeof raw === "number" && Number.isFinite(raw) ? raw : min;

  return (
    <div data-a2ui-block="slider" className="rounded-md bg-panel2/45 border border-border p-2.5 space-y-1.5">
      <div className="flex items-center justify-between gap-2 text-[12px]">
        <span className="font-medium text-text">{block.label}</span>
        <span className="font-mono text-accent tabular-nums">
          {current}
          {block.unit ? ` ${block.unit}` : ""}
        </span>
      </div>
      <input
        type="range"
        aria-label={block.label}
        min={min}
        max={max}
        step={step}
        value={current}
        onChange={(e) => setStateKey(bind, Number(e.target.value))}
        className="w-full accent-accent cursor-pointer"
      />
      <div className="flex justify-between text-[12px] font-mono text-faint tabular-nums">
        <span>{min}</span>
        <span>{max}</span>
      </div>
    </div>
  );
}

export function ChoiceBlockView({
  block,
  state,
  setStateKey,
}: {
  block: SurfaceBlock;
  state: A2UIState;
  setStateKey: (key: string, value: unknown) => void;
}) {
  const bind = block.bind ?? "";
  const options = block.options ?? [];
  const multi = Boolean(block.multiselect);
  const current = state[bind];
  const selectedList = Array.isArray(current) ? current.map(String) : [];

  function toggle(opt: string) {
    if (!multi) {
      setStateKey(bind, opt);
      return;
    }
    const next = selectedList.includes(opt) ? selectedList.filter((v) => v !== opt) : [...selectedList, opt];
    setStateKey(bind, next);
  }

  return (
    <div data-a2ui-block="choice" className="rounded-md bg-panel2/45 border border-border p-2.5 space-y-1.5">
      <div className="text-[12px] font-medium text-text">{block.label}</div>
      <div className="flex flex-wrap gap-1.5">
        {options.map((opt) => {
          const active = multi ? selectedList.includes(opt) : String(current ?? "") === opt;
          return (
            <button
              key={opt}
              type="button"
              aria-pressed={active}
              onClick={() => toggle(opt)}
              className={cn(
                "px-2.5 py-1 rounded-md border text-[12px] cursor-pointer transition-colors",
                active ? "bg-accent/18 border-accent text-text font-medium" : "bg-panel border-border text-dim hover:text-text",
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

export function ToggleBlockView({
  block,
  state,
  setStateKey,
}: {
  block: SurfaceBlock;
  state: A2UIState;
  setStateKey: (key: string, value: unknown) => void;
}) {
  const bind = block.bind ?? "";
  const checked = Boolean(state[bind]);
  return (
    <label
      data-a2ui-block="toggle"
      className="flex items-center justify-between gap-2 rounded-md bg-panel2/45 border border-border px-2.5 py-2 text-[12px] cursor-pointer"
    >
      <span className="min-w-0">
        <span className="font-medium text-text">{block.label}</span>
        {block.text && <span className="ml-1.5 text-dim">{block.text}</span>}
      </span>
      <input
        type="checkbox"
        checked={checked}
        onChange={(e) => setStateKey(bind, e.target.checked)}
        className="accent-accent h-4 w-4 shrink-0 cursor-pointer"
      />
    </label>
  );
}

export function EditableTableBlockView({
  block,
  state,
  setStateKey,
}: {
  block: SurfaceBlock;
  state: A2UIState;
  setStateKey: (key: string, value: unknown) => void;
}) {
  const bind = block.bind ?? "";
  const keys = block.keys ?? [];
  const rows = Array.isArray(state[bind]) ? (state[bind] as Record<string, unknown>[]) : [];

  function updateCell(rowIdx: number, key: string, raw: string) {
    const next = rows.map((row, i) => {
      if (i !== rowIdx) return row;
      const prev = row[key];
      const val = typeof prev === "number" ? (raw.trim() === "" ? 0 : Number(raw)) : raw;
      return { ...row, [key]: typeof val === "number" && !Number.isFinite(val) ? 0 : val };
    });
    setStateKey(bind, next);
  }

  function addRow() {
    if (rows.length >= 50) return;
    const template = rows[0] ?? {};
    const fresh: Record<string, unknown> = {};
    for (const k of keys) {
      fresh[k] = typeof template[k] === "number" ? 0 : "";
    }
    setStateKey(bind, [...rows, fresh]);
  }

  function removeRow(idx: number) {
    setStateKey(bind, rows.filter((_, i) => i !== idx));
  }

  return (
    <div data-a2ui-block="editable_table" className="rounded-md bg-panel2/35 border border-border p-2.5 space-y-2">
      <div className="flex items-center justify-between gap-2 text-[12px]">
        <span className="font-semibold text-text">{block.label}</span>
        <button
          type="button"
          onClick={addRow}
          className="inline-flex items-center gap-1 px-2 py-0.5 rounded border border-border bg-panel hover:border-accent text-[12px] text-dim hover:text-text cursor-pointer"
        >
          <Plus size={12} /> 행 추가
        </button>
      </div>
      <div className="overflow-x-auto">
        <table className="w-full border-collapse text-[12px]">
          <thead>
            <tr>
              {keys.map((k) => (
                <th key={k} className="border border-border bg-panel2 px-2 py-1 text-left font-semibold text-text">
                  {k}
                </th>
              ))}
              <th className="border border-border bg-panel2 w-8" aria-label="삭제" />
            </tr>
          </thead>
          <tbody>
            {rows.map((row, ri) => (
              <tr key={ri}>
                {keys.map((k) => {
                  const val = row[k];
                  const isNum = typeof val === "number";
                  return (
                    <td key={k} className="border border-border p-1">
                      <input
                        type={isNum ? "number" : "text"}
                        aria-label={`${k} ${ri + 1}행`}
                        value={val === undefined || val === null ? "" : String(val)}
                        onChange={(e) => updateCell(ri, k, e.target.value)}
                        className="w-full bg-panel rounded px-1.5 py-0.5 text-[12px] text-text outline-none border border-transparent focus:border-accent font-mono"
                      />
                    </td>
                  );
                })}
                <td className="border border-border p-1 text-center">
                  <button
                    type="button"
                    aria-label={`${ri + 1}행 삭제`}
                    onClick={() => removeRow(ri)}
                    className="text-faint hover:text-danger cursor-pointer"
                  >
                    <Trash2 size={12} />
                  </button>
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>
    </div>
  );
}

export function PlanBlockView({
  block,
  workspaceId,
  onJump,
  onAction,
}: {
  block: SurfaceBlock;
  workspaceId: string;
  onJump: (wsId: string, path: string, opts?: { line?: number; diff?: boolean }) => void;
  onAction?: (event: InlineCardActionEvent) => void;
}) {
  const steps = block.planSteps ?? [];
  const [comments, setComments] = useState<Record<number, string>>({});
  const [openComment, setOpenComment] = useState<number | null>(null);
  const [note, setNote] = useState("");
  const [submitted, setSubmitted] = useState(false);

  function submit(approve: boolean) {
    if (!onAction) return;
    const lines: string[] = [approve ? `[계획 승인] ${block.label}` : `[계획 수정 요청] ${block.label}`];
    for (const [idxStr, text] of Object.entries(comments)) {
      const trimmed = text.trim();
      if (!trimmed) continue;
      const idx = Number(idxStr);
      lines.push(`- 단계 ${idx + 1} (${steps[idx]?.title ?? ""}): ${trimmed}`);
    }
    if (note.trim()) lines.push(`- 추가 의견: ${note.trim()}`);
    onAction({ mode: approve ? "send" : "prefill", text: lines.join("\n") });
    if (approve) setSubmitted(true);
  }

  return (
    <div data-a2ui-block="plan" className="rounded-md bg-panel2/40 border border-border p-2.5 space-y-2.5">
      <div className="flex items-center justify-between gap-2 text-[12px]">
        <span className="font-semibold text-text">{block.label}</span>
        <span className="text-faint tabular-nums">{steps.length}단계</span>
      </div>
      <ol className="space-y-2">
        {steps.map((step, idx) => (
          <li key={`${step.title}:${idx}`} className="rounded-md border border-border bg-panel/70 p-2 space-y-1 text-[12px]">
            <div className="flex flex-wrap items-center gap-1.5">
              <span className="inline-flex h-5 w-5 items-center justify-center rounded-full bg-accent/15 text-accent font-mono font-semibold shrink-0">
                {idx + 1}
              </span>
              <span className="font-semibold text-text">{step.title}</span>
              {step.risk && (
                <Badge
                  className={cn(
                    "text-[12px]",
                    step.risk === "high" ? "text-danger" : step.risk === "medium" ? "text-warning" : "text-success",
                  )}
                >
                  위험: {step.risk}
                </Badge>
              )}
              {step.estimate && <span className="font-mono text-faint">{step.estimate}</span>}
              {onAction && (
                <button
                  type="button"
                  onClick={() => setOpenComment((cur) => (cur === idx ? null : idx))}
                  className="ml-auto inline-flex items-center gap-1 text-dim hover:text-text cursor-pointer"
                >
                  <MessageSquarePlus size={12} />
                  <span>{comments[idx]?.trim() ? "코멘트 있음" : "코멘트"}</span>
                </button>
              )}
            </div>
            {step.detail && <p className="text-dim whitespace-pre-wrap pl-6">{step.detail}</p>}
            {step.files && step.files.length > 0 && (
              <div className="flex flex-wrap gap-1.5 pl-6">
                {step.files.map((file) => (
                  <button
                    key={file}
                    type="button"
                    onClick={() => onJump(workspaceId, file)}
                    className="rounded border border-border bg-panel2 px-1.5 py-0.5 font-mono text-[12px] text-accent hover:underline cursor-pointer"
                  >
                    {file}
                  </button>
                ))}
              </div>
            )}
            {openComment === idx && (
              <div className="pl-6 pt-1">
                <Input
                  value={comments[idx] ?? ""}
                  onChange={(e) => setComments((prev) => ({ ...prev, [idx]: e.target.value }))}
                  placeholder="이 단계에 대한 의견을 입력하세요…"
                />
              </div>
            )}
          </li>
        ))}
      </ol>
      {onAction && (
        <div className="space-y-2 pt-1 border-t border-border/60">
          <Input value={note} onChange={(e) => setNote(e.target.value)} placeholder="전체 추가 의견 (선택)…" />
          <div className="flex flex-wrap justify-end gap-1.5">
            <Button type="button" size="xs" variant="secondary" onClick={() => submit(false)}>
              입력창에서 수정 요청
            </Button>
            <Button type="button" size="xs" variant="primary" disabled={submitted} onClick={() => submit(true)}>
              {submitted ? <CheckCircle2 size={12} /> : <Send size={12} />}
              <span>{submitted ? "승인 전송됨" : block.submitLabel || "계획 승인 후 진행"}</span>
            </Button>
          </div>
        </div>
      )}
    </div>
  );
}

export function DecisionBlockView({
  block,
  onAction,
}: {
  block: SurfaceBlock;
  onAction?: (event: InlineCardActionEvent) => void;
}) {
  const criteria = block.criteria ?? [];
  const [weights, setWeights] = useState<number[]>(() => criteria.map(() => 3));
  const [picked, setPicked] = useState<string | null>(null);

  const ranked = useMemo(() => {
    const options = block.decisionOptions ?? [];
    const totalWeight = Math.max(1, weights.reduce((a, b) => a + b, 0));
    return options
      .map((opt) => {
        const weighted = opt.scores.reduce((sum, score, idx) => sum + score * (weights[idx] ?? 3), 0) / totalWeight;
        return { opt, weighted };
      })
      .sort((a, b) => b.weighted - a.weighted);
  }, [block.decisionOptions, weights]);

  const winner = ranked[0]?.opt.name ?? "";

  function choose(name: string) {
    if (!onAction) return;
    setPicked(name);
    const weightSummary = criteria.map((c, i) => `${c}=${weights[i] ?? 3}`).join(", ");
    onAction({
      mode: "send",
      text: `[결정 선택] ${block.label}: "${name}" 선택 (가중치: ${weightSummary})`,
    });
  }

  return (
    <div data-a2ui-block="decision" className="rounded-md bg-panel2/40 border border-border p-2.5 space-y-2.5">
      <div className="flex items-center justify-between gap-2 text-[12px]">
        <span className="inline-flex items-center gap-1.5 font-semibold text-text">
          <Scale size={13} className="text-accent shrink-0" />
          <span>{block.label}</span>
        </span>
        {winner && (
          <span className="inline-flex items-center gap-1 text-success font-medium">
            <Trophy size={12} /> 1위: {winner}
          </span>
        )}
      </div>

      {/* Criteria weight sliders */}
      <div className="rounded-md bg-panel/70 border border-border p-2 space-y-1.5">
        <div className="flex items-center gap-1.5 text-[12px] text-dim font-medium">
          <SlidersHorizontal size={12} /> 기준별 가중치 조절 (1~5)
        </div>
        <div className="grid grid-cols-1 sm:grid-cols-2 gap-2">
          {criteria.map((c, idx) => (
            <label key={c} className="flex items-center gap-2 text-[12px]">
              <span className="text-text truncate min-w-[72px]">{c}</span>
              <input
                type="range"
                aria-label={`${c} 가중치`}
                min={1}
                max={5}
                step={1}
                value={weights[idx] ?? 3}
                onChange={(e) =>
                  setWeights((prev) => prev.map((w, i) => (i === idx ? Number(e.target.value) : w)))
                }
                className="flex-1 accent-accent cursor-pointer"
              />
              <span className="font-mono text-accent tabular-nums w-4 text-right">{weights[idx] ?? 3}</span>
            </label>
          ))}
        </div>
      </div>

      {/* Ranked options */}
      <div className="grid grid-cols-1 sm:grid-cols-2 gap-2">
        {ranked.map(({ opt, weighted }, rankIdx) => {
          const isTop = rankIdx === 0;
          return (
            <div
              key={opt.name}
              data-decision-option={opt.name}
              className={cn(
                "rounded-md border p-2.5 space-y-1.5 text-[12px]",
                isTop ? "border-accent/60 bg-accent/8" : "border-border bg-panel/70",
              )}
            >
              <div className="flex items-center justify-between gap-2">
                <span className="font-semibold text-text">{opt.name}</span>
                <span className="font-mono font-bold text-accent tabular-nums">{weighted.toFixed(2)} / 5</span>
              </div>
              <div className="flex flex-wrap gap-1 text-[12px] text-dim">
                {criteria.map((c, ci) => (
                  <span key={c} className="rounded bg-panel2 px-1.5 py-0.5 font-mono">
                    {c} {opt.scores[ci]}
                  </span>
                ))}
              </div>
              {opt.pros && opt.pros.length > 0 && (
                <ul className="space-y-0.5 text-success">
                  {opt.pros.map((p, i) => (
                    <li key={i}>+ {p}</li>
                  ))}
                </ul>
              )}
              {opt.cons && opt.cons.length > 0 && (
                <ul className="space-y-0.5 text-danger">
                  {opt.cons.map((c, i) => (
                    <li key={i}>- {c}</li>
                  ))}
                </ul>
              )}
              {onAction && (
                <div className="pt-1">
                  <Button
                    type="button"
                    size="xs"
                    variant={isTop ? "primary" : "secondary"}
                    onClick={() => choose(opt.name)}
                    className="w-full"
                  >
                    {picked === opt.name ? <Check size={12} /> : <Send size={12} />}
                    <span>{picked === opt.name ? "선택됨" : `${opt.name} 선택`}</span>
                  </Button>
                </div>
              )}
            </div>
          );
        })}
      </div>
    </div>
  );
}

export function ActionBarView({
  label,
  actions,
  state,
  queued,
  onQueue,
  onDispatch,
}: {
  label?: string;
  actions: SurfaceCardAction[];
  state: A2UIState;
  queued: string[];
  onQueue: (text: string) => void;
  onDispatch: (event: InlineCardActionEvent) => void;
}) {
  return (
    <div data-a2ui-block="actions" className="space-y-1.5">
      {label && <div className="text-[12px] font-medium text-dim">{label}</div>}
      <div className="flex flex-wrap gap-1.5">
        {actions.map((act) => {
          const resolvedLabel = interpolateA2UIText(act.label, state);
          const resolvedText = interpolateA2UIText(act.text || act.label, state);
          const mode = act.mode ?? "send";
          const isQueued = mode === "queue" && queued.includes(resolvedText);
          return (
            <Button
              key={act.id}
              type="button"
              size="xs"
              variant={act.variant === "primary" ? "primary" : act.variant === "destructive" ? "danger" : "secondary"}
              data-a2ui-action={act.id}
              data-a2ui-action-mode={mode}
              onClick={() => {
                if (mode === "queue") {
                  onQueue(resolvedText);
                } else {
                  onDispatch({ mode, text: resolvedText });
                }
              }}
            >
              {isQueued && <Check size={12} />}
              <span>{resolvedLabel}</span>
            </Button>
          );
        })}
      </div>
    </div>
  );
}
