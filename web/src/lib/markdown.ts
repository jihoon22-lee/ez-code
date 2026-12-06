import MarkdownIt from "markdown-it";

// Fix CommonMark right-flanking emphasis failure when Korean Hangul immediately
// follows closing punctuation inside **...**, e.g. "**방법 3 (반복문)**이 가장..."
const KOREAN_BOLD_INLINE_RE = /^\*\*([^*\n]+?[)\]}'"”’`%])\*\*(?=[가-힣])/;

function koreanBoldPlugin(md: InstanceType<typeof MarkdownIt>) {
  md.inline.ruler.before("emphasis", "korean_bold", (state, silent) => {
    const src = state.src.slice(state.pos);
    const match = KOREAN_BOLD_INLINE_RE.exec(src);
    if (!match) return false;
    if (!silent) {
      const open = state.push("strong_open", "strong", 1);
      open.markup = "**";
      const inner = state.push("text", "", 0);
      inner.content = match[1];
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
}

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
      return false;
    }
    return defaultValidate(url);
  };

  const defaultLinkOpen =
    md.renderer.rules.link_open ??
    ((tokens, idx, options, _env, self) => self.renderToken(tokens, idx, options));

  md.renderer.rules.link_open = (tokens, idx, options, env, self) => {
    tokens[idx].attrSet("target", "_blank");
    tokens[idx].attrSet("rel", "noopener noreferrer");
    return defaultLinkOpen(tokens, idx, options, env, self);
  };

  md.renderer.rules.fence = (tokens, idx, _options, env) => {
    const token = tokens[idx];
    const lang = (token.info ?? "").trim().split(/\s+/)[0] || "text";
    const code = token.content;
    const renderEnv = env as MarkdownRenderEnv | undefined;
    const highlighted = renderEnv?.skipHighlight ? null : highlightCodeSync(code, lang);
    const body = highlighted ?? `<pre><code>${escapeHtml(code)}</code></pre>`;
    return `<div class="ez-code-block" data-lang="${escapeHtml(lang)}"><div class="ez-code-header"><span>${escapeHtml(lang)}</span><button type="button" class="ez-code-copy" data-copy-code="1">복사</button></div>${body}</div>`;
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
const shikiListeners = new Set<() => void>();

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

const LANG_LOADERS: Record<string, () => Promise<{ default: unknown }>> = {
  typescript: () => import("shiki/langs/typescript.mjs"),
  tsx: () => import("shiki/langs/tsx.mjs"),
  javascript: () => import("shiki/langs/javascript.mjs"),
  jsx: () => import("shiki/langs/jsx.mjs"),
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

function notifyShikiListeners() {
  for (const fn of shikiListeners) fn();
}

export function subscribeShikiReady(fn: () => void): () => void {
  shikiListeners.add(fn);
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
      notifyShikiListeners();
      return shikiInstance;
    })
    .catch(() => {
      shikiCorePromise = null;
      return null;
    });
  return shikiCorePromise;
}

// On-demand single-language loader: only downloads the exact grammar actually used!
function requestLanguage(lang: string) {
  const loader = LANG_LOADERS[lang];
  if (!loader || loadingLangs.has(lang)) return;
  loadingLangs.add(lang);
  void Promise.all([ensureShikiCore(), loader()])
    .then(async ([h, mod]) => {
      if (!h) return;
      if (!h.getLoadedLanguages().includes(lang)) {
        await h.loadLanguage(mod.default);
      }
      notifyShikiListeners();
    })
    .catch(() => {
      loadingLangs.delete(lang);
    });
}

// Kept for backward compatibility; only initializes when explicitly needed.
export function ensureShikiLoaded(onReady?: () => void) {
  if (onReady) shikiListeners.add(onReady);
  void ensureShikiCore();
}

function highlightCodeSync(code: string, rawLang: string): string | null {
  const normalized = LANG_ALIASES[rawLang.toLowerCase()] ?? rawLang.toLowerCase();
  if (!LANG_LOADERS[normalized]) {
    return null;
  }
  if (!shikiInstance) {
    requestLanguage(normalized);
    return null;
  }
  const loaded = shikiInstance.getLoadedLanguages();
  if (!loaded.includes(normalized)) {
    requestLanguage(normalized);
    return null;
  }
  try {
    return shikiInstance.codeToHtml(code, {
      lang: normalized,
      themes: { dark: "tokyo-night", light: "github-light" },
      defaultColor: false,
    });
  } catch {
    return null;
  }
}

const parser = createParser();

export function renderMarkdownHtml(source: string, opts?: { skipHighlight?: boolean }): string {
  if (!source) return "";
  return parser.render(source, opts ? { skipHighlight: opts.skipHighlight } : undefined);
}
