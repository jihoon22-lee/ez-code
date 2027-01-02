import { lazy, memo, Suspense, useCallback, useEffect, useId, useMemo, useState } from "react";
import {
  AlertCircle,
  AlertTriangle,
  ArrowDown,
  ArrowUp,
  ArrowUpDown,
  Check,
  CheckCircle2,
  CheckSquare,
  ChevronDown,
  ChevronRight,
  Circle,
  Copy,
  FileCode2,
  FileDiff,
  Info,
  Search,
  Square,
  Wrench,
  X,
  XCircle,
} from "lucide-react";
import { ApiError } from "../lib/api";
import { evaluateA2UIExpr, formatA2UIValue, interpolateA2UIText, type A2UIState } from "../lib/a2ui-expr";
import { formWaits } from "../lib/card-sights";
import { writeClipboard } from "../lib/conversation-actions";
import { extractFencedLangs, renderMarkdownHtml, subscribeShikiReady } from "../lib/markdown";
import { scopeLabel } from "../lib/scoped-surfaces";
import { formDraftKey, formDrafts, formValuesFor, type SurfaceField } from "../lib/surface-form";
import type { GeneratedSurfaceEntry, SurfaceBlock, SurfaceSeverity, SurfaceTone } from "../lib/types";
import { cn } from "../lib/utils";
import { sendSurfaceAnswer } from "../store/scoped-surfaces";
import { toast } from "../store/toast-store";
import { useUI } from "../store/ui-store";
import { Elapsed } from "../ui/elapsed";
import { Button, IconButton, Input, Select } from "../ui/primitives";
import { OPEN_PART, OPTION, OPTION_OFF, OPTION_ON, TILE, TILE_SHAPE, TILE_TITLE } from "./a2ui-tile";
import { WAITING_EDGE } from "./approval/CardHead";
import { BarChartBlock, ComparisonBlock, LineChartBlock, PieChartBlock, SeriesChartBlock } from "./A2UICharts";
import {
  ActionBarView,
  ChoiceBlockView,
  DecisionBlockView,
  EditableTableBlockView,
  PlanBlockView,
  SliderBlockView,
  ToggleBlockView,
  type InlineCardActionEvent,
} from "./A2UIInteractiveBlocks";

const LazyMermaidDiagram = lazy(() => import("./MermaidDiagram"));

const NOTHING_ENTERED: Readonly<Record<string, string>> = {};
const NO_FIELDS: readonly SurfaceField[] = [];

/** The parts side by side, as many as fit into the card: it can stand in a narrow pane of a wide window. */
const GRID = {
  1: "grid gap-2",
  2: "grid gap-2 @[420px]:grid-cols-2",
  3: "grid gap-2 @[420px]:grid-cols-2 @[640px]:grid-cols-3",
  4: "grid gap-2 @[420px]:grid-cols-2 @[640px]:grid-cols-4",
};

function toneStyles(tone?: SurfaceTone) {
  switch (tone) {
    case "good":
      return { bg: "bg-success/8", text: "text-success", bar: "bg-success" };
    case "warn":
      return { bg: "bg-warning/8", text: "text-warning", bar: "bg-warning" };
    case "bad":
      return { bg: "bg-danger/8", text: "text-danger", bar: "bg-danger" };
    case "info":
      return { bg: "bg-accent/8", text: "text-accent", bar: "bg-accent" };
    default:
      return { bg: "bg-panel2", text: "text-text", bar: "bg-accent" };
  }
}

function severityMeta(sev?: SurfaceSeverity): { label: string; cls: string } {
  switch (sev) {
    case "critical":
      return { label: "CRITICAL", cls: "bg-danger/10 text-danger" };
    case "high":
      return { label: "HIGH", cls: "bg-danger/10 text-danger" };
    case "medium":
      return { label: "MEDIUM", cls: "bg-warning/15 text-warning" };
    case "low":
      return { label: "LOW", cls: "bg-accent/10 text-accent" };
    case "info":
      return { label: "INFO", cls: "bg-panel3 text-dim" };
    default:
      return { label: "FINDING", cls: "bg-warning/15 text-warning" };
  }
}

export const RichCard = memo(function RichCard({
  entry,
  workspaceId,
  onSubmitted,
  onInlineAction,
  answerRoute = "session",
  inline = false,
}: {
  entry: GeneratedSurfaceEntry;
  workspaceId: string;
  onSubmitted?: () => void;
  /** Dispatches interactive actions from inline cards (Plan/Decision/Action buttons/inline forms). */
  onInlineAction?: (event: InlineCardActionEvent) => void;
  /** "panel": a form shown in the tools tab answers through the surface's own route. */
  answerRoute?: "session" | "panel";
  /** True when rendered directly from an inline ```a2ui markdown fence in a chat reply. */
  inline?: boolean;
}) {
  const jumpToFile = useUI((s) => s.jumpToFile);
  const [busy, setBusy] = useState(false);

  const doc = entry.document;

  // Client-side reactive local state for Tier B panels (e.g. sliders, choices, editable tables).
  const initialState = useMemo<A2UIState>(() => (doc?.state ? { ...doc.state } : {}), [doc?.state]);
  const [reactiveState, setReactiveState] = useState<{ key: string; values: A2UIState }>(() => ({
    key: entry.id,
    values: initialState,
  }));
  const cardState = reactiveState.key === entry.id ? reactiveState.values : initialState;
  const setStateKey = useCallback(
    (k: string, v: unknown) => {
      setReactiveState((prev) => ({
        key: entry.id,
        values: { ...(prev.key === entry.id ? prev.values : initialState), [k]: v },
      }));
    },
    [entry.id, initialState],
  );

  // Queued reply choices inside this card (combined when user clicks a send button).
  const [queuedItems, setQueuedItems] = useState<string[]>([]);
  const toggleQueued = useCallback((text: string) => {
    setQueuedItems((prev) => (prev.includes(text) ? prev.filter((item) => item !== text) : [...prev, text]));
  }, []);
  const dispatchAction = useCallback(
    (event: InlineCardActionEvent) => {
      if (!onInlineAction) return;
      if (event.mode === "send" && queuedItems.length > 0) {
        const combined = [...queuedItems, event.text].join("\n");
        setQueuedItems([]);
        onInlineAction({ mode: "send", text: combined });
        return;
      }
      onInlineAction(event);
    },
    [onInlineAction, queuedItems],
  );

  // What the user entered, per surface version. The values shown are derived
  // from it, so a refetch (a new `doc` object) never resets the form.
  const draftKey = formDraftKey(entry);
  const [typed, setTyped] = useState(() => ({ key: draftKey, entered: formDrafts.get(draftKey) ?? NOTHING_ENTERED }));
  const entered = typed.key === draftKey ? typed.entered : formDrafts.get(draftKey) ?? NOTHING_ENTERED;
  const fields = doc?.kind === "form" ? doc.fields : undefined;
  const formId = useId();
  const formValues = useMemo(() => formValuesFor(fields ?? NO_FIELDS, entered), [fields, entered]);
  const setField = (id: string, value: string) => {
    const next = { ...(formDrafts.get(draftKey) ?? entered), [id]: value };
    formDrafts.set(draftKey, next);
    setTyped({ key: draftKey, entered: next });
  };

  async function submitForm(e: React.FormEvent) {
    e.preventDefault();
    if (inline) {
      if (!onInlineAction || !fields) return;
      const lines = [`[${entry.title}]`];
      for (const field of fields) {
        lines.push(`- ${field.label}: ${formValues[field.id] ?? ""}`);
      }
      formDrafts.delete(draftKey);
      onInlineAction({ mode: "send", text: lines.join("\n") });
      return;
    }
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

  const panelGridClass =
    doc?.kind === "panel"
      ? doc.layout === "grid"
        ? GRID[3]
        : doc.layout === "row"
          ? GRID[2]
          : GRID[1]
      : "";

  const waits = formWaits(entry);
  return (
    <div
      data-rich-card={inline ? "inline" : "surface"}
      data-rich-kind={doc?.kind ?? entry.kind}
      {...(waits && { role: "group", "aria-label": entry.title, tabIndex: -1 })}
      className={cn("@container my-3 rounded-lg border overflow-hidden", waits ? WAITING_EDGE : "border-border bg-panel")}
    >
      <div className="flex flex-wrap items-baseline gap-x-3 gap-y-0.5 px-4 pt-3.5">
        <span className="min-w-0 text-14 font-semibold text-text [overflow-wrap:anywhere]">{entry.title}</span>
        {entry.scope && answerRoute === "session" && (
          // A form in a panel, waiting in this timeline: say where else it shows.
          <span data-surface-scope={entry.scope} title={`${scopeLabel(entry.scope)} 화면 · ${entry.slot ?? ""}`} className="min-w-0 truncate text-12 text-dim">
            {scopeLabel(entry.scope)} · {entry.slot}
          </span>
        )}
        {entry.state !== "ready" && (
          <span className="text-12 text-dim tabular-nums">
            {entry.state === "retired" ? "완료됨" : <><Elapsed since={entry.created} />째 기다림</>}
          </span>
        )}
      </div>

      <div className="space-y-3 px-4 pt-2.5 pb-3.5 text-13">
        {!doc ? (
          <p className="text-dim whitespace-pre-wrap">{entry.fallback}</p>
        ) : doc.kind === "table" && doc.columns && doc.rows ? (
          <SortableTableView columns={doc.columns} rows={doc.rows} />
        ) : doc.kind === "review" && doc.sections ? (
          <div className="space-y-3">
            {doc.sections.map((sec, i) => (
              <div key={i} className="space-y-1">
                <div className={TILE_TITLE}>{sec.title}</div>
                <SurfaceMarkdown text={sec.text} workspaceId={workspaceId} />
              </div>
            ))}
          </div>
        ) : doc.kind === "form" && doc.fields && (entry.state === "pending" || (inline && Boolean(onInlineAction))) ? (
          <form onSubmit={submitForm} data-answer-route={inline ? "inline" : answerRoute} className="space-y-3">
            {doc.fields.map((field, i) => {
              const isRequired = field.required !== false;
              // By number: an ID the agent made up may hold a space.
              const named = `${formId}-${i}`;
              if (field.type === "checkbox") {
                return (
                  <label key={field.id} className="flex items-center gap-2.5 touch:min-h-[44px] text-text cursor-pointer">
                    <input
                      type="checkbox"
                      checked={formValues[field.id] === "true"}
                      onChange={(e) => setField(field.id, e.target.checked ? "true" : "false")}
                      className="size-[14px] shrink-0 accent-accent"
                    />
                    <span>{field.label}</span>
                  </label>
                );
              }
              if (field.type === "slider" && field.min !== undefined && field.max !== undefined) {
                const numVal = Number(formValues[field.id] || field.min);
                return (
                  <div key={field.id} className="space-y-1.5">
                    <div className="flex items-center justify-between">
                      <label htmlFor={named} className="font-medium text-text">{field.label}</label>
                      <span className="font-mono text-text tabular-nums">{Number.isFinite(numVal) ? numVal : field.min}</span>
                    </div>
                    <input
                      id={named}
                      type="range"
                      min={field.min}
                      max={field.max}
                      step={field.step ?? 1}
                      value={Number.isFinite(numVal) ? numVal : field.min}
                      onChange={(e) => setField(field.id, e.target.value)}
                      className="w-full accent-accent cursor-pointer"
                    />
                  </div>
                );
              }
              if (field.type === "textarea") {
                return (
                  <div key={field.id} className="space-y-1.5">
                    <label htmlFor={named} className="block font-medium text-text">{field.label}</label>
                    <textarea
                      id={named}
                      rows={3}
                      value={formValues[field.id] ?? ""}
                      onChange={(e) => setField(field.id, e.target.value)}
                      placeholder={`${field.label} 입력`}
                      required={isRequired}
                      className="w-full rounded-md border border-border bg-bg px-2.5 py-1.5 text-13 text-text placeholder:text-faint outline-none focus:border-accent"
                    />
                  </div>
                );
              }
              if (field.type === "multiselect" && field.options && field.options.length > 0) {
                const chosen = (formValues[field.id] ?? "").split(",").map((s) => s.trim()).filter(Boolean);
                return (
                  <div key={field.id} className="space-y-1.5">
                    <div id={named} className="font-medium text-text">{field.label}</div>
                    <div role="group" aria-labelledby={named} className="flex flex-wrap gap-1.5">
                      {field.options.map((opt) => {
                        const active = chosen.includes(opt);
                        return (
                          <button
                            key={opt}
                            type="button"
                            onClick={() => {
                              const next = active ? chosen.filter((v) => v !== opt) : [...chosen, opt];
                              setField(field.id, next.join(", "));
                            }}
                            aria-pressed={active}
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
              if (field.type === "select" && field.options && field.options.length > 0) {
                return (
                  <div key={field.id} className="space-y-1.5">
                    <label htmlFor={named} className="block font-medium text-text">{field.label}</label>
                    <Select
                      id={named}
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
                  <div key={field.id} className="space-y-1.5">
                    <div id={named} className="font-medium text-text">{field.label}</div>
                    <div role="group" aria-labelledby={named} className="flex flex-wrap gap-1.5">
                      {field.options.map((opt) => {
                        const active = formValues[field.id] === opt;
                        return (
                          <button
                            key={opt}
                            type="button"
                            onClick={() => setField(field.id, opt)}
                            aria-pressed={active}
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
              return (
                <div key={field.id} className="space-y-1.5">
                  <label htmlFor={named} className="block font-medium text-text">{field.label}</label>
                  <Input
                    id={named}
                    value={formValues[field.id] ?? ""}
                    onChange={(e) => setField(field.id, e.target.value)}
                    placeholder={`${field.label} 입력`}
                    required={isRequired}
                  />
                </div>
              );
            })}
            <Button type="submit" variant="primary" disabled={busy}>
              {busy ? "전송 중…" : "보내기"}
            </Button>
          </form>
        ) : doc.kind === "panel" && doc.blocks ? (
          <div className={panelGridClass}>
            {doc.blocks.map((block, i) => (
              <BlockView
                key={`${block.kind}:${block.label}:${i}`}
                block={block}
                workspaceId={workspaceId}
                onJump={jumpToFile}
                state={cardState}
                setStateKey={setStateKey}
                queued={queuedItems}
                onQueue={toggleQueued}
                onAction={onInlineAction ? dispatchAction : undefined}
              />
            ))}
          </div>
        ) : (
          <p className="text-dim whitespace-pre-wrap">{entry.fallback}</p>
        )}

        {queuedItems.length > 0 && onInlineAction && (
          <div data-a2ui-queued className={cn(TILE_SHAPE, "bg-accent/8 space-y-2")}>
            <div className="flex items-center justify-between gap-2">
              <span className="font-medium text-accent">선택 누적 ({queuedItems.length})</span>
              <Button
                type="button"
                size="24"
                variant="primary"
                onClick={() => {
                  const text = queuedItems.join("\n");
                  setQueuedItems([]);
                  onInlineAction({ mode: "send", text });
                }}
              >
                선택 내용 보내기
              </Button>
            </div>
            <div className="flex flex-wrap gap-1 touch:gap-[12px]">
              {queuedItems.map((item) => (
                <span key={item} className="inline-flex touch:h-32px items-center rounded bg-panel pl-2 text-12 text-text">
                  <span className="truncate max-w-[200px]" title={item}>{item}</span>
                  <IconButton size="24" danger aria-label={`${item} 빼기`} title="빼기" onClick={() => toggleQueued(item)}>
                    <X size={11} />
                  </IconButton>
                </span>
              ))}
            </div>
          </div>
        )}

        {doc?.actions && doc.actions.length > 0 && onInlineAction && (
          <div className="pt-2 border-t border-border/60">
            <ActionBarView
              actions={doc.actions}
              state={cardState}
              queued={queuedItems}
              onQueue={toggleQueued}
              onDispatch={dispatchAction}
            />
          </div>
        )}
      </div>
    </div>
  );
});

function SortableTableView({ columns, rows }: { columns: string[]; rows: string[][] }) {
  const [sortCol, setSortCol] = useState<number | null>(null);
  const [sortDir, setSortDir] = useState<"asc" | "desc">("asc");
  const [query, setQuery] = useState("");

  const filtered = useMemo(() => {
    const q = query.trim().toLowerCase();
    const list = q ? rows.filter((row) => row.some((cell) => cell.toLowerCase().includes(q))) : rows;
    if (sortCol === null) return list;
    const col = sortCol;
    const dir = sortDir === "asc" ? 1 : -1;
    return [...list].sort((a, b) => {
      const av = (a[col] ?? "").trim();
      const bv = (b[col] ?? "").trim();
      const an = Number(av.replace(/[,%$₩€]/g, ""));
      const bn = Number(bv.replace(/[,%$₩€]/g, ""));
      if (av !== "" && bv !== "" && Number.isFinite(an) && Number.isFinite(bn)) {
        return (an - bn) * dir;
      }
      return av.localeCompare(bv, undefined, { numeric: true, sensitivity: "base" }) * dir;
    });
  }, [rows, query, sortCol, sortDir]);

  function toggleSort(ci: number) {
    if (sortCol !== ci) {
      setSortCol(ci);
      setSortDir("asc");
    } else if (sortDir === "asc") {
      setSortDir("desc");
    } else {
      setSortCol(null);
    }
  }

  return (
    <div data-a2ui-table className="space-y-2">
      {rows.length >= 6 && (
        <div className="relative">
          <Search size={13} className="pointer-events-none absolute left-2.5 top-1/2 -translate-y-1/2 text-faint" />
          <input
            type="search"
            value={query}
            onChange={(e) => setQuery(e.target.value)}
            placeholder="표 내용 필터…"
            aria-label="표 내용 필터"
            className="h-32px w-full @[420px]:w-64 rounded-md border border-border bg-bg pl-8 pr-2.5 text-13 text-text placeholder:text-faint outline-none focus:border-accent"
          />
        </div>
      )}
      <div className="overflow-x-auto">
        <table className="w-full border-collapse text-13">
          <thead>
            <tr>
              {columns.map((col, ci) => (
                <th key={col} className="border border-border bg-panel2 p-0 text-left font-semibold text-text">
                  <button
                    type="button"
                    onClick={() => toggleSort(ci)}
                    className="w-full touch:min-h-[44px] flex items-center justify-between gap-1.5 px-2.5 py-1.5 text-left cursor-pointer hover:bg-panel3/70"
                  >
                    <span className="truncate">{col}</span>
                    {sortCol === ci ? (
                      sortDir === "asc" ? <ArrowUp size={12} className="text-accent shrink-0" /> : <ArrowDown size={12} className="text-accent shrink-0" />
                    ) : (
                      <ArrowUpDown size={11} className="text-faint shrink-0 opacity-60" />
                    )}
                  </button>
                </th>
              ))}
            </tr>
          </thead>
          <tbody>
            {filtered.length === 0 ? (
              <tr>
                <td colSpan={columns.length} className="border border-border px-2.5 py-3 text-center text-faint">
                  일치하는 행이 없습니다.
                </td>
              </tr>
            ) : (
              filtered.map((row, ri) => (
                <tr key={ri} className="even:bg-panel2/30">
                  {row.map((cell, ci) => (
                    <td key={ci} className="border border-border px-2.5 py-1.5 text-text align-top">
                      {cell}
                    </td>
                  ))}
                </tr>
              ))
            )}
          </tbody>
        </table>
      </div>
    </div>
  );
}

function SurfaceMarkdown({ text, workspaceId }: { text: string; workspaceId: string }) {
  const jumpToFile = useUI((s) => s.jumpToFile);
  const runInTerminal = useUI((s) => s.runInTerminal);
  const [shikiRev, setShikiRev] = useState(0);
  const fencedLangs = useMemo(() => (text.includes("```") || text.includes("~~~") ? extractFencedLangs(text) : null), [text]);

  useEffect(() => {
    if (!fencedLangs || fencedLangs.size === 0) return;
    return subscribeShikiReady(() => setShikiRev((r) => r + 1), fencedLangs);
  }, [fencedLangs]);

  const html = useMemo(
    () => renderMarkdownHtml(text),
    // eslint-disable-next-line react-hooks/exhaustive-deps
    [text, shikiRev],
  );

  const onClick = useCallback(
    (e: React.MouseEvent<HTMLDivElement>) => {
      const target = e.target as HTMLElement | null;
      if (!target) return;
      const fileBtn = target.closest<HTMLButtonElement>("[data-file-path]");
      if (fileBtn) {
        const path = fileBtn.dataset.filePath;
        const line = fileBtn.dataset.fileLine ? Number(fileBtn.dataset.fileLine) : undefined;
        if (path && workspaceId) {
          jumpToFile(workspaceId, path, { line: Number.isFinite(line) ? line : undefined });
        }
        return;
      }
      const runBtn = target.closest<HTMLButtonElement>("[data-run-code]");
      if (runBtn) {
        const block = runBtn.closest(".ez-code-block");
        const code = (block?.querySelector("pre")?.textContent ?? "").trim();
        if (code && workspaceId) {
          runInTerminal(workspaceId, code);
          toast("터미널에 명령을 전달했습니다", "info");
        }
        return;
      }
      const copyBtn = target.closest<HTMLButtonElement>("[data-copy-code]");
      if (copyBtn) {
        const block = copyBtn.closest(".ez-code-block");
        const code = block?.querySelector("pre")?.textContent ?? "";
        if (!code) return;
        void writeClipboard(code, "코드 복사").then((ok) => {
          if (!ok) return;
          copyBtn.textContent = "복사됨";
          window.setTimeout(() => {
            copyBtn.textContent = "복사";
          }, 1400);
        });
      }
    },
    [workspaceId, jumpToFile, runInTerminal],
  );

  return <div className="prose-ez text-13" onClick={onClick} dangerouslySetInnerHTML={{ __html: html }} />;
}

function CodeSnippetBlock({
  block,
  workspaceId,
  onJump,
}: {
  block: SurfaceBlock;
  workspaceId: string;
  onJump: (wsId: string, path: string, opts?: { line?: number; diff?: boolean }) => void;
}) {
  const [copied, setCopied] = useState(false);
  const isDiff = block.kind === "diff";
  const hasCode = Boolean(block.code);

  if (!hasCode && block.path) {
    return (
      <button
        type="button"
        onClick={() => onJump(workspaceId, block.path!, { line: block.line, diff: isDiff })}
        className="inline-flex min-h-24px touch:min-h-[44px] max-w-full items-center gap-1.5 text-left text-12 font-mono text-accent hover:underline cursor-pointer"
      >
        {isDiff ? <FileDiff size={13} className="shrink-0" /> : <FileCode2 size={13} className="shrink-0" />}
        <span className="min-w-0 [overflow-wrap:anywhere]">
          {block.label}: {block.path}
          {block.line ? `:${block.line}` : ""}
        </span>
      </button>
    );
  }

  async function copyCode() {
    if (!block.code) return;
    const ok = await writeClipboard(block.code, "코드 복사");
    if (!ok) return;
    setCopied(true);
    window.setTimeout(() => setCopied(false), 1400);
  }

  return (
    <div data-a2ui-block={block.kind} className={cn(OPEN_PART, "space-y-1.5")}>
      <div className="flex items-baseline gap-2">
        <span className={TILE_TITLE}>{block.label}</span>
        {block.path && (
          <button
            type="button"
            onClick={() => onJump(workspaceId, block.path!, { line: block.line, diff: isDiff })}
            className="min-h-24px touch:min-h-[44px] min-w-0 text-left text-12 font-mono text-accent hover:underline [overflow-wrap:anywhere] cursor-pointer"
          >
            {block.path}
            {block.line ? `:${block.line}` : ""}
          </button>
        )}
        {/* A block of code brings a button of its own. */}
        {isDiff && (
          <button
            type="button"
            onClick={() => void copyCode()}
            className="touch-hit ml-auto inline-flex h-24px shrink-0 items-center gap-1 self-center rounded px-1.5 text-12 text-dim hover:bg-panel2 hover:text-text cursor-pointer"
          >
            {copied ? <Check size={12} className="text-success" /> : <Copy size={12} />}
            <span>{copied ? "복사됨" : "복사"}</span>
          </button>
        )}
      </div>
      {isDiff ? (
        <pre className="ez-tile rounded-md p-3 bg-code-bg text-12 font-mono overflow-x-auto max-h-72 leading-relaxed">
          {(block.code ?? "").split("\n").map((line, idx) => (
            <div
              key={idx}
              className={cn(
                line.startsWith("+") && !line.startsWith("+++") && "bg-success/15 text-success",
                line.startsWith("-") && !line.startsWith("---") && "bg-danger/15 text-danger",
                line.startsWith("@@") && "text-accent",
              )}
            >
              {line}
            </div>
          ))}
        </pre>
      ) : (
        <SurfaceMarkdown
          text={`\`\`\`${block.language || ""}\n${block.code ?? ""}\n\`\`\``}
          workspaceId={workspaceId}
        />
      )}
    </div>
  );
}

function TabsBlockView({
  block,
  workspaceId,
  onJump,
  state,
  setStateKey,
  queued,
  onQueue,
  onAction,
}: {
  block: SurfaceBlock;
  workspaceId: string;
  onJump: (wsId: string, path: string, opts?: { line?: number; diff?: boolean }) => void;
  state: A2UIState;
  setStateKey: (k: string, v: unknown) => void;
  queued: string[];
  onQueue: (text: string) => void;
  onAction?: (event: InlineCardActionEvent) => void;
}) {
  const tabs = block.tabs ?? [];
  const [active, setActive] = useState(0);
  const current = tabs[active] ?? tabs[0];
  if (!current) return null;
  return (
    <div data-a2ui-block="tabs" className="col-span-full min-w-0">
      <div className="flex flex-wrap items-center gap-1 border-b border-border" role="tablist" aria-label={block.label}>
        {tabs.map((tab, idx) => (
          <button
            key={`${tab.label}:${idx}`}
            type="button"
            role="tab"
            aria-selected={idx === active}
            onClick={() => setActive(idx)}
            className={cn(
              "h-32px touch:h-[44px] px-2.5 text-13 font-medium border-b-2 -mb-px cursor-pointer transition-colors",
              idx === active ? "border-accent text-text" : "border-transparent text-dim hover:text-text",
            )}
          >
            {tab.label}
          </button>
        ))}
      </div>
      <div className="pt-2.5 space-y-2.5">
        {current.blocks.map((child, ci) => (
          <BlockView
            key={`${child.kind}:${child.label}:${ci}`}
            block={child}
            workspaceId={workspaceId}
            onJump={onJump}
            state={state}
            setStateKey={setStateKey}
            queued={queued}
            onQueue={onQueue}
            onAction={onAction}
          />
        ))}
      </div>
    </div>
  );
}

function DetailsBlockView({
  block,
  workspaceId,
  onJump,
  state,
  setStateKey,
  queued,
  onQueue,
  onAction,
}: {
  block: SurfaceBlock;
  workspaceId: string;
  onJump: (wsId: string, path: string, opts?: { line?: number; diff?: boolean }) => void;
  state: A2UIState;
  setStateKey: (k: string, v: unknown) => void;
  queued: string[];
  onQueue: (text: string) => void;
  onAction?: (event: InlineCardActionEvent) => void;
}) {
  const [open, setOpen] = useState(Boolean(block.open));
  return (
    <div data-a2ui-block="details" className="col-span-full min-w-0">
      <button
        type="button"
        aria-expanded={open}
        onClick={() => setOpen((o) => !o)}
        className="group/details flex min-h-24px touch:min-h-[44px] w-full items-center gap-1.5 text-left text-13 font-medium text-text cursor-pointer"
      >
        {open ? <ChevronDown size={13} className="text-faint group-hover/details:text-text shrink-0" /> : <ChevronRight size={13} className="text-faint group-hover/details:text-text shrink-0" />}
        <span className="min-w-0 [overflow-wrap:anywhere]">{block.label}</span>
      </button>
      {open && (
        <div className="pl-[19px] pt-1.5 space-y-2.5">
          {(block.blocks ?? []).map((child, ci) => (
            <BlockView
              key={`${child.kind}:${child.label}:${ci}`}
              block={child}
              workspaceId={workspaceId}
              onJump={onJump}
              state={state}
              setStateKey={setStateKey}
              queued={queued}
              onQueue={onQueue}
              onAction={onAction}
            />
          ))}
        </div>
      )}
    </div>
  );
}

function resolveBlockText(block: SurfaceBlock, state: A2UIState): string {
  if (block.expr) {
    const val = evaluateA2UIExpr(block.expr, state);
    if (val !== undefined) return formatA2UIValue(val);
  }
  return block.text ? interpolateA2UIText(block.text, state) : "";
}

function BlockView({
  block,
  workspaceId,
  onJump,
  state,
  setStateKey,
  queued,
  onQueue,
  onAction,
}: {
  block: SurfaceBlock;
  workspaceId: string;
  onJump: (wsId: string, path: string, opts?: { line?: number; diff?: boolean }) => void;
  state: A2UIState;
  setStateKey: (k: string, v: unknown) => void;
  queued: string[];
  onQueue: (text: string) => void;
  onAction?: (event: InlineCardActionEvent) => void;
}) {
  const tone = toneStyles(block.tone);
  const resolvedText = resolveBlockText(block, state);

  if (block.kind === "heading") {
    return (
      <div data-a2ui-block="heading" className="col-span-full pt-1">
        <div className="text-14 font-semibold text-text [overflow-wrap:anywhere]">{block.label}</div>
        {resolvedText && <div className="text-13 text-dim">{resolvedText}</div>}
      </div>
    );
  }
  if (block.kind === "markdown") {
    return (
      <div data-a2ui-block="markdown" className="min-w-0 space-y-1">
        {block.label && <div className={TILE_TITLE}>{block.label}</div>}
        {resolvedText && <SurfaceMarkdown text={resolvedText} workspaceId={workspaceId} />}
      </div>
    );
  }
  if (block.kind === "card") {
    const ToneIcon =
      block.tone === "good" ? CheckCircle2 : block.tone === "warn" ? AlertTriangle : block.tone === "bad" ? AlertCircle : Info;
    return (
      <div data-a2ui-block="card" className={cn(TILE_SHAPE, tone.bg, "space-y-1")}>
        <div className={cn("flex items-center gap-1.5 text-13 font-semibold", tone.text)}>
          <ToneIcon size={13} className="shrink-0" />
          <span className="min-w-0 [overflow-wrap:anywhere]">{block.label}</span>
        </div>
        {resolvedText && <SurfaceMarkdown text={resolvedText} workspaceId={workspaceId} />}
      </div>
    );
  }
  if (block.kind === "metric") {
    return (
      <div data-a2ui-block="metric" className={cn(TILE_SHAPE, tone.bg)}>
        <div className="text-12 text-dim">{block.label}</div>
        <div className={cn("text-20 font-semibold tabular-nums [overflow-wrap:anywhere]", tone.text)}>{resolvedText}</div>
      </div>
    );
  }
  if (block.kind === "badge" || block.kind === "status") {
    return (
      <div data-a2ui-block={block.kind} className={cn(TILE_SHAPE, tone.bg, "flex flex-wrap items-baseline gap-x-2")}>
        <span className="text-12 text-dim">{block.label}</span>
        <span className={cn("text-13 font-medium", tone.text)}>{resolvedText}</span>
      </div>
    );
  }
  if (block.kind === "finding") {
    const sev = severityMeta(block.severity);
    return (
      <div data-a2ui-block="finding" className={cn(TILE_SHAPE, tone.bg, "space-y-1.5")}>
        <div className="flex flex-wrap items-baseline gap-x-2 gap-y-0.5">
          <span className={cn("rounded px-1.5 text-12 font-semibold", sev.cls)}>{sev.label}</span>
          <span className={cn("min-w-0", TILE_TITLE)}>{block.label}</span>
        </div>
        {block.path && (
          <button
            type="button"
            onClick={() => onJump(workspaceId, block.path!, { line: block.line })}
            className="touch-hit block text-left font-mono text-12 text-accent hover:underline [overflow-wrap:anywhere] cursor-pointer"
          >
            {block.path}
            {block.line ? `:${block.line}` : ""}
          </button>
        )}
        {block.text && <p className="text-dim whitespace-pre-wrap leading-relaxed">{block.text}</p>}
        {block.fix && (
          <p className="text-text whitespace-pre-wrap leading-relaxed">
            <span className="mr-1.5 font-medium text-success">수정 제안</span>
            {block.fix}
          </p>
        )}
      </div>
    );
  }
  if (block.kind === "workflow") {
    const steps = block.steps ?? [];
    if (steps.length > 0) {
      return (
        <div data-a2ui-block="workflow" className={cn(TILE, "space-y-2")}>
          <div className={TILE_TITLE}>{block.label}</div>
          <ol className="space-y-1.5">
            {steps.map((step, idx) => (
              <li key={`${step.title}:${idx}`} className="flex items-start gap-2">
                {/* One width, whatever the mark is: the titles stand in a line. */}
                <span className="mt-[3px] flex size-[14px] shrink-0 items-center justify-center">
                  {step.status === "done" ? (
                    <CheckCircle2 role="img" aria-label="완료" size={14} className="text-success" />
                  ) : step.status === "blocked" ? (
                    <XCircle role="img" aria-label="막힘" size={14} className="text-danger" />
                  ) : step.status === "current" || step.status === "running" ? (
                    <span role="img" aria-label="진행 중" className="size-[10px] rounded-full bg-accent animate-pulse" />
                  ) : (
                    <Circle size={14} className="text-faint" />
                  )}
                </span>
                <div className="min-w-0 flex-1">
                  <div className={cn("font-medium", step.status === "done" ? "text-dim" : "text-text")}>{step.title}</div>
                  {step.detail && <div className="text-dim whitespace-pre-wrap">{step.detail}</div>}
                </div>
              </li>
            ))}
          </ol>
        </div>
      );
    }
    return (
      <div data-a2ui-block="workflow" className={cn(TILE, "space-y-1")}>
        <div className={TILE_TITLE}>{block.label}</div>
        {block.text && <SurfaceMarkdown text={block.text} workspaceId={workspaceId} />}
      </div>
    );
  }
  if (block.kind === "tool") {
    return (
      <div data-a2ui-block="tool" className="flex items-start gap-2 text-12">
        <Wrench size={13} className="text-faint shrink-0 mt-[3px]" />
        <div className="min-w-0 flex-1 space-y-0.5">
          <div className="font-mono font-medium text-text">{block.label}</div>
          {block.text && <div className="text-dim whitespace-pre-wrap font-mono">{block.text}</div>}
        </div>
      </div>
    );
  }
  if (block.kind === "mermaid" && block.text) {
    return (
      <Suspense fallback={<div className="text-12 text-faint">다이어그램 불러오는 중…</div>}>
        <LazyMermaidDiagram source={block.text} title={block.label} part />
      </Suspense>
    );
  }
  if (block.kind === "progress" && (block.value !== undefined || block.expr)) {
    const computed = block.expr ? Number(evaluateA2UIExpr(block.expr, state)) : block.value ?? 0;
    const pct = Math.min(100, Math.max(0, Number.isFinite(computed) ? computed : 0));
    return (
      <div data-a2ui-block="progress" className={cn(TILE, "space-y-2")}>
        <div className="flex items-baseline justify-between gap-2">
          <span className={TILE_TITLE}>{block.label}</span>
          <span className={cn("tabular-nums", tone.text)}>{pct.toFixed(0)}%</span>
        </div>
        <div className="h-1.5 rounded-full bg-panel3 overflow-hidden">
          <div className={cn("h-full rounded-full", tone.bar)} style={{ width: `${pct}%` }} />
        </div>
      </div>
    );
  }
  if (block.kind === "checklist" && block.items) {
    const doneCount = block.items.filter((i) => i.done).length;
    return (
      <div data-a2ui-block="checklist" className={cn(TILE, "space-y-1.5")}>
        <div className="flex items-baseline justify-between gap-2">
          <span className={TILE_TITLE}>{block.label}</span>
          <span className="text-12 text-dim tabular-nums">
            {doneCount}/{block.items.length}
          </span>
        </div>
        {block.items.map((it, idx) => (
          <div key={idx} className="flex items-start gap-2">
            {it.done ? (
              <CheckSquare role="img" aria-label="완료" size={14} className="text-success shrink-0 mt-[3px]" />
            ) : (
              <Square role="img" aria-label="남음" size={14} className="text-faint shrink-0 mt-[3px]" />
            )}
            <span className={it.done ? "text-dim line-through" : "text-text"}>{it.label}</span>
          </div>
        ))}
      </div>
    );
  }
  if (block.kind === "file" || block.kind === "diff" || block.kind === "code") {
    return <CodeSnippetBlock block={block} workspaceId={workspaceId} onJump={onJump} />;
  }
  if (block.kind === "bar" && block.points) {
    return <BarChartBlock label={block.label} points={block.points} />;
  }
  if (block.kind === "line" && block.points) {
    return <LineChartBlock label={block.label} points={block.points} />;
  }
  if (block.kind === "pie" && block.points) {
    return <PieChartBlock label={block.label} points={block.points} />;
  }
  if (block.kind === "comparison" && block.points) {
    return <ComparisonBlock label={block.label} points={block.points} />;
  }
  if (block.kind === "series" && block.labels && block.series && block.series.length > 0) {
    return <SeriesChartBlock label={block.label} labels={block.labels} series={block.series} unit={block.unit} />;
  }
  if (block.kind === "slider" && block.bind) {
    return <SliderBlockView block={block} state={state} setStateKey={setStateKey} />;
  }
  if (block.kind === "choice" && block.bind && block.options) {
    return <ChoiceBlockView block={block} state={state} setStateKey={setStateKey} />;
  }
  if (block.kind === "toggle" && block.bind) {
    return <ToggleBlockView block={block} state={state} setStateKey={setStateKey} />;
  }
  if (block.kind === "editable_table" && block.bind && block.keys) {
    return <EditableTableBlockView block={block} state={state} setStateKey={setStateKey} />;
  }
  if (block.kind === "plan" && block.planSteps) {
    return <PlanBlockView block={block} workspaceId={workspaceId} onJump={onJump} onAction={onAction} />;
  }
  if (block.kind === "decision" && block.criteria && block.decisionOptions) {
    return <DecisionBlockView block={block} onAction={onAction} />;
  }
  if (block.kind === "actions" && block.actions && onAction) {
    return (
      <ActionBarView
        label={block.label}
        actions={block.actions}
        state={state}
        queued={queued}
        onQueue={onQueue}
        onDispatch={onAction}
      />
    );
  }
  if (block.kind === "tabs" && block.tabs && block.tabs.length > 0) {
    return (
      <TabsBlockView
        block={block}
        workspaceId={workspaceId}
        onJump={onJump}
        state={state}
        setStateKey={setStateKey}
        queued={queued}
        onQueue={onQueue}
        onAction={onAction}
      />
    );
  }
  if (block.kind === "details" && block.blocks && block.blocks.length > 0) {
    return (
      <DetailsBlockView
        block={block}
        workspaceId={workspaceId}
        onJump={onJump}
        state={state}
        setStateKey={setStateKey}
        queued={queued}
        onQueue={onQueue}
        onAction={onAction}
      />
    );
  }
  if (block.kind === "grid" && block.blocks && block.blocks.length > 0) {
    return (
      <div data-a2ui-block="grid" className="col-span-full space-y-1.5">
        {block.label && <div className={TILE_TITLE}>{block.label}</div>}
        <div className={GRID[block.columns === 1 || block.columns === 3 || block.columns === 4 ? block.columns : 2]}>
          {block.blocks.map((child, ci) => (
            <BlockView
              key={`${child.kind}:${child.label}:${ci}`}
              block={child}
              workspaceId={workspaceId}
              onJump={onJump}
              state={state}
              setStateKey={setStateKey}
              queued={queued}
              onQueue={onQueue}
              onAction={onAction}
            />
          ))}
        </div>
      </div>
    );
  }
  return (
    <div className="min-w-0 text-dim whitespace-pre-wrap [overflow-wrap:anywhere]">
      {block.label && <div className={TILE_TITLE}>{block.label}</div>}
      {resolvedText}
    </div>
  );
}
