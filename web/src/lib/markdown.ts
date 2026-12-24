import MarkdownIt from "markdown-it";
import { fileLink, type FileLink } from "./file-link";

// Fix CommonMark right-flanking emphasis failure when Korean Hangul immediately
// follows closing punctuation inside **...**, e.g. "**방법 3 (반복문)**이 가장..."
// Sticky (/y) avoids O(N^2) substring slices on every "**".
const KOREAN_BOLD_INLINE_RE = /\*\*([^*\n]+?[)\]}'"”’`%.!?~>』」》】℃$])\*\*(?=[가-힣])/y;

export function koreanBoldPlugin(md: InstanceType<typeof MarkdownIt>) {
  md.inline.ruler.before("emphasis", "korean_bold", (state, silent) => {
    if (state.src.charCodeAt(state.pos) !== 0x2a || state.src.charCodeAt(state.pos + 1) !== 0x2a) {
      return false;
    }
    KOREAN_BOLD_INLINE_RE.lastIndex = state.pos;
    const match = KOREAN_BOLD_INLINE_RE.exec(state.src);
    if (!match) return false;
    if (!silent) {
      const open = state.push("strong_open", "strong", 1);
      open.markup = "**";
      // Parse nested inline markup (such as `code` or links) inside the bold span.
      const innerTokens: typeof state.tokens = [];
      md.inline.parse(match[1], md, state.env, innerTokens);
      for (const tok of innerTokens) {
        state.tokens.push(tok);
      }
      const close = state.push("strong_close", "strong", -1);
      close.markup = "**";
    }
    state.pos += match[0].length;
    return true;
  });
}

function escapeHtml(text: string): string {
  return text
    .replace(/&/g, "&amp;")
    .replace(/</g, "&lt;")
    .replace(/>/g, "&gt;")
    .replace(/"/g, "&quot;");
}

interface MarkdownRenderEnv {
  skipHighlight?: boolean;
  /** Skip Shiki highlighting for oversized fenced blocks (e.g. in CPU Saver Mode). */
  maxHighlightChars?: number;
  /** The folder of the workspace the text is about. Links to files in it open them. */
  folder?: string;
}

function fileButton(path: string, line: string, label: string): string {
  return `<button type="button" class="ez-file-ref" data-file-path="${escapeHtml(path)}"${line ? ` data-file-line="${escapeHtml(line)}"` : ""} title="클릭하여 파일 열기">${label}`;
}

const FILE_REF_RE = /^([a-zA-Z0-9_.\-/@]+?\.(?:ts|tsx|js|jsx|mjs|cjs|go|py|rs|java|kt|c|cc|cpp|h|hpp|css|scss|html|json|yaml|yml|toml|md|sql|sh|bash|zsh|svelte|vue|rb|php|swift|xml))(?::(\d+)(?:-\d+)?)?$/;

function createParser() {
  const md = new MarkdownIt({
    html: false,
    linkify: true,
    breaks: true,
    typographer: false,
  })
    .disable(["image"])
    .use(koreanBoldPlugin);

  const defaultValidate = md.validateLink;
  md.validateLink = (url: string) => {
    const trimmed = url.trim().toLowerCase();
    if (!trimmed.startsWith("http://") && !trimmed.startsWith("https://") && !trimmed.startsWith("mailto:")) {
      return fileLink(url) !== null; // file_links makes no address of it
    }
    return defaultValidate(url);
  };

  // A link to a file becomes a button that opens it here. One outside the
  // workspace cannot be opened, so the path stands behind the words.
  md.core.ruler.push("file_links", (state) => {
    const folder = (state.env as MarkdownRenderEnv | undefined)?.folder;
    for (const { children } of state.tokens) {
      let file: FileLink | null = null;
      for (const token of children ?? []) {
        if (token.type === "link_open") {
          const href = String(token.attrGet("href") ?? "");
          file = /^(?:https?|mailto):/i.test(href) ? null : fileLink(href, folder);
          if (file) [token.type, token.meta] = ["file_open", file];
        } else if (file && token.type === "link_close") {
          [token.type, token.meta] = ["file_close", file];
          file = null;
        } else if (file && token.type === "code_inline") {
          token.meta = file;
        }
      }
    }
  });
  md.renderer.rules.file_open = (tokens, idx) => {
    const file = tokens[idx].meta as FileLink;
    return file.inside ? fileButton(file.path, file.line ? String(file.line) : "", "") : "";
  };
  md.renderer.rules.file_close = (tokens, idx) => {
    const file = tokens[idx].meta as FileLink;
    return file.inside ? "</button>" : ` <code>${escapeHtml(file.path + (file.line ? `:${file.line}` : ""))}</code>`;
  };

  const defaultLinkOpen =
    md.renderer.rules.link_open ??
    ((tokens, idx, options, _env, self) => self.renderToken(tokens, idx, options));

  md.renderer.rules.link_open = (tokens, idx, options, env, self) => {
    tokens[idx].attrSet("target", "_blank");
    tokens[idx].attrSet("rel", "noopener noreferrer");
    // A link keeps the browser's own menu (open in a new tab, copy the address).
    tokens[idx].attrSet("data-native-menu", "");
    return defaultLinkOpen(tokens, idx, options, env, self);
  };

  md.renderer.rules.code_inline = (tokens, idx) => {
    const content = tokens[idx].content;
    const trimmed = content.trim();
    const m = tokens[idx].meta ? null : FILE_REF_RE.exec(trimmed); // not a button in the button of a link
    if (m && !trimmed.startsWith("http") && !trimmed.includes("..")) {
      const path = m[1];
      const line = m[2] ?? "";
      // Require either a path separator or explicit :line so bare words like "foo.json" still work nicely when cited
      if (path.includes("/") || line !== "") {
        return fileButton(path, line, escapeHtml(trimmed)) + "</button>";
      }
    }
    return `<code>${escapeHtml(content)}</code>`;
  };

  md.renderer.rules.fence = (tokens, idx, _options, env) => {
    const token = tokens[idx];
    const lang = (token.info ?? "").trim().split(/\s+/)[0] || "text";
    const code = token.content;
    const renderEnv = env as MarkdownRenderEnv | undefined;
    const tooLarge = Boolean(renderEnv?.maxHighlightChars && code.length > renderEnv.maxHighlightChars);
    const highlighted = renderEnv?.skipHighlight || tooLarge ? null : highlightCodeSync(code, lang);
    const body = highlighted ?? `<pre><code>${escapeHtml(code)}</code></pre>`;
    const isShell = ["sh", "bash", "shell", "zsh", "shellscript", "console"].includes(lang.toLowerCase());
    const runBtn = isShell
      ? `<button type="button" class="ez-code-run" data-run-code="1" title="터미널에서 실행">실행</button>`
      : "";
    return `<div class="ez-code-block" data-lang="${escapeHtml(lang)}"><div class="ez-code-header"><span>${escapeHtml(lang)}</span><span class="ez-code-actions" data-native-menu>${runBtn}<button type="button" class="ez-code-copy" data-copy-code="1">복사</button></span></div>${body}</div>`;
  };

  return md;
}

type ShikiHighlighter = {
  codeToHtml: (code: string, opts: { lang: string; themes: { dark: string; light: string }; defaultColor: false }) => string;
  getLoadedLanguages: () => string[];
  loadLanguage: (...langs: unknown[]) => Promise<void>;
};

let shikiInstance: ShikiHighlighter | null = null;
let shikiCorePromise: Promise<ShikiHighlighter | null> | null = null;
const loadingLangs = new Set<string>();
const shikiListeners = new Map<(lang: string) => void, Set<string> | null>();

// Bounded LRU cache (count + approximate byte budget) for highlighted code
// blocks so streaming and re-renders never re-run Shiki over unchanged blocks.
const HIGHLIGHT_CACHE_LIMIT = 256;
const HIGHLIGHT_CACHE_MAX_BYTES = 2 * 1024 * 1024;
const highlightCache = new Map<string, string>();
let highlightCacheBytes = 0;

function setHighlightCache(key: string, html: string) {
  const existing = highlightCache.get(key);
  if (existing !== undefined) {
    highlightCacheBytes -= existing.length * 2;
    highlightCache.delete(key);
  }
  const entryBytes = html.length * 2;
  if (entryBytes > HIGHLIGHT_CACHE_MAX_BYTES / 2) return;
  highlightCache.set(key, html);
  highlightCacheBytes += entryBytes;
  while (highlightCache.size > HIGHLIGHT_CACHE_LIMIT || highlightCacheBytes > HIGHLIGHT_CACHE_MAX_BYTES) {
    const oldestKey = highlightCache.keys().next().value;
    if (oldestKey === undefined) break;
    const oldestVal = highlightCache.get(oldestKey);
    highlightCache.delete(oldestKey);
    if (oldestVal !== undefined) highlightCacheBytes -= oldestVal.length * 2;
  }
}

const LANG_ALIASES: Record<string, string> = {
  ts: "typescript",
  js: "javascript",
  py: "python",
  sh: "shellscript",
  bash: "shellscript",
  shell: "shellscript",
  zsh: "shellscript",
  yml: "yaml",
  md: "markdown",
  rs: "rust",
  golang: "go",
};

// Share the single TSX superset grammar across TS/JS/JSX/TSX so Vite doesn't
// bundle 4 separate ~175 KB grammar chunks (~520 KB saved) while keeping
// extractFencedLangs() returning canonical language IDs.
const GRAMMAR_FOR_LANG: Record<string, string> = {
  typescript: "tsx",
  javascript: "tsx",
  jsx: "tsx",
  tsx: "tsx",
};
const LANGS_PER_GRAMMAR: Record<string, string[]> = {
  tsx: ["tsx", "typescript", "javascript", "jsx"],
};

const GRAMMAR_LOADERS: Record<string, () => Promise<{ default: unknown }>> = {
  tsx: () => import("shiki/langs/tsx.mjs"),
  go: () => import("shiki/langs/go.mjs"),
  python: () => import("shiki/langs/python.mjs"),
  shellscript: () => import("shiki/langs/shellscript.mjs"),
  json: () => import("shiki/langs/json.mjs"),
  yaml: () => import("shiki/langs/yaml.mjs"),
  markdown: () => import("shiki/langs/markdown.mjs"),
  css: () => import("shiki/langs/css.mjs"),
  html: () => import("shiki/langs/html.mjs"),
  rust: () => import("shiki/langs/rust.mjs"),
  sql: () => import("shiki/langs/sql.mjs"),
  diff: () => import("shiki/langs/diff.mjs"),
};

function grammarOf(lang: string): string | undefined {
  const g = GRAMMAR_FOR_LANG[lang] ?? lang;
  return GRAMMAR_LOADERS[g] ? g : undefined;
}

export function normalizeCodeLang(rawLang: string): string {
  const lower = rawLang.trim().toLowerCase();
  return LANG_ALIASES[lower] ?? lower;
}

export function extractFencedLangs(source: string): Set<string> {
  const langs = new Set<string>();
  const re = /^[ \t]{0,3}(?:`{3,}|~{3,})[ \t]*([a-zA-Z0-9_+-]+)/gm;
  let m: RegExpExecArray | null;
  while ((m = re.exec(source)) !== null) {
    const norm = normalizeCodeLang(m[1]);
    if (grammarOf(norm)) langs.add(norm);
  }
  return langs;
}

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
  shikiCorePromise = Promise.all([
    import("shiki/core"),
    import("shiki/engine/javascript"),
    import("shiki/themes/tokyo-night.mjs"),
    import("shiki/themes/github-light.mjs"),
  ])
    .then(async ([core, engine, darkTheme, lightTheme]) => {
      const h = await core.createHighlighterCore({
        themes: [darkTheme.default, lightTheme.default],
        langs: [],
        engine: engine.createJavaScriptRegexEngine(),
      });
      shikiInstance = h as unknown as ShikiHighlighter;
      return shikiInstance;
    })
    .catch(() => {
      shikiCorePromise = null;
      return null;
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
  if (cached !== undefined) {
    // Refresh LRU position
    highlightCache.delete(cacheKey);
    highlightCache.set(cacheKey, cached);
    return cached;
  }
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
    setHighlightCache(cacheKey, html);
    return html;
  } catch {
    return null;
  }
}

const parser = createParser();

// Bounded LRU cache for rendered markdown HTML so virtualized scroll remounts
// avoid re-running MarkdownIt over unchanged messages.
const MARKDOWN_CACHE_LIMIT = 256;
const MARKDOWN_CACHE_MAX_SOURCE = 48_000;
const markdownHtmlCache = new Map<string, string>();

export function renderMarkdownHtml(source: string, opts?: MarkdownRenderEnv): string {
  if (!source) return "";
  const skip = opts?.skipHighlight ? 1 : 0;
  const maxChars = opts?.maxHighlightChars ?? 0;
  const cacheable = source.length <= MARKDOWN_CACHE_MAX_SOURCE;
  const key = cacheable ? `${shikiLangEpoch}:${skip}:${maxChars}:${opts?.folder ?? ""}\u0000${source}` : "";
  if (cacheable) {
    const hit = markdownHtmlCache.get(key);
    if (hit !== undefined) {
      markdownHtmlCache.delete(key);
      markdownHtmlCache.set(key, hit);
      return hit;
    }
  }
  const html = parser.render(source, opts && { ...opts });
  if (cacheable) {
    markdownHtmlCache.set(key, html);
    if (markdownHtmlCache.size > MARKDOWN_CACHE_LIMIT) {
      const oldest = markdownHtmlCache.keys().next().value;
      if (oldest !== undefined) markdownHtmlCache.delete(oldest);
    }
  }
  return html;
}
