import { memo, useEffect, useId, useState } from "react";
import { AlertTriangle, Check, Code2, Copy, GitFork } from "lucide-react";
import { writeClipboard } from "../lib/conversation-actions";
import { useUI } from "../store/ui-store";

function resolveIsDark(theme: string): boolean {
  if (theme === "light") return false;
  if (theme === "dark") return true;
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
  mermaidSvgCache.delete(key);
  mermaidSvgCache.set(key, svg);
  if (mermaidSvgCache.size > MERMAID_CACHE_LIMIT) {
    const oldest = mermaidSvgCache.keys().next().value;
    if (oldest !== undefined) mermaidSvgCache.delete(oldest);
  }
}

function MermaidDiagram({
  source,
  title,
  incomplete,
}: {
  source: string;
  title?: string;
  incomplete?: boolean;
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
  const cachedSvg = incomplete ? undefined : getCachedSvg(cacheKey);

  const [svg, setSvg] = useState<string>(() => cachedSvg ?? "");
  const [error, setError] = useState<string>("");
  const [showSource, setShowSource] = useState(false);
  const [copied, setCopied] = useState(false);

  useEffect(() => {
    if (incomplete || !source.trim()) return;
    const hit = getCachedSvg(cacheKey);
    if (hit !== undefined) {
      setError("");
      setSvg(hit);
      return;
    }
    let cancelled = false;
    setError("");
    const targetTheme: "dark" | "default" = dark ? "dark" : "default";
    // Serialize initialize+render because mermaid holds global theme state.
    const run = async () => {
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
      setSvg(rendered.svg);
    };
    const job = renderSerial.then(run, run);
    renderSerial = job.catch(() => undefined);
    job.catch((err: unknown) => {
      if (cancelled) return;
      setSvg("");
      setError(err instanceof Error ? err.message : "Mermaid 다이어그램을 그리지 못했습니다.");
    });
    return () => {
      cancelled = true;
    };
  }, [source, dark, cacheKey, incomplete, uid]);

  async function copySource() {
    const ok = await writeClipboard(source, "Mermaid 원본 복사");
    if (!ok) return;
    setCopied(true);
    window.setTimeout(() => setCopied(false), 1400);
  }

  if (incomplete) {
    return (
      <div
        data-mermaid-diagram="loading"
        className="my-2 rounded-lg border border-border bg-panel2/40 px-3 py-2.5 text-[12px] text-dim flex items-center gap-2"
      >
        <GitFork size={13} className="text-accent animate-pulse shrink-0" />
        <span>다이어그램 구성 중…</span>
      </div>
    );
  }

  return (
    <div data-mermaid-diagram="ready" className="my-2 rounded-lg border border-border2 bg-panel overflow-hidden">
      <div className="flex items-center justify-between gap-2 px-3 py-1.5 bg-panel2/70 border-b border-border text-[12px]">
        <div className="flex items-center gap-1.5 min-w-0">
          <GitFork size={13} className="text-accent shrink-0" />
          <span className="font-medium text-text truncate">{title || "다이어그램 (Mermaid)"}</span>
        </div>
        <div className="flex items-center gap-1 shrink-0">
          <button
            type="button"
            onClick={() => setShowSource((s) => !s)}
            className="inline-flex items-center gap-1 px-2 py-0.5 rounded text-[12px] text-dim hover:text-text hover:bg-panel3 cursor-pointer"
          >
            <Code2 size={12} />
            <span>{showSource ? "다이어그램" : "원본"}</span>
          </button>
          <button
            type="button"
            onClick={() => void copySource()}
            className="inline-flex items-center gap-1 px-2 py-0.5 rounded text-[12px] text-dim hover:text-text hover:bg-panel3 cursor-pointer"
          >
            {copied ? <Check size={12} className="text-success" /> : <Copy size={12} />}
            <span>{copied ? "복사됨" : "복사"}</span>
          </button>
        </div>
      </div>

      {showSource ? (
        <pre className="p-3 bg-code-bg text-[12px] font-mono text-dim overflow-x-auto whitespace-pre leading-relaxed">
          {source}
        </pre>
      ) : error ? (
        <div className="p-3 space-y-2">
          <div className="flex items-center gap-1.5 text-[12px] text-danger">
            <AlertTriangle size={13} className="shrink-0" />
            <span>다이어그램 구문 오류</span>
          </div>
          <pre className="p-2 rounded bg-code-bg border border-border text-[12px] font-mono text-dim overflow-x-auto whitespace-pre-wrap">
            {source}
          </pre>
        </div>
      ) : svg ? (
        <div
          data-mermaid-svg
          className="p-3 overflow-x-auto flex justify-center [&_svg]:max-w-full [&_svg]:h-auto"
          dangerouslySetInnerHTML={{ __html: svg }}
        />
      ) : (
        <div className="p-3 text-[12px] text-faint">다이어그램 불러오는 중…</div>
      )}
    </div>
  );
}

export default memo(MermaidDiagram);
