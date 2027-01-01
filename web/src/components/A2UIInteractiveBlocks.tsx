import { useMemo, useState } from "react";
import { Check, MessageSquarePlus, Plus, Trash2, Trophy } from "lucide-react";
import { interpolateA2UIText, type A2UIState } from "../lib/a2ui-expr";
import type { SurfaceBlock, SurfaceCardAction } from "../lib/types";
import { cn } from "../lib/utils";
import { Button, Input } from "../ui/primitives";
import { OPTION, OPTION_OFF, OPTION_ON, TILE, TILE_SHAPE, TILE_TITLE } from "./a2ui-tile";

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
    <div data-a2ui-block="slider" className={cn(TILE, "space-y-1.5")}>
      <div className="flex items-baseline justify-between gap-2">
        <span className={TILE_TITLE}>{block.label}</span>
        <span className="text-accent tabular-nums">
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
      <div className="flex justify-between text-12 text-dim tabular-nums">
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
    <div data-a2ui-block="choice" className={cn(TILE, "space-y-2")}>
      <div className={TILE_TITLE}>{block.label}</div>
      <div className="flex flex-wrap gap-1.5">
        {options.map((opt) => {
          const active = multi ? selectedList.includes(opt) : String(current ?? "") === opt;
          return (
            <button
              key={opt}
              type="button"
              aria-pressed={active}
              onClick={() => toggle(opt)}
              className={cn(OPTION, active ? OPTION_ON : OPTION_OFF)}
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
      className={cn(TILE, "flex items-center justify-between gap-3 cursor-pointer")}
    >
      <span className="min-w-0">
        <span className={TILE_TITLE}>{block.label}</span>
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
    <div data-a2ui-block="editable_table" className="col-span-full min-w-0 space-y-1.5">
      <div className="flex items-center justify-between gap-2">
        <span className={TILE_TITLE}>{block.label}</span>
        <Button size="24" variant="ghost" className="touch-hit" onClick={addRow}>
          <Plus size={12} /> 행 추가
        </Button>
      </div>
      <div className="overflow-x-auto">
        <table className="w-full border-collapse text-13">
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
                        className="w-full rounded border border-transparent bg-transparent px-1.5 py-0.5 pointer-coarse:py-2 text-13 text-text tabular-nums outline-none hover:border-border focus:border-accent"
                      />
                    </td>
                  );
                })}
                <td className="border border-border p-1 text-center">
                  <button
                    type="button"
                    aria-label={`${ri + 1}행 삭제`}
                    onClick={() => removeRow(ri)}
                    className="touch-hit text-faint hover:text-danger cursor-pointer"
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

const RISK = { low: "낮음", medium: "보통", high: "높음" };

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
    <div data-a2ui-block="plan" className="col-span-full min-w-0 space-y-2">
      <div className="flex items-baseline justify-between gap-2">
        <span className={TILE_TITLE}>{block.label}</span>
        <span className="text-12 text-dim tabular-nums">{steps.length}단계</span>
      </div>
      <ol className="divide-y divide-border border-y border-border">
        {steps.map((step, idx) => (
          <li key={`${step.title}:${idx}`} className="space-y-1 py-2.5">
            <div className="flex flex-wrap items-baseline gap-x-2 gap-y-0.5">
              <span className="w-[16px] shrink-0 text-right text-12 text-dim tabular-nums">{idx + 1}</span>
              <span className={cn("min-w-0", TILE_TITLE)}>{step.title}</span>
              {step.risk && (
                <span className={cn("text-12", step.risk === "high" ? "text-danger" : step.risk === "medium" ? "text-warning" : "text-success")}>
                  위험: {RISK[step.risk]}
                </span>
              )}
              {step.estimate && <span className="text-12 text-dim tabular-nums">{step.estimate}</span>}
              {onAction && (
                <button
                  type="button"
                  onClick={() => setOpenComment((cur) => (cur === idx ? null : idx))}
                  className="touch-hit ml-auto inline-flex items-center gap-1 text-12 text-dim hover:text-text cursor-pointer"
                >
                  <MessageSquarePlus size={12} className="self-center" />
                  <span>{comments[idx]?.trim() ? "코멘트 있음" : "코멘트"}</span>
                </button>
              )}
            </div>
            {step.detail && <p className="pl-[23px] text-dim whitespace-pre-wrap">{step.detail}</p>}
            {step.files && step.files.length > 0 && (
              <div className="flex flex-wrap gap-x-3 gap-y-0.5 pl-[23px]">
                {step.files.map((file) => (
                  <button
                    key={file}
                    type="button"
                    onClick={() => onJump(workspaceId, file)}
                    className="touch-hit text-left font-mono text-12 text-accent hover:underline [overflow-wrap:anywhere] cursor-pointer"
                  >
                    {file}
                  </button>
                ))}
              </div>
            )}
            {openComment === idx && (
              <div className="pl-[23px] pt-1">
                <Input
                  size="32"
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
        <div className="space-y-2.5 pt-0.5">
          <Input size="32" value={note} onChange={(e) => setNote(e.target.value)} placeholder="전체 추가 의견 (선택)…" />
          <div className="flex flex-wrap gap-2">
            <Button size="32" variant="primary" className="touch-hit" disabled={submitted} onClick={() => submit(true)}>
              {submitted && <Check size={12} />}
              <span>{submitted ? "승인 전송됨" : block.submitLabel || "계획 승인 후 진행"}</span>
            </Button>
            <Button size="32" variant="secondary" className="touch-hit" onClick={() => submit(false)}>
              입력창에서 수정 요청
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
    <div data-a2ui-block="decision" className="col-span-full min-w-0 space-y-2.5">
      <div className="flex flex-wrap items-baseline justify-between gap-x-3">
        <span className={TILE_TITLE}>{block.label}</span>
        {winner && (
          <span className="inline-flex items-center gap-1 text-12 font-medium text-success">
            <Trophy size={12} /> 1위: {winner}
          </span>
        )}
      </div>

      {/* Criteria weight sliders */}
      <div className="space-y-1.5">
        <div className="text-12 text-dim">기준별 가중치 조절 (1~5)</div>
        <div className="grid grid-cols-1 @[420px]:grid-cols-2 gap-x-6 gap-y-1.5">
          {criteria.map((c, idx) => (
            <label key={c} className="flex items-center gap-2 pointer-coarse:min-h-[44px]">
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
              <span className="w-4 text-right text-accent tabular-nums">{weights[idx] ?? 3}</span>
            </label>
          ))}
        </div>
      </div>

      {/* Ranked options */}
      <div className="grid grid-cols-1 @[420px]:grid-cols-2 gap-2">
        {ranked.map(({ opt, weighted }, rankIdx) => {
          const isTop = rankIdx === 0;
          return (
            <div
              key={opt.name}
              data-decision-option={opt.name}
              className={cn(TILE_SHAPE, isTop ? "bg-accent/10" : "bg-panel2", "flex flex-col gap-1.5")}
            >
              <div className="flex items-baseline justify-between gap-2">
                <span className={TILE_TITLE}>{opt.name}</span>
                <span className="shrink-0 font-medium text-accent tabular-nums">{weighted.toFixed(2)} / 5</span>
              </div>
              <div className="flex flex-wrap gap-x-2.5 text-12 text-dim tabular-nums">
                {criteria.map((c, ci) => (
                  <span key={c}>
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
                // At the foot of the tile, so the buttons of two that differ in length stand in a line.
                <div className="mt-auto pt-1">
                  <Button
                    size="32"
                    variant={isTop ? "primary" : "secondary"}
                    onClick={() => choose(opt.name)}
                    className="touch-hit w-full"
                  >
                    {picked === opt.name && <Check size={12} />}
                    <span className="truncate">{picked === opt.name ? "선택됨" : `${opt.name} 선택`}</span>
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
    <div data-a2ui-block="actions" className="col-span-full space-y-1.5">
      {label && <div className="text-12 text-dim">{label}</div>}
      <div className="flex flex-wrap gap-2">
        {actions.map((act) => {
          const resolvedLabel = interpolateA2UIText(act.label, state);
          const resolvedText = interpolateA2UIText(act.text || act.label, state);
          const mode = act.mode ?? "send";
          const isQueued = mode === "queue" && queued.includes(resolvedText);
          return (
            <Button
              key={act.id}
              size="32"
              className="touch-hit"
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
