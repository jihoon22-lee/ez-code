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

  md.renderer.rules.fence = (tokens, idx) => {
    const token = tokens[idx];
    const lang = (token.info ?? "").trim().split(/\s+/)[0] || "text";
    const code = token.content;
    const highlighted = highlightCodeSync(code, lang);
    const body = highlighted ?? `<pre><code>${escapeHtml(code)}</code></pre>`;
    return `<div class="ez-code-block" data-lang="${escapeHtml(lang)}"><div class="ez-code-header"><span>${escapeHtml(lang)}</span><button type="button" class="ez-code-copy" data-copy-code="1">복사</button></div>${body}</div>`;
  };

  return md;
}

type ShikiHighlighter = {
  codeToHtml: (code: string, opts: { lang: string; themes: { dark: string; light: string }; defaultColor: false }) => string;
  getLoadedLanguages: () => string[];
};

let shikiInstance: ShikiHighlighter | null = null;
let shikiPromise: Promise<void> | null = null;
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

// Fine-grained lazy Shiki loader: uses JS RegExp engine (no 622KB WASM) and
// bundles ONLY the core developer languages + 2 themes locally.
export function ensureShikiLoaded(onReady?: () => void) {
  if (shikiInstance) return;
  if (onReady) shikiListeners.add(onReady);
  if (shikiPromise) return;
  shikiPromise = Promise.all([
    import("shiki/core"),
    import("shiki/engine/javascript"),
    import("shiki/themes/tokyo-night.mjs"),
    import("shiki/themes/github-light.mjs"),
    import("shiki/langs/typescript.mjs"),
    import("shiki/langs/tsx.mjs"),
    import("shiki/langs/javascript.mjs"),
    import("shiki/langs/jsx.mjs"),
    import("shiki/langs/go.mjs"),
    import("shiki/langs/python.mjs"),
    import("shiki/langs/shellscript.mjs"),
    import("shiki/langs/json.mjs"),
    import("shiki/langs/yaml.mjs"),
    import("shiki/langs/markdown.mjs"),
    import("shiki/langs/css.mjs"),
    import("shiki/langs/html.mjs"),
    import("shiki/langs/rust.mjs"),
    import("shiki/langs/sql.mjs"),
    import("shiki/langs/diff.mjs"),
  ])
    .then(async ([core, engine, darkTheme, lightTheme, ...langs]) => {
      const h = await core.createHighlighterCore({
        themes: [darkTheme.default, lightTheme.default],
        langs: langs.map((m) => m.default),
        engine: engine.createJavaScriptRegexEngine(),
      });
      shikiInstance = h as unknown as ShikiHighlighter;
      for (const fn of shikiListeners) fn();
      shikiListeners.clear();
    })
    .catch(() => {
      shikiPromise = null;
    });
}

function highlightCodeSync(code: string, rawLang: string): string | null {
  if (!shikiInstance) {
    ensureShikiLoaded();
    return null;
  }
  const normalized = LANG_ALIASES[rawLang.toLowerCase()] ?? rawLang.toLowerCase();
  const loaded = shikiInstance.getLoadedLanguages();
  if (!loaded.includes(normalized)) {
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

export function renderMarkdownHtml(source: string): string {
  if (!source) return "";
  return parser.render(source);
}
