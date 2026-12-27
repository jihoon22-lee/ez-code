import {
  createMarkdownParser,
  createShikiCore,
  extractFencedLangs,
  GRAMMAR_LOADERS,
  grammarOf,
  HtmlCache,
  koreanBoldPlugin,
  LANGS_PER_GRAMMAR,
  normalizeCodeLang,
  type MarkdownRenderEnv,
  type ShikiHighlighter,
} from "./markdown-shiki";

export { extractFencedLangs, koreanBoldPlugin, normalizeCodeLang, type MarkdownRenderEnv };

let shikiInstance: ShikiHighlighter | null = null;
let shikiCorePromise: Promise<ShikiHighlighter | null> | null = null;
const loadingLangs = new Set<string>();
const shikiListeners = new Map<(lang: string) => void, Set<string> | null>();
const highlightCache = new HtmlCache();

let shikiLangEpoch = 0;

function notifyShikiListeners(loadedGrammar: string) {
  shikiLangEpoch++;
  const langs = LANGS_PER_GRAMMAR[loadedGrammar] ?? [loadedGrammar];
  for (const [fn, wanted] of shikiListeners.entries()) {
    if (!wanted || langs.some((l) => wanted.has(l))) {
      fn(loadedGrammar);
    }
  }
}

export function subscribeShikiReady(fn: (lang: string) => void, wantedLangs?: Set<string> | null): () => void {
  shikiListeners.set(fn, wantedLangs ?? null);
  return () => { shikiListeners.delete(fn); };
}

function ensureShikiCore(): Promise<ShikiHighlighter | null> {
  if (shikiInstance) return Promise.resolve(shikiInstance);
  if (shikiCorePromise) return shikiCorePromise;
  shikiCorePromise = createShikiCore().then((h) => {
    if (h) shikiInstance = h;
    else shikiCorePromise = null;
    return h;
  });
  return shikiCorePromise;
}

// On-demand single-grammar loader: only downloads the exact grammar actually used.
function requestGrammar(grammar: string) {
  const loader = GRAMMAR_LOADERS[grammar];
  if (!loader || loadingLangs.has(grammar)) return;
  loadingLangs.add(grammar);
  void Promise.all([ensureShikiCore(), loader()])
    .then(async ([h, mod]) => {
      if (!h) {
        loadingLangs.delete(grammar);
        return;
      }
      if (!h.getLoadedLanguages().includes(grammar)) {
        await h.loadLanguage(mod.default);
      }
      loadingLangs.delete(grammar);
      notifyShikiListeners(grammar);
    })
    .catch(() => {
      loadingLangs.delete(grammar);
    });
}

export function highlightCodeSync(code: string, rawLang: string): string | null {
  const normalized = normalizeCodeLang(rawLang);
  const grammar = grammarOf(normalized);
  if (!grammar) {
    return null;
  }
  const cacheKey = `${grammar}\u0000${code}`;
  const cached = highlightCache.get(cacheKey);
  if (cached !== undefined) return cached;
  if (!shikiInstance) {
    requestGrammar(grammar);
    return null;
  }
  const loaded = shikiInstance.getLoadedLanguages();
  if (!loaded.includes(grammar)) {
    requestGrammar(grammar);
    return null;
  }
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
}

const parser = createMarkdownParser(highlightCodeSync);

// Bounded LRU cache for rendered markdown HTML so virtualized scroll remounts
// avoid re-running MarkdownIt over unchanged messages.
const MARKDOWN_CACHE_MAX_SOURCE = 48_000;
const markdownHtmlCache = new HtmlCache();
const workerHtmlCache = new HtmlCache();

function workerCacheKey(source: string, opts?: Pick<MarkdownRenderEnv, "maxHighlightChars" | "folder" | "skipHighlight">): string {
  const skip = opts?.skipHighlight ? 1 : 0;
  const maxChars = opts?.maxHighlightChars ?? 0;
  return `w:${skip}:${maxChars}:${opts?.folder ?? ""}\u0000${source}`;
}

export function getWorkerCachedMarkdownHtml(source: string, opts?: MarkdownRenderEnv): string | undefined {
  if (!source || opts?.streaming || source.length > MARKDOWN_CACHE_MAX_SOURCE) return undefined;
  return workerHtmlCache.get(workerCacheKey(source, opts));
}

export function putWorkerCachedMarkdownHtml(source: string, html: string, opts?: MarkdownRenderEnv): void {
  if (!source || !html || opts?.streaming || source.length > MARKDOWN_CACHE_MAX_SOURCE) return;
  workerHtmlCache.set(workerCacheKey(source, opts), html);
}

export function renderMarkdownHtml(source: string, opts?: MarkdownRenderEnv): string {
  if (!source) return "";
  if (!opts?.streaming && !opts?.skipHighlight && source.length <= MARKDOWN_CACHE_MAX_SOURCE) {
    const workerHit = workerHtmlCache.get(workerCacheKey(source, opts));
    if (workerHit !== undefined) return workerHit;
  }
  const skip = opts?.skipHighlight ? 1 : 0;
  const maxChars = opts?.maxHighlightChars ?? 0;
  const cacheable = !opts?.streaming && source.length <= MARKDOWN_CACHE_MAX_SOURCE;
  const key = cacheable ? `${shikiLangEpoch}:${skip}:${maxChars}:${opts?.folder ?? ""}\u0000${source}` : "";
  if (cacheable) {
    const hit = markdownHtmlCache.get(key);
    if (hit !== undefined) return hit;
  }
  const html = parser.render(source, opts && { ...opts });
  if (cacheable) markdownHtmlCache.set(key, html);
  return html;
}
