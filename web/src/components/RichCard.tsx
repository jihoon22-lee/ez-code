import { lazy, Suspense, useCallback, useEffect, useMemo, useState } from "react";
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
  LayoutGrid,
  Search,
  Send,
  Square,
  Table2,
  Wrench,
  XCircle,
} from "lucide-react";
import { ApiError } from "../lib/api";
import { writeClipboard } from "../lib/conversation-actions";
import { extractFencedLangs, renderMarkdownHtml, subscribeShikiReady } from "../lib/markdown";
import { scopeLabel } from "../lib/scoped-surfaces";
import { formDraftKey, formDrafts, formValuesFor, type SurfaceField } from "../lib/surface-form";
import type { GeneratedSurfaceEntry, SurfaceBlock, SurfaceSeverity, SurfaceTone } from "../lib/types";
import { cn } from "../lib/utils";
import { sendSurfaceAnswer } from "../store/scoped-surfaces";
import { toast } from "../store/toast-store";
import { useUI } from "../store/ui-store";
import { Badge, Button, Input, Select } from "../ui/primitives";
import { BarChartBlock, ComparisonBlock, LineChartBlock, PieChartBlock, SeriesChartBlock } from "./A2UICharts";

const LazyMermaidDiagram = lazy(() => import("./MermaidDiagram"));

const NOTHING_ENTERED: Readonly<Record<string, string>> = {};
const NO_FIELDS: readonly SurfaceField[] = [];

function toneStyles(tone?: SurfaceTone) {
  switch (tone) {
    case "good":
      return { border: "border-success/40", bg: "bg-success/8", text: "text-success", bar: "bg-success" };
    case "warn":
      return { border: "border-warning/40", bg: "bg-warning/8", text: "text-warning", bar: "bg-warning" };
    case "bad":
      return { border: "border-danger/40", bg: "bg-danger/8", text: "text-danger", bar: "bg-danger" };
    case "info":
      return { border: "border-accent/40", bg: "bg-accent/8", text: "text-accent", bar: "bg-accent" };
    default:
      return { border: "border-border", bg: "bg-panel2/50", text: "text-text", bar: "bg-accent" };
  }
}

function severityMeta(sev?: SurfaceSeverity): { label: string; cls: string } {
  switch (sev) {
    case "critical":
      return { label: "CRITICAL", cls: "bg-danger/20 text-danger border-danger/40" };
    case "high":
      return { label: "HIGH", cls: "bg-danger/15 text-danger border-danger/35" };
    case "medium":
      return { label: "MEDIUM", cls: "bg-warning/15 text-warning border-warning/35" };
    case "low":
      return { label: "LOW", cls: "bg-accent/15 text-accent border-accent/35" };
    case "info":
      return { label: "INFO", cls: "bg-panel3 text-dim border-border" };
    default:
      return { label: "FINDING", cls: "bg-warning/15 text-warning border-warning/35" };
  }
}

export function RichCard({
  entry,
  workspaceId,
  onSubmitted,
  answerRoute = "session",
  inline = false,
}: {
  entry: GeneratedSurfaceEntry;
  workspaceId: string;
  onSubmitted?: () => void;
  /** "panel": a form shown in the tools tab answers through the surface's own route. */
  answerRoute?: "session" | "panel";
  /** True when rendered directly from an inline ```a2ui markdown fence in a chat reply. */
  inline?: boolean;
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

  const panelGridClass =
    doc?.kind === "panel"
      ? doc.layout === "grid"
        ? "grid gap-2.5 grid-cols-1 sm:grid-cols-2 lg:grid-cols-3"
        : doc.layout === "row"
          ? "grid gap-2.5 grid-cols-1 sm:grid-cols-2"
          : "grid gap-2.5 grid-cols-1"
      : "";

  return (
    <div
      data-rich-card={inline ? "inline" : "surface"}
      data-rich-kind={doc?.kind ?? entry.kind}
      className="my-2 rounded-lg bg-panel border border-border2 overflow-hidden"
    >
      <div className="flex items-center justify-between gap-2 px-3 py-2 bg-panel2/70 border-b border-border">
        <div className="flex items-center gap-1.5 min-w-0">
          {doc?.kind === "panel" ? (
            <LayoutGrid size={13} className="text-accent shrink-0" />
          ) : (
            <Table2 size={13} className="text-accent shrink-0" />
          )}
          <span className="text-[12.5px] font-semibold text-text truncate">{entry.title}</span>
        </div>
        <div className="flex items-center gap-1 shrink-0">
          {entry.scope && answerRoute === "session" && (
            // A form in a panel, waiting in this timeline: say where else it shows.
            <span data-surface-scope={entry.scope} title={`${scopeLabel(entry.scope)} 화면 · ${entry.slot ?? ""}`} className="min-w-0">
              <Badge className="text-[12px] max-w-[14rem] truncate">
                {scopeLabel(entry.scope)} · {entry.slot}
              </Badge>
            </span>
          )}
          <Badge className="text-[12px]">
            {inline
              ? "A2UI"
              : entry.state === "pending"
                ? "응답 대기"
                : entry.state === "retired"
                  ? "완료됨"
                  : entry.kind}
          </Badge>
        </div>
      </div>

      <div className="p-3 space-y-3 text-[12.5px]">
        {!doc ? (
          <p className="text-dim whitespace-pre-wrap">{entry.fallback}</p>
        ) : doc.kind === "table" && doc.columns && doc.rows ? (
          <SortableTableView columns={doc.columns} rows={doc.rows} />
        ) : doc.kind === "review" && doc.sections ? (
          <div className="space-y-2.5">
            {doc.sections.map((sec, i) => (
              <div key={i} className="rounded-md bg-panel2/50 border border-border p-2.5">
                <div className="font-semibold text-text mb-1">{sec.title}</div>
                <SurfaceMarkdown text={sec.text} workspaceId={workspaceId} />
              </div>
            ))}
          </div>
        ) : doc.kind === "form" && doc.fields && entry.state === "pending" && !inline ? (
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
          <div className={panelGridClass}>
            {doc.blocks.map((block, i) => (
              <BlockView key={`${block.kind}:${block.label}:${i}`} block={block} workspaceId={workspaceId} onJump={jumpToFile} />
            ))}
          </div>
        ) : (
          <p className="text-dim whitespace-pre-wrap">{entry.fallback}</p>
        )}
      </div>
    </div>
  );
}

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
            className="w-full sm:w-64 rounded-md border border-border bg-panel2/60 pl-8 pr-2.5 py-1 text-[12px] text-text placeholder:text-faint outline-none focus:border-accent"
          />
        </div>
      )}
      <div className="overflow-x-auto">
        <table className="w-full border-collapse text-[12px]">
          <thead>
            <tr>
              {columns.map((col, ci) => (
                <th key={col} className="border border-border bg-panel2 p-0 text-left font-semibold text-text">
                  <button
                    type="button"
                    onClick={() => toggleSort(ci)}
                    className="w-full flex items-center justify-between gap-1.5 px-2.5 py-1.5 text-left cursor-pointer hover:bg-panel3/70"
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
  const fencedLangs = useMemo(() => (text.includes("```") ? extractFencedLangs(text) : null), [text]);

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

  return <div className="prose-ez text-[12.5px]" onClick={onClick} dangerouslySetInnerHTML={{ __html: html }} />;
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
        className="inline-flex items-center gap-1.5 px-2.5 py-1.5 rounded-md bg-panel2 border border-border hover:border-accent text-[12px] font-mono text-accent cursor-pointer text-left max-w-full"
      >
        {isDiff ? <FileDiff size={13} className="shrink-0" /> : <FileCode2 size={13} className="shrink-0" />}
        <span className="truncate">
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
    <div data-a2ui-block={block.kind} className="rounded-md border border-border bg-panel2/30 overflow-hidden">
      <div className="flex items-center justify-between gap-2 px-2.5 py-1.5 bg-panel2/70 border-b border-border text-[12px]">
        <div className="flex items-center gap-1.5 min-w-0">
          {isDiff ? <FileDiff size={13} className="text-warning shrink-0" /> : <FileCode2 size={13} className="text-accent shrink-0" />}
          <span className="font-medium text-text truncate">{block.label}</span>
          {block.path && (
            <button
              type="button"
              onClick={() => onJump(workspaceId, block.path!, { line: block.line, diff: isDiff })}
              className="font-mono text-accent hover:underline truncate cursor-pointer"
            >
              {block.path}
              {block.line ? `:${block.line}` : ""}
            </button>
          )}
        </div>
        <button
          type="button"
          onClick={() => void copyCode()}
          className="inline-flex items-center gap-1 px-1.5 py-0.5 rounded text-[12px] text-dim hover:text-text hover:bg-panel3 cursor-pointer shrink-0"
        >
          {copied ? <Check size={12} className="text-success" /> : <Copy size={12} />}
          <span>{copied ? "복사됨" : "복사"}</span>
        </button>
      </div>
      {isDiff ? (
        <pre className="p-2.5 bg-code-bg text-[12px] font-mono overflow-x-auto max-h-72 leading-relaxed">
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
        <div className="p-2">
          <SurfaceMarkdown
            text={`\`\`\`${block.language || ""}\n${block.code ?? ""}\n\`\`\``}
            workspaceId={workspaceId}
          />
        </div>
      )}
    </div>
  );
}

function TabsBlockView({
  block,
  workspaceId,
  onJump,
}: {
  block: SurfaceBlock;
  workspaceId: string;
  onJump: (wsId: string, path: string, opts?: { line?: number; diff?: boolean }) => void;
}) {
  const tabs = block.tabs ?? [];
  const [active, setActive] = useState(0);
  const current = tabs[active] ?? tabs[0];
  if (!current) return null;
  return (
    <div data-a2ui-block="tabs" className="rounded-md border border-border bg-panel2/30 overflow-hidden">
      <div className="flex flex-wrap items-center gap-1 px-2 pt-2 border-b border-border bg-panel2/60" role="tablist" aria-label={block.label}>
        {tabs.map((tab, idx) => (
          <button
            key={`${tab.label}:${idx}`}
            type="button"
            role="tab"
            aria-selected={idx === active}
            onClick={() => setActive(idx)}
            className={cn(
              "px-2.5 py-1.5 text-[12px] font-medium rounded-t-md border-b-2 -mb-px cursor-pointer transition-colors",
              idx === active
                ? "border-accent text-text bg-panel"
                : "border-transparent text-dim hover:text-text hover:bg-panel2",
            )}
          >
            {tab.label}
          </button>
        ))}
      </div>
      <div className="p-2.5 space-y-2.5">
        {current.blocks.map((child, ci) => (
          <BlockView key={`${child.kind}:${child.label}:${ci}`} block={child} workspaceId={workspaceId} onJump={onJump} />
        ))}
      </div>
    </div>
  );
}

function DetailsBlockView({
  block,
  workspaceId,
  onJump,
}: {
  block: SurfaceBlock;
  workspaceId: string;
  onJump: (wsId: string, path: string, opts?: { line?: number; diff?: boolean }) => void;
}) {
  const [open, setOpen] = useState(Boolean(block.open));
  return (
    <div data-a2ui-block="details" className="rounded-md border border-border bg-panel2/30 overflow-hidden">
      <button
        type="button"
        aria-expanded={open}
        onClick={() => setOpen((o) => !o)}
        className="w-full flex items-center gap-2 px-2.5 py-2 text-left text-[12px] font-medium text-text hover:bg-panel2/60 cursor-pointer"
      >
        {open ? <ChevronDown size={13} className="text-faint shrink-0" /> : <ChevronRight size={13} className="text-faint shrink-0" />}
        <span className="truncate">{block.label}</span>
      </button>
      {open && (
        <div className="px-2.5 pb-2.5 pt-1.5 border-t border-border/60 space-y-2">
          {(block.blocks ?? []).map((child, ci) => (
            <BlockView key={`${child.kind}:${child.label}:${ci}`} block={child} workspaceId={workspaceId} onJump={onJump} />
          ))}
        </div>
      )}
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
  onJump: (wsId: string, path: string, opts?: { line?: number; diff?: boolean }) => void;
}) {
  const tone = toneStyles(block.tone);

  if (block.kind === "heading") {
    return (
      <div data-a2ui-block="heading" className="pt-1">
        <div className="text-[13px] font-semibold text-text">{block.label}</div>
        {block.text && <div className="text-[12px] text-dim mt-0.5">{block.text}</div>}
      </div>
    );
  }
  if (block.kind === "markdown") {
    return (
      <div data-a2ui-block="markdown" className="rounded-md bg-panel2/35 border border-border p-2.5 space-y-1">
        {block.label && <div className="text-[12px] font-semibold text-text">{block.label}</div>}
        {block.text && <SurfaceMarkdown text={block.text} workspaceId={workspaceId} />}
      </div>
    );
  }
  if (block.kind === "card") {
    const ToneIcon =
      block.tone === "good" ? CheckCircle2 : block.tone === "warn" ? AlertTriangle : block.tone === "bad" ? AlertCircle : Info;
    return (
      <div data-a2ui-block="card" className={cn("rounded-md border p-2.5 space-y-1", tone.bg, tone.border)}>
        <div className={cn("flex items-center gap-1.5 text-[12px] font-semibold", tone.text)}>
          <ToneIcon size={13} className="shrink-0" />
          <span>{block.label}</span>
        </div>
        {block.text && <SurfaceMarkdown text={block.text} workspaceId={workspaceId} />}
      </div>
    );
  }
  if (block.kind === "metric") {
    return (
      <div data-a2ui-block="metric" className={cn("rounded-md border p-2.5", tone.bg, tone.border)}>
        <div className="text-[12px] text-dim">{block.label}</div>
        <div className={cn("text-[18px] font-bold font-mono mt-0.5 tabular-nums", tone.text)}>{block.text}</div>
      </div>
    );
  }
  if (block.kind === "badge" || block.kind === "status") {
    return (
      <div data-a2ui-block={block.kind} className={cn("inline-flex items-center gap-1.5 rounded-md border px-2.5 py-1.5", tone.bg, tone.border)}>
        <span className="text-[12px] text-dim">{block.label}</span>
        <Badge className={cn("text-[12px]", tone.text)}>{block.text}</Badge>
      </div>
    );
  }
  if (block.kind === "finding") {
    const sev = severityMeta(block.severity);
    return (
      <div data-a2ui-block="finding" className={cn("rounded-md border p-2.5 space-y-1.5", tone.bg, tone.border)}>
        <div className="flex flex-wrap items-center gap-1.5">
          <span className={cn("rounded border px-1.5 py-0.5 text-[12px] font-mono font-semibold", sev.cls)}>{sev.label}</span>
          <span className="text-[12.5px] font-semibold text-text">{block.label}</span>
          {block.path && (
            <button
              type="button"
              onClick={() => onJump(workspaceId, block.path!, { line: block.line })}
              className="ml-auto font-mono text-[12px] text-accent hover:underline cursor-pointer"
            >
              {block.path}
              {block.line ? `:${block.line}` : ""}
            </button>
          )}
        </div>
        {block.text && <p className="text-[12px] text-dim whitespace-pre-wrap leading-relaxed">{block.text}</p>}
        {block.fix && (
          <div className="rounded bg-success/10 border border-success/30 px-2 py-1.5 text-[12px] text-text">
            <span className="font-semibold text-success mr-1.5">수정 제안:</span>
            <span className="whitespace-pre-wrap">{block.fix}</span>
          </div>
        )}
      </div>
    );
  }
  if (block.kind === "workflow") {
    const steps = block.steps ?? [];
    if (steps.length > 0) {
      return (
        <div data-a2ui-block="workflow" className="rounded-md bg-panel2/40 border border-border p-2.5 space-y-2">
          <div className="text-[12px] font-semibold text-text">{block.label}</div>
          <ol className="space-y-1.5">
            {steps.map((step, idx) => (
              <li key={`${step.title}:${idx}`} className="flex items-start gap-2 text-[12px]">
                <span className="mt-0.5 shrink-0">
                  {step.status === "done" ? (
                    <CheckCircle2 size={14} className="text-success" />
                  ) : step.status === "blocked" ? (
                    <XCircle size={14} className="text-danger" />
                  ) : step.status === "current" || step.status === "running" ? (
                    <span className="inline-block h-3 w-3 mt-0.5 rounded-full bg-accent animate-pulse" />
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
      <div data-a2ui-block="workflow" className="rounded-md bg-panel2/40 border border-border p-2.5 space-y-1">
        <div className="text-[12px] font-semibold text-text">{block.label}</div>
        {block.text && <SurfaceMarkdown text={block.text} workspaceId={workspaceId} />}
      </div>
    );
  }
  if (block.kind === "tool") {
    return (
      <div data-a2ui-block="tool" className="rounded-md bg-panel2/45 border border-border px-2.5 py-2 flex items-start gap-2 text-[12px]">
        <Wrench size={13} className="text-accent shrink-0 mt-0.5" />
        <div className="min-w-0 flex-1 space-y-0.5">
          <div className="font-mono font-medium text-text">{block.label}</div>
          {block.text && <div className="text-dim whitespace-pre-wrap font-mono">{block.text}</div>}
        </div>
      </div>
    );
  }
  if (block.kind === "mermaid" && block.text) {
    return (
      <Suspense fallback={<div className="rounded-md border border-border bg-panel2/40 p-3 text-[12px] text-faint">다이어그램 불러오는 중…</div>}>
        <LazyMermaidDiagram source={block.text} title={block.label} />
      </Suspense>
    );
  }
  if (block.kind === "progress" && block.value !== undefined) {
    const pct = Math.min(100, Math.max(0, block.value));
    return (
      <div data-a2ui-block="progress" className="rounded-md bg-panel2/50 border border-border p-2.5 space-y-1.5">
        <div className="flex items-center justify-between text-[12px]">
          <span className="font-medium text-text">{block.label}</span>
          <span className={cn("font-mono tabular-nums", tone.text)}>{pct.toFixed(0)}%</span>
        </div>
        <div className="h-2 rounded-full bg-panel3 overflow-hidden">
          <div className={cn("h-full rounded-full", tone.bar)} style={{ width: `${pct}%` }} />
        </div>
      </div>
    );
  }
  if (block.kind === "checklist" && block.items) {
    const doneCount = block.items.filter((i) => i.done).length;
    return (
      <div data-a2ui-block="checklist" className="rounded-md bg-panel2/40 border border-border p-2.5 space-y-1.5">
        <div className="flex items-center justify-between gap-2 text-[12px]">
          <span className="font-semibold text-text">{block.label}</span>
          <span className="font-mono text-faint tabular-nums">
            {doneCount}/{block.items.length}
          </span>
        </div>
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
  if (block.kind === "tabs" && block.tabs && block.tabs.length > 0) {
    return <TabsBlockView block={block} workspaceId={workspaceId} onJump={onJump} />;
  }
  if (block.kind === "details" && block.blocks && block.blocks.length > 0) {
    return <DetailsBlockView block={block} workspaceId={workspaceId} onJump={onJump} />;
  }
  if (block.kind === "grid" && block.blocks && block.blocks.length > 0) {
    const cols =
      block.columns === 1
        ? "grid-cols-1"
        : block.columns === 3
          ? "grid-cols-1 sm:grid-cols-2 lg:grid-cols-3"
          : block.columns === 4
            ? "grid-cols-1 sm:grid-cols-2 lg:grid-cols-4"
            : "grid-cols-1 sm:grid-cols-2";
    return (
      <div data-a2ui-block="grid" className="space-y-1.5">
        {block.label && <div className="text-[12px] font-semibold text-text">{block.label}</div>}
        <div className={cn("grid gap-2.5", cols)}>
          {block.blocks.map((child, ci) => (
            <BlockView key={`${child.kind}:${child.label}:${ci}`} block={child} workspaceId={workspaceId} onJump={onJump} />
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
