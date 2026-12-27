// Dedicated Web Worker for off-main-thread Markdown + Shiki rendering.
// Bundled locally by Vite as a hashed `'self'` module chunk (zero CDN).
import {
  createMarkdownParser,
  createShikiCore,
  extractFencedLangs,
  GRAMMAR_LOADERS,
  grammarOf,
  HtmlCache,
  normalizeCodeLang,
  type MarkdownRenderEnv,
  type ShikiHighlighter,
} from "./markdown-shiki";

export interface MarkdownWorkerRequest {
  id: number;
  source: string;
  folder?: string;
  maxHighlightChars?: number;
  skipHighlight?: boolean;
}

export interface MarkdownWorkerResponse {
  id: number;
  html?: string;
  error?: string;
}

let shikiInstance: ShikiHighlighter | null = null;
let shikiPromise: Promise<ShikiHighlighter | null> | null = null;
const loadingGrammars = new Map<string, Promise<void>>();
const highlightCache = new HtmlCache();

function ensureShiki(): Promise<ShikiHighlighter | null> {
  if (shikiInstance) return Promise.resolve(shikiInstance);
  if (!shikiPromise) {
    shikiPromise = createShikiCore().then((h) => {
      if (h) shikiInstance = h;
      else shikiPromise = null;
      return h;
    });
  }
  return shikiPromise;
}

async function ensureGrammars(source: string): Promise<void> {
  const langs = extractFencedLangs(source);
  if (langs.size === 0) return;
  const h = await ensureShiki();
  if (!h) return;
  const loaded = new Set(h.getLoadedLanguages());
  const tasks: Promise<void>[] = [];
  for (const lang of langs) {
    const grammar = grammarOf(lang);
    if (!grammar || loaded.has(grammar)) continue;
    let pending = loadingGrammars.get(grammar);
    if (!pending) {
      const loader = GRAMMAR_LOADERS[grammar];
      if (!loader) continue;
      pending = loader()
        .then(async (mod) => {
          if (!h.getLoadedLanguages().includes(grammar)) {
            await h.loadLanguage(mod.default);
          }
        })
        .catch(() => {})
        .finally(() => {
          loadingGrammars.delete(grammar);
        });
      loadingGrammars.set(grammar, pending);
    }
    tasks.push(pending);
  }
  if (tasks.length > 0) await Promise.all(tasks);
}

const parser = createMarkdownParser((code, rawLang) => {
  const grammar = grammarOf(normalizeCodeLang(rawLang));
  if (!grammar || !shikiInstance) return null;
  const cacheKey = `${grammar}\u0000${code}`;
  const cached = highlightCache.get(cacheKey);
  if (cached !== undefined) return cached;
  if (!shikiInstance.getLoadedLanguages().includes(grammar)) return null;
  try {
    const html = shikiInstance.codeToHtml(code, {
      lang: grammar,
      themes: { dark: "tokyo-night", light: "github-light" },
      defaultColor: false,
    });
    highlightCache.set(cacheKey, html);
    return html;
  } catch {
    return null;
  }
});

self.addEventListener("message", (event: MessageEvent<MarkdownWorkerRequest>) => {
  const req = event.data;
  if (!req || typeof req.id !== "number" || typeof req.source !== "string") return;
  void (async () => {
    try {
      if (!req.skipHighlight) {
        await ensureGrammars(req.source);
      }
      const env: MarkdownRenderEnv = {
        skipHighlight: req.skipHighlight,
        maxHighlightChars: req.maxHighlightChars,
        folder: req.folder,
      };
      const html = parser.render(req.source, { ...env });
      const reply: MarkdownWorkerResponse = { id: req.id, html };
      self.postMessage(reply);
    } catch (err) {
      const reply: MarkdownWorkerResponse = {
        id: req.id,
        error: err instanceof Error ? err.message : "worker render failed",
      };
      self.postMessage(reply);
    }
  })();
});
