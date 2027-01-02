import { memo, useEffect, useId, useState } from "react";
import { AlertTriangle, Check, Code2, Copy, GitFork } from "lucide-react";
import { writeClipboard } from "../lib/conversation-actions";
import { cn } from "../lib/utils";
import { useUI } from "../store/ui-store";

function resolveIsDark(theme: string): boolean {
  if (theme === "light") return false;
  if (theme === "dark" || theme === "high-contrast") return true;
  if (typeof window !== "undefined" && window.matchMedia) {
    return !window.matchMedia("(prefers-color-scheme: light)").matches;
  }
  if (typeof document !== "undefined") {
    return document.documentElement.dataset.theme !== "light";
  }
  return true;
}

let mermaidPromise: Promise<typeof import("mermaid")> | null = null;
let initializedTheme: "dark" | "default" | null = null;
let renderSerial: Promise<void> = Promise.resolve();

function loadMermaid() {
  if (!mermaidPromise) {
    mermaidPromise = import("mermaid").catch((err) => {
      // Never poison future attempts after a transient chunk load error.
      mermaidPromise = null;
      throw err;
    });
  }
  return mermaidPromise;
}

// Bounded LRU SVG cache so virtual scroll remounts restore diagrams in O(1)
// without re-running Mermaid layout + DOM measurement on the main thread.
const MERMAID_CACHE_LIMIT = 96;
// Count source keys and SVG text in UTF-16 code units. One unusually
// large graph must not retain an unbounded amount of text across remounts.
const MAX_CACHE_CHARS = 4 * 1024 * 1024;
let cachedChars = 0;
const mermaidSvgCache = new Map<string, string>();

function getCachedSvg(key: string): string | undefined {
  const hit = mermaidSvgCache.get(key);
  if (hit !== undefined) {
    mermaidSvgCache.delete(key);
    mermaidSvgCache.set(key, hit);
  }
  return hit;
}

function setCachedSvg(key: string, svg: string) {
  const size = key.length + svg.length;
  if (size > MAX_CACHE_CHARS) return;
  // Called only for cache misses inside the serial rendering queue.
  mermaidSvgCache.set(key, svg);
  cachedChars += size;
  while (mermaidSvgCache.size > MERMAID_CACHE_LIMIT || cachedChars > MAX_CACHE_CHARS) {
    const oldest = mermaidSvgCache.keys().next().value;
    if (oldest === undefined) break;
    cachedChars -= oldest.length + mermaidSvgCache.get(oldest)!.length;
    mermaidSvgCache.delete(oldest);
  }
}

function MermaidDiagram({
  source,
  title,
  incomplete,
  part,
}: {
  source: string;
  title?: string;
  incomplete?: boolean;
  /** It stands in a card, which has an edge already. */
  part?: boolean;
}) {
  const uid = useId().replace(/[^a-zA-Z0-9_-]/g, "");
  const theme = useUI((s) => s.theme);
  const [systemDark, setSystemDark] = useState<boolean>(() => resolveIsDark("system"));
  useEffect(() => {
    if (theme !== "system" || typeof window === "undefined" || !window.matchMedia) return;
    const mq = window.matchMedia("(prefers-color-scheme: light)");
    const onChange = () => setSystemDark(!mq.matches);
    onChange();
    mq.addEventListener?.("change", onChange);
    return () => mq.removeEventListener?.("change", onChange);
  }, [theme]);

  const dark = theme === "system" ? systemDark : resolveIsDark(theme);
  const cacheKey = `${dark ? "d" : "l"}\u0000${source}`;
  const [result, setResult] = useState<{ key: string; svg?: string }>(() => ({
    key: cacheKey, svg: incomplete ? "" : getCachedSvg(cacheKey) ?? "",
  }));
  const svg = result.key === cacheKey ? result.svg : "";
  const error = svg === undefined;
  const [showSource, setShowSource] = useState(false);
  const [copied, setCopied] = useState(false);

  useEffect(() => {
    if (incomplete || !source.trim()) return;
    const hit = getCachedSvg(cacheKey);
    if (hit !== undefined) {
      setResult((old) => old.key === cacheKey && old.svg === hit ? old : { key: cacheKey, svg: hit });
      return;
    }
    let cancelled = false;
    setResult((old) => old.key === cacheKey && old.svg === "" ? old : { key: cacheKey, svg: "" });
    const targetTheme: "dark" | "default" = dark ? "dark" : "default";
    // Serialize initialize+render because mermaid holds global theme state.
    const run = async () => {
      if (cancelled) return;
      // Another copy in the same frame can have finished before our turn.
      const ready = getCachedSvg(cacheKey);
      if (ready !== undefined) {
        setResult({ key: cacheKey, svg: ready });
        return;
      }
      const mod = await loadMermaid();
      if (cancelled) return;
      const m = mod.default;
      if (initializedTheme !== targetTheme) {
        m.initialize({
          startOnLoad: false,
          securityLevel: "strict",
          theme: targetTheme,
          flowchart: { useMaxWidth: true },
        });
        initializedTheme = targetTheme;
      }
      const id = `ez-mmd-${uid}-${Date.now()}`;
      const rendered = await m.render(id, source);
      if (cancelled) return;
      setCachedSvg(cacheKey, rendered.svg);
      setResult({ key: cacheKey, svg: rendered.svg });
    };
    const job = renderSerial.then(run, run);
    renderSerial = job.catch(() => undefined);
    job.catch(() => {
      if (!cancelled) setResult({ key: cacheKey });
    });
    return () => {
      cancelled = true;
    };
  }, [source, dark, cacheKey, incomplete, uid]);

  useEffect(() => {
    if (!copied) return;
    const id = window.setTimeout(() => setCopied(false), 1400);
    return () => window.clearTimeout(id);
  }, [copied]);

  async function copySource() {
    const ok = await writeClipboard(source, "Mermaid 원본 복사");
    if (!ok) return;
    setCopied(true);
  }

  if (incomplete) {
    return (
      <div
        data-mermaid-diagram="loading"
        className="my-2 flex items-center gap-2 text-12 text-dim"
      >
        <GitFork size={13} className="text-accent animate-pulse shrink-0" />
        <span>다이어그램 구성 중…</span>
      </div>
    );
  }

  return (
    <div data-mermaid-diagram="ready" className={cn("overflow-hidden", part ? "col-span-full min-w-0 space-y-1.5" : "my-3 rounded-lg border border-border bg-panel")}>
      <div className={cn("flex items-center justify-between gap-2", !part && "px-4 pt-2.5")}>
        <span className="min-w-0 truncate text-13 font-medium text-text" title={title}>{title || "다이어그램"}</span>
        <div className="flex items-center gap-1 shrink-0 -mr-2">
          <button
            type="button"
            onClick={() => setShowSource((s) => !s)}
            className="touch-hit inline-flex h-24px items-center gap-1 rounded px-2 text-12 text-dim hover:bg-panel2 hover:text-text cursor-pointer"
          >
            <Code2 size={12} />
            <span>{showSource ? "다이어그램" : "원본"}</span>
          </button>
          <button
            type="button"
            onClick={() => void copySource()}
            className="touch-hit inline-flex h-24px items-center gap-1 rounded px-2 text-12 text-dim hover:bg-panel2 hover:text-text cursor-pointer"
          >
            {copied ? <Check size={12} className="text-success" /> : <Copy size={12} />}
            <span>{copied ? "복사됨" : "복사"}</span>
          </button>
        </div>
      </div>

      {showSource ? (
        <pre className="px-4 py-3 text-12 font-mono text-dim overflow-x-auto whitespace-pre leading-relaxed">
          {source}
        </pre>
      ) : error ? (
        <div className="p-3 space-y-2">
          <div className="flex items-center gap-1.5 text-12 text-danger">
            <AlertTriangle size={13} className="shrink-0" />
            <span>다이어그램 구문 오류</span>
          </div>
          <pre className="text-12 font-mono text-dim overflow-x-auto whitespace-pre-wrap">
            {source}
          </pre>
        </div>
      ) : svg ? (
        <div
          // Mermaid names a picture only by an `accTitle` of its source.
          ref={(box) => { box?.querySelector("svg:not([aria-labelledby])")?.setAttribute("aria-label", title || "다이어그램"); }}
          data-mermaid-svg
          className="p-3 overflow-x-auto flex justify-center [&_svg]:max-w-full [&_svg]:h-auto"
          dangerouslySetInnerHTML={{ __html: svg }}
        />
      ) : (
        <div className="p-3 text-12 text-faint">다이어그램 불러오는 중…</div>
      )}
    </div>
  );
}

export default memo(MermaidDiagram);
