import type {
  SurfaceBlock,
  SurfaceCardAction,
  SurfaceDecisionOption,
  SurfaceDocument,
  SurfaceFormField,
  SurfacePlanStep,
  SurfaceSeverity,
  SurfaceTone,
  SurfaceWorkflowStep,
} from "./types";

export type InlineSegment =
  | { kind: "markdown"; text: string }
  | { kind: "mermaid"; source: string; incomplete?: boolean }
  | { kind: "a2ui"; raw: string; document?: SurfaceDocument; error?: string; incomplete?: boolean };

const VALID_KINDS = new Set(["panel", "table", "review", "form"]);
const VALID_TONES = new Set<SurfaceTone>(["neutral", "good", "warn", "bad", "info"]);
const VALID_SEVERITIES = new Set<SurfaceSeverity>(["critical", "high", "medium", "low", "info"]);
const VALID_WORKFLOW_STATUSES = new Set(["done", "current", "running", "blocked", "pending"]);
const VALID_BLOCK_KINDS = new Set([
  "heading",
  "text",
  "markdown",
  "card",
  "status",
  "metric",
  "badge",
  "finding",
  "tool",
  "workflow",
  "mermaid",
  "file",
  "diff",
  "code",
  "progress",
  "comparison",
  "bar",
  "line",
  "pie",
  "series",
  "checklist",
  "tabs",
  "details",
  "grid",
  "slider",
  "choice",
  "toggle",
  "editable_table",
  "plan",
  "decision",
  "actions",
]);
const BIND_ID_RE = /^[A-Za-z][A-Za-z0-9_-]{0,63}$/;
const FORBIDDEN_BIND = new Set(["constructor", "prototype", "__proto__"]);

function safeBind(v: unknown): string | undefined {
  const s = safeString(v, 64)?.trim();
  if (!s || !BIND_ID_RE.test(s) || FORBIDDEN_BIND.has(s.toLowerCase())) return undefined;
  return s;
}

function sanitizeCardActions(raw: unknown): SurfaceCardAction[] | undefined {
  if (!Array.isArray(raw) || raw.length === 0) return undefined;
  const out: SurfaceCardAction[] = [];
  const seen = new Set<string>();
  for (const item of raw.slice(0, 8)) {
    if (!isRecord(item)) continue;
    const id = safeBind(item.id);
    const label = safeString(item.label, 120)?.trim();
    if (!id || !label || seen.has(id)) continue;
    seen.add(id);
    const mode = item.mode === "send" || item.mode === "queue" || item.mode === "prefill" ? item.mode : undefined;
    const variant = item.variant === "primary" || item.variant === "secondary" || item.variant === "destructive" ? item.variant : undefined;
    const text = safeString(item.text, 2048);
    out.push({ id, label, ...(mode ? { mode } : {}), ...(variant ? { variant } : {}), ...(text ? { text } : {}) });
  }
  return out.length > 0 ? out : undefined;
}

function sanitizeStateValue(v: unknown, depth: number): unknown {
  if (depth > 3) return undefined;
  if (v === null || typeof v === "boolean") return v;
  if (typeof v === "number") return Number.isFinite(v) ? v : undefined;
  if (typeof v === "string") return safeString(v, 1024);
  if (Array.isArray(v)) {
    return v.slice(0, 50).map((item) => sanitizeStateValue(item, depth + 1)).filter((x) => x !== undefined);
  }
  if (isRecord(v)) {
    const out: Record<string, unknown> = {};
    for (const [k, val] of Object.entries(v).slice(0, 16)) {
      if (!safeBind(k)) continue;
      const clean = sanitizeStateValue(val, depth + 1);
      if (clean !== undefined) out[k] = clean;
    }
    return out;
  }
  return undefined;
}

function sanitizeState(raw: unknown): Record<string, unknown> | undefined {
  if (!isRecord(raw)) return undefined;
  const out: Record<string, unknown> = {};
  for (const [k, v] of Object.entries(raw).slice(0, 32)) {
    if (!safeBind(k)) continue;
    const clean = sanitizeStateValue(v, 0);
    if (clean !== undefined) out[k] = clean;
  }
  return Object.keys(out).length > 0 ? out : undefined;
}

function isRecord(v: unknown): v is Record<string, unknown> {
  return typeof v === "object" && v !== null && !Array.isArray(v);
}

function safeString(v: unknown, maxLen: number): string | undefined {
  if (typeof v !== "string") return undefined;
  return v.length <= maxLen ? v : v.slice(0, maxLen);
}

function safePath(v: unknown): string | undefined {
  const s = safeString(v, 1024)?.trim();
  if (!s || s.includes("..") || s.includes("\\") || s.includes(":")) return undefined;
  return s;
}

function sanitizeBlock(raw: unknown, depth: number): SurfaceBlock | null {
  if (depth > 2 || !isRecord(raw)) return null;
  const kind = safeString(raw.kind, 32);
  const label = safeString(raw.label, 240)?.trim();
  if (!kind || !VALID_BLOCK_KINDS.has(kind) || !label) return null;

  const block: SurfaceBlock = { kind: kind as SurfaceBlock["kind"], label };
  if (typeof raw.tone === "string" && VALID_TONES.has(raw.tone as SurfaceTone)) {
    block.tone = raw.tone as SurfaceTone;
  }
  if (typeof raw.line === "number" && Number.isInteger(raw.line) && raw.line > 0 && raw.line <= 1_000_000) {
    block.line = raw.line;
  }
  const expr = safeString(raw.expr, 512)?.trim();
  if (expr) block.expr = expr;

  switch (kind) {
    case "heading":
    case "text":
    case "markdown":
    case "card":
    case "status":
    case "metric":
    case "badge":
    case "tool": {
      block.text = safeString(raw.text, 8192) ?? "";
      return block;
    }
    case "mermaid": {
      const src = safeString(raw.text, 16384)?.trim();
      if (!src) return null;
      block.text = src;
      return block;
    }
    case "finding": {
      block.text = safeString(raw.text, 4096) ?? "";
      if (typeof raw.severity === "string" && VALID_SEVERITIES.has(raw.severity as SurfaceSeverity)) {
        block.severity = raw.severity as SurfaceSeverity;
      }
      const p = safePath(raw.path);
      if (p) block.path = p;
      const fix = safeString(raw.fix, 4096);
      if (fix) block.fix = fix;
      return block;
    }
    case "workflow": {
      if (Array.isArray(raw.steps) && raw.steps.length > 0) {
        const steps: SurfaceWorkflowStep[] = [];
        for (const item of raw.steps.slice(0, 24)) {
          if (!isRecord(item)) continue;
          const title = safeString(item.title, 240)?.trim();
          if (!title) continue;
          const step: SurfaceWorkflowStep = { title };
          const detail = safeString(item.detail, 1024);
          if (detail) step.detail = detail;
          if (typeof item.status === "string" && VALID_WORKFLOW_STATUSES.has(item.status)) {
            step.status = item.status as SurfaceWorkflowStep["status"];
          }
          steps.push(step);
        }
        if (steps.length > 0) {
          block.steps = steps;
          if (typeof raw.text === "string") block.text = safeString(raw.text, 4096);
          return block;
        }
      }
      block.text = safeString(raw.text, 4096) ?? "";
      return block;
    }
    case "file": {
      const p = safePath(raw.path);
      if (!p) return null;
      block.path = p;
      return block;
    }
    case "code":
    case "diff": {
      const p = safePath(raw.path);
      const code = safeString(raw.code, 16384);
      if (!p && (!code || !code.trim())) return null;
      if (p) block.path = p;
      if (code) block.code = code;
      const lang = safeString(raw.language, 48)?.trim();
      if (lang) block.language = lang;
      return block;
    }
    case "progress": {
      if (block.expr && raw.value === undefined) return block;
      if (typeof raw.value !== "number" || !Number.isFinite(raw.value)) return null;
      block.value = Math.min(100, Math.max(0, raw.value));
      return block;
    }
    case "comparison":
    case "bar":
    case "line":
    case "pie": {
      if (!Array.isArray(raw.points) || raw.points.length === 0) return null;
      const points: { label: string; value: number }[] = [];
      for (const pt of raw.points.slice(0, 24)) {
        if (!isRecord(pt)) continue;
        const pl = safeString(pt.label, 240)?.trim();
        if (!pl || typeof pt.value !== "number" || !Number.isFinite(pt.value) || pt.value < 0) continue;
        points.push({ label: pl, value: pt.value });
      }
      if (points.length === 0) return null;
      block.points = points;
      return block;
    }
    case "series": {
      if (!Array.isArray(raw.labels) || !Array.isArray(raw.series) || raw.labels.length === 0 || raw.series.length === 0) {
        return null;
      }
      const labels = raw.labels.slice(0, 24).map((l) => safeString(l, 240)?.trim()).filter((l): l is string => Boolean(l));
      if (labels.length === 0) return null;
      const series: { label: string; values: number[] }[] = [];
      for (const s of raw.series.slice(0, 4)) {
        if (!isRecord(s) || !Array.isArray(s.values)) continue;
        const sl = safeString(s.label, 240)?.trim();
        if (!sl || s.values.length !== labels.length) continue;
        const vals = s.values.map((v) => (typeof v === "number" && Number.isFinite(v) && v >= 0 ? v : null));
        if (vals.some((v) => v === null)) continue;
        series.push({ label: sl, values: vals as number[] });
      }
      if (series.length === 0) return null;
      block.labels = labels;
      block.series = series;
      const unit = safeString(raw.unit, 64)?.trim();
      if (unit) block.unit = unit;
      return block;
    }
    case "checklist": {
      if (!Array.isArray(raw.items) || raw.items.length === 0) return null;
      const items: { label: string; done: boolean }[] = [];
      for (const it of raw.items.slice(0, 24)) {
        if (!isRecord(it)) continue;
        const il = safeString(it.label, 240)?.trim();
        if (!il || typeof it.done !== "boolean") continue;
        items.push({ label: il, done: it.done });
      }
      if (items.length === 0) return null;
      block.items = items;
      return block;
    }
    case "slider": {
      const bind = safeBind(raw.bind);
      if (!bind || typeof raw.min !== "number" || typeof raw.max !== "number" || !Number.isFinite(raw.min) || !Number.isFinite(raw.max) || raw.min >= raw.max) {
        return null;
      }
      block.bind = bind;
      block.min = raw.min;
      block.max = raw.max;
      if (typeof raw.step === "number" && Number.isFinite(raw.step) && raw.step > 0) block.step = raw.step;
      const unit = safeString(raw.unit, 64)?.trim();
      if (unit) block.unit = unit;
      return block;
    }
    case "choice": {
      const bind = safeBind(raw.bind);
      if (!bind || !Array.isArray(raw.options) || raw.options.length === 0) return null;
      const options = [...new Set(raw.options.slice(0, 12).map((o) => safeString(o, 240)?.trim()).filter((o): o is string => Boolean(o)))];
      if (options.length === 0) return null;
      block.bind = bind;
      block.options = options;
      if (raw.multiselect === true) block.multiselect = true;
      return block;
    }
    case "toggle": {
      const bind = safeBind(raw.bind);
      if (!bind) return null;
      block.bind = bind;
      const text = safeString(raw.text, 240);
      if (text) block.text = text;
      return block;
    }
    case "editable_table": {
      const bind = safeBind(raw.bind);
      if (!bind || !Array.isArray(raw.keys) || raw.keys.length === 0) return null;
      const keys = [...new Set(raw.keys.slice(0, 8).map((k) => safeBind(k)).filter((k): k is string => Boolean(k)))];
      if (keys.length === 0) return null;
      block.bind = bind;
      block.keys = keys;
      return block;
    }
    case "plan": {
      if (!Array.isArray(raw.planSteps) || raw.planSteps.length === 0) return null;
      const planSteps: SurfacePlanStep[] = [];
      for (const s of raw.planSteps.slice(0, 16)) {
        if (!isRecord(s)) continue;
        const title = safeString(s.title, 240)?.trim();
        if (!title) continue;
        const step: SurfacePlanStep = { title };
        const detail = safeString(s.detail, 1024);
        if (detail) step.detail = detail;
        if (Array.isArray(s.files)) {
          const files = s.files.slice(0, 12).map((f) => safePath(f)).filter((f): f is string => Boolean(f));
          if (files.length > 0) step.files = files;
        }
        if (s.risk === "low" || s.risk === "medium" || s.risk === "high") step.risk = s.risk;
        const estimate = safeString(s.estimate, 64)?.trim();
        if (estimate) step.estimate = estimate;
        planSteps.push(step);
      }
      if (planSteps.length === 0) return null;
      block.planSteps = planSteps;
      const submitLabel = safeString(raw.submitLabel, 120)?.trim();
      if (submitLabel) block.submitLabel = submitLabel;
      return block;
    }
    case "decision": {
      if (!Array.isArray(raw.criteria) || !Array.isArray(raw.decisionOptions) || raw.criteria.length === 0 || raw.decisionOptions.length < 2) {
        return null;
      }
      const criteria = raw.criteria.slice(0, 8).map((c) => safeString(c, 240)?.trim()).filter((c): c is string => Boolean(c));
      if (criteria.length === 0) return null;
      const decisionOptions: SurfaceDecisionOption[] = [];
      for (const opt of raw.decisionOptions.slice(0, 8)) {
        if (!isRecord(opt) || !Array.isArray(opt.scores) || opt.scores.length !== criteria.length) continue;
        const name = safeString(opt.name, 240)?.trim();
        if (!name) continue;
        const scores = opt.scores.map((n) => (typeof n === "number" && Number.isFinite(n) && n >= 1 && n <= 5 ? n : null));
        if (scores.some((n) => n === null)) continue;
        const pros = Array.isArray(opt.pros) ? opt.pros.slice(0, 8).map((p) => safeString(p, 240)?.trim()).filter((p): p is string => Boolean(p)) : undefined;
        const cons = Array.isArray(opt.cons) ? opt.cons.slice(0, 8).map((c) => safeString(c, 240)?.trim()).filter((c): c is string => Boolean(c)) : undefined;
        decisionOptions.push({
          name,
          scores: scores as number[],
          ...(pros && pros.length > 0 ? { pros } : {}),
          ...(cons && cons.length > 0 ? { cons } : {}),
        });
      }
      if (decisionOptions.length < 2) return null;
      block.criteria = criteria;
      block.decisionOptions = decisionOptions;
      const submitLabel = safeString(raw.submitLabel, 120)?.trim();
      if (submitLabel) block.submitLabel = submitLabel;
      return block;
    }
    case "actions": {
      const actions = sanitizeCardActions(raw.actions);
      if (!actions) return null;
      block.actions = actions;
      return block;
    }
    case "tabs": {
      if (depth >= 2 || !Array.isArray(raw.tabs) || raw.tabs.length === 0) return null;
      const tabs: { label: string; blocks: SurfaceBlock[] }[] = [];
      for (const t of raw.tabs.slice(0, 8)) {
        if (!isRecord(t) || !Array.isArray(t.blocks)) continue;
        const tl = safeString(t.label, 120)?.trim();
        if (!tl) continue;
        const children = t.blocks.slice(0, 12).map((b) => sanitizeBlock(b, depth + 1)).filter((b): b is SurfaceBlock => Boolean(b));
        if (children.length > 0) tabs.push({ label: tl, blocks: children });
      }
      if (tabs.length === 0) return null;
      block.tabs = tabs;
      return block;
    }
    case "details":
    case "grid": {
      if (depth >= 2 || !Array.isArray(raw.blocks) || raw.blocks.length === 0) return null;
      const children = raw.blocks.slice(0, 12).map((b) => sanitizeBlock(b, depth + 1)).filter((b): b is SurfaceBlock => Boolean(b));
      if (children.length === 0) return null;
      block.blocks = children;
      if (kind === "details" && typeof raw.open === "boolean") block.open = raw.open;
      if (kind === "grid" && typeof raw.columns === "number" && Number.isInteger(raw.columns) && raw.columns >= 1 && raw.columns <= 4) {
        block.columns = raw.columns;
      }
      return block;
    }
  }
  return null;
}

export function parseInlineA2UIDocument(raw: string): { document?: SurfaceDocument; error?: string } {
  if (raw.length > 65536) {
    return { error: "A2UI 문서가 최대 크기(64KB)를 초과했습니다." };
  }
  let parsed: unknown;
  try {
    parsed = JSON.parse(raw);
  } catch {
    return { error: "A2UI JSON 구문을 해석하지 못했습니다." };
  }
  if (!isRecord(parsed)) {
    return { error: "A2UI 문서는 JSON 객체여야 합니다." };
  }
  const kind = safeString(parsed.kind, 16);
  const title = safeString(parsed.title, 240)?.trim();
  const fallback = safeString(parsed.fallback, 8192)?.trim() || title || "";
  if (!kind || !VALID_KINDS.has(kind) || !title) {
    return { error: "kind(panel|table|review|form)와 title이 필요합니다." };
  }

  const docActions = sanitizeCardActions(parsed.actions);

  if (kind === "panel") {
    if (!Array.isArray(parsed.blocks) || parsed.blocks.length === 0) {
      return { error: "panel 문서는 최소 1개의 block이 필요합니다." };
    }
    const blocks = parsed.blocks.slice(0, 24).map((b) => sanitizeBlock(b, 0)).filter((b): b is SurfaceBlock => Boolean(b));
    if (blocks.length === 0) {
      return { error: "유효한 A2UI 블록이 없습니다." };
    }
    const layout = parsed.layout === "row" || parsed.layout === "grid" || parsed.layout === "column" ? parsed.layout : undefined;
    const state = sanitizeState(parsed.state);
    return { document: { kind: "panel", title, fallback, layout, ...(state ? { state } : {}), ...(docActions ? { actions: docActions } : {}), blocks } };
  }

  if (kind === "table") {
    if (!Array.isArray(parsed.columns) || !Array.isArray(parsed.rows) || parsed.columns.length === 0 || parsed.rows.length === 0) {
      return { error: "table 문서는 columns와 rows가 필요합니다." };
    }
    const columns = parsed.columns.slice(0, 12).map((c) => safeString(c, 240)?.trim()).filter((c): c is string => Boolean(c));
    if (columns.length === 0) return { error: "유효한 테이블 열이 없습니다." };
    const rows: string[][] = [];
    for (const r of parsed.rows.slice(0, 80)) {
      if (!Array.isArray(r) || r.length !== columns.length) continue;
      rows.push(r.map((cell) => safeString(String(cell ?? ""), 1024) ?? ""));
    }
    if (rows.length === 0) return { error: "유효한 테이블 행이 없습니다." };
    return { document: { kind: "table", title, fallback, ...(docActions ? { actions: docActions } : {}), columns, rows } };
  }

  if (kind === "review") {
    if (!Array.isArray(parsed.sections) || parsed.sections.length === 0) {
      return { error: "review 문서는 sections가 필요합니다." };
    }
    const sections: { title: string; text: string }[] = [];
    for (const s of parsed.sections.slice(0, 16)) {
      if (!isRecord(s)) continue;
      const st = safeString(s.title, 240)?.trim();
      const body = safeString(s.text, 8192)?.trim();
      if (st && body) sections.push({ title: st, text: body });
    }
    if (sections.length === 0) return { error: "유효한 리뷰 섹션이 없습니다." };
    return { document: { kind: "review", title, fallback, ...(docActions ? { actions: docActions } : {}), sections } };
  }

  if (kind === "form") {
    if (!Array.isArray(parsed.fields) || parsed.fields.length === 0) {
      return { error: "form 문서는 fields가 필요합니다." };
    }
    const fields: SurfaceFormField[] = [];
    const seen = new Set<string>();
    for (const f of parsed.fields.slice(0, 16)) {
      if (!isRecord(f)) continue;
      const id = safeBind(f.id);
      const label = safeString(f.label, 240)?.trim();
      if (!id || !label || seen.has(id.toLowerCase())) continue;
      seen.add(id.toLowerCase());
      const type = safeString(f.type, 24);
      const options = Array.isArray(f.options)
        ? f.options.slice(0, 12).map((o) => safeString(o, 240)?.trim()).filter((o): o is string => Boolean(o))
        : undefined;
      const min = typeof f.min === "number" && Number.isFinite(f.min) ? f.min : undefined;
      const max = typeof f.max === "number" && Number.isFinite(f.max) ? f.max : undefined;
      const step = typeof f.step === "number" && Number.isFinite(f.step) && f.step > 0 ? f.step : undefined;
      const required = typeof f.required === "boolean" ? f.required : undefined;
      fields.push({
        id,
        label,
        ...(type ? { type } : {}),
        ...(options && options.length > 0 ? { options } : {}),
        ...(min !== undefined ? { min } : {}),
        ...(max !== undefined ? { max } : {}),
        ...(step !== undefined ? { step } : {}),
        ...(required !== undefined ? { required } : {}),
      });
    }
    if (fields.length === 0) return { error: "유효한 폼 필드가 없습니다." };
    return { document: { kind: "form", title, fallback, fields } };
  }

  return { error: "지원하지 않는 A2UI kind입니다." };
}

const FENCE_OPEN_RE = /^([ \t]{0,3})(`{3,}|~{3,})[ \t]*([a-zA-Z0-9_-]*)(?:[ \t]+.*)?$/;
const INLINE_UI_FENCE_FAST_RE = /(?:`{3,}|~{3,})[ \t]*(?:mermaid|a2ui)(?:[ \t\r\n]|$)/i;

export function hasInlineUIFences(text: string): boolean {
  return INLINE_UI_FENCE_FAST_RE.test(text);
}

function isClosingFence(line: string, char: string, len: number): boolean {
  const m = /^([ \t]{0,3})(`{3,}|~{3,})[ \t]*$/.exec(line);
  if (!m) return false;
  const run = m[2];
  return run.length >= len && run[0] === char && run === char.repeat(run.length);
}

const INLINE_SEGMENT_CACHE_LIMIT = 128;
const INLINE_SEGMENT_CACHE_MAX_LEN = 64_000;
const inlineSegmentCache = new Map<string, InlineSegment[]>();

export function splitInlineUISegments(source: string, streaming = false): InlineSegment[] {
  if (!hasInlineUIFences(source)) {
    return source ? [{ kind: "markdown", text: source }] : [];
  }
  const cacheable = !streaming && source.length <= INLINE_SEGMENT_CACHE_MAX_LEN;
  if (cacheable) {
    const hit = inlineSegmentCache.get(source);
    if (hit !== undefined) {
      inlineSegmentCache.delete(source);
      inlineSegmentCache.set(source, hit);
      return hit;
    }
  }

  const lines = source.replace(/\r\n?/g, "\n").split("\n");
  const segments: InlineSegment[] = [];
  let mdBuf: string[] = [];

  const flushMarkdown = () => {
    if (mdBuf.length === 0) return;
    const joined = mdBuf.join("\n");
    if (joined.trim()) {
      const prev = segments[segments.length - 1];
      if (prev && prev.kind === "markdown") {
        prev.text = `${prev.text}\n${joined}`;
      } else {
        segments.push({ kind: "markdown", text: joined });
      }
    }
    mdBuf = [];
  };

  let inOtherFence: { char: string; len: number } | null = null;
  let inSpecialFence: { lang: "mermaid" | "a2ui"; char: string; len: number; body: string[] } | null = null;

  for (const line of lines) {
    if (inSpecialFence) {
      if (isClosingFence(line, inSpecialFence.char, inSpecialFence.len)) {
        const body = inSpecialFence.body.join("\n").trim();
        if (inSpecialFence.lang === "mermaid") {
          segments.push({ kind: "mermaid", source: body });
        } else {
          const parsed = parseInlineA2UIDocument(body);
          segments.push({ kind: "a2ui", raw: body, ...parsed });
        }
        inSpecialFence = null;
      } else {
        inSpecialFence.body.push(line);
      }
      continue;
    }

    if (inOtherFence) {
      mdBuf.push(line);
      if (isClosingFence(line, inOtherFence.char, inOtherFence.len)) {
        inOtherFence = null;
      }
      continue;
    }

    const match = FENCE_OPEN_RE.exec(line);
    if (match) {
      const marker = match[2];
      const lang = match[3].toLowerCase();
      if (lang === "mermaid" || lang === "a2ui") {
        flushMarkdown();
        inSpecialFence = { lang, char: marker[0], len: marker.length, body: [] };
        continue;
      }
      inOtherFence = { char: marker[0], len: marker.length };
      mdBuf.push(line);
      continue;
    }

    mdBuf.push(line);
  }

  if (inSpecialFence) {
    const body = inSpecialFence.body.join("\n").trim();
    if (streaming) {
      if (inSpecialFence.lang === "mermaid") {
        segments.push({ kind: "mermaid", source: body, incomplete: true });
      } else {
        segments.push({ kind: "a2ui", raw: body, incomplete: true });
      }
    } else {
      // Unclosed fence after stream finished: keep readable as regular code block.
      mdBuf.push(`${inSpecialFence.char.repeat(inSpecialFence.len)}${inSpecialFence.lang}`);
      mdBuf.push(...inSpecialFence.body);
    }
  }

  flushMarkdown();
  if (cacheable) {
    inlineSegmentCache.set(source, segments);
    if (inlineSegmentCache.size > INLINE_SEGMENT_CACHE_LIMIT) {
      const oldest = inlineSegmentCache.keys().next().value;
      if (oldest !== undefined) inlineSegmentCache.delete(oldest);
    }
  }
  return segments;
}
