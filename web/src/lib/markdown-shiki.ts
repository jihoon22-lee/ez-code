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

export function escapeHtml(text: string): string {
  return text
    .replace(/&/g, "&amp;")
    .replace(/</g, "&lt;")
    .replace(/>/g, "&gt;")
    .replace(/"/g, "&quot;");
}

export interface MarkdownRenderEnv {
  skipHighlight?: boolean;
  /** Intermediate answers belong to the mounted turn, not the shared scroll cache. */
  streaming?: boolean;
  /** Skip Shiki highlighting for oversized fenced blocks (e.g. in CPU Saver Mode). */
  maxHighlightChars?: number;
  /** The folder of the workspace the text is about. Links to files in it open them. */
  folder?: string;
}

function fileButton(path: string, line: string, label: string): string {
  return `<button type="button" class="ez-file-ref" data-file-path="${escapeHtml(path)}"${line ? ` data-file-line="${escapeHtml(line)}"` : ""} title="클릭하여 파일 열기">${label}`;
}

const FILE_REF_RE = /^([a-zA-Z0-9_.\-/@]+?\.(?:ts|tsx|js|jsx|mjs|cjs|go|py|rs|java|kt|c|cc|cpp|h|hpp|css|scss|html|json|yaml|yml|toml|md|sql|sh|bash|zsh|svelte|vue|rb|php|swift|xml))(?::(\d+)(?:-\d+)?)?$/;

export function createMarkdownParser(highlightCode: (code: string, rawLang: string) => string | null) {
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
    const highlighted = renderEnv?.skipHighlight || tooLarge ? null : highlightCode(code, lang);
    const body = highlighted ?? `<pre><code>${escapeHtml(code)}</code></pre>`;
    const isShell = ["sh", "bash", "shell", "zsh", "shellscript", "console"].includes(lang.toLowerCase());
    const runBtn = isShell
      ? `<button type="button" class="ez-code-run touch-hit" data-run-code="1" title="터미널에서 실행">실행</button>`
      : "";
    return `<div class="ez-code-block" data-lang="${escapeHtml(lang)}"><div class="ez-code-header"><span>${escapeHtml(lang)}</span><span class="ez-code-actions" data-native-menu>${runBtn}<button type="button" class="ez-code-copy touch-hit" data-copy-code="1">복사</button></span></div>${body}</div>`;
  };

  return md;
}

export type ShikiHighlighter = {
  codeToHtml: (code: string, opts: { lang: string; themes: { dark: string; light: string }; defaultColor: false }) => string;
  getLoadedLanguages: () => string[];
  loadLanguage: (...langs: unknown[]) => Promise<void>;
};

// Independent budgets for highlighted blocks and completed messages. Count
// both the source in the key and the HTML, at two bytes per UTF-16 unit.
export const CACHE_LIMIT = 256;
export const CACHE_MAX_BYTES = 2 * 1024 * 1024;

export class HtmlCache {
  private readonly items = new Map<string, string>();
  private bytes = 0;

  get(key: string) {
    const html = this.items.get(key);
    if (html !== undefined) {
      this.items.delete(key);
      this.items.set(key, html);
    }
    return html;
  }

  set(key: string, html: string) {
    const size = (key.length + html.length) * 2;
    if (size > CACHE_MAX_BYTES / 2) return;
    const prior = this.items.get(key);
    if (prior !== undefined) {
      this.items.delete(key);
      this.bytes -= (key.length + prior.length) * 2;
    }
    this.items.set(key, html);
    this.bytes += size;
    while (this.items.size > CACHE_LIMIT || this.bytes > CACHE_MAX_BYTES) {
      const oldest = this.items.entries().next().value;
      if (!oldest) break;
      this.items.delete(oldest[0]);
      this.bytes -= (oldest[0].length + oldest[1].length) * 2;
    }
  }
}

export const LANG_ALIASES: Record<string, string> = {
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
export const GRAMMAR_FOR_LANG: Record<string, string> = {
  typescript: "tsx",
  javascript: "tsx",
  jsx: "tsx",
  tsx: "tsx",
};
export const LANGS_PER_GRAMMAR: Record<string, string[]> = {
  tsx: ["tsx", "typescript", "javascript", "jsx"],
};

export const GRAMMAR_LOADERS: Record<string, () => Promise<{ default: unknown }>> = {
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

export function grammarOf(lang: string): string | undefined {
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

/**
 * Colours of the two themes that are hard to read on the ground of a code
 * block (below 4.5:1), and what stands in for them: in the dark theme the same
 * hue, lighter; in the light one the colour GitHub uses for it today.
 */
export const LEGIBLE = {
  dark: {
    "#51597d": "#7c85ad",
    "#4e5579": "#7c85ad",
    "#747ca1": "#7c85ad",
    "#5a638c": "#858eb8",
    "#646e9c": "#8f98c2",
    "#914c54": "#bd7680",
    "#ba3c97": "#cc5cac",
  },
  light: {
    "#d73a49": "#cf222e",
    "#fafbfc": "#cf222e",
    "#e36209": "#953800",
    "#22863a": "#116329",
    "#6a737d": "#59636e",
    "#f6f8fa": "#59636e",
  },
};

export async function createShikiCore(): Promise<ShikiHighlighter | null> {
  try {
    const [core, engine, darkTheme, lightTheme] = await Promise.all([
      import("shiki/core"),
      import("shiki/engine/javascript"),
      import("shiki/themes/tokyo-night.mjs"),
      import("shiki/themes/github-light.mjs"),
    ]);
    const h = await core.createHighlighterCore({
      themes: [
        { ...darkTheme.default, colorReplacements: LEGIBLE.dark },
        { ...lightTheme.default, colorReplacements: LEGIBLE.light },
      ],
      langs: [],
      engine: engine.createJavaScriptRegexEngine(),
    });
    return h as unknown as ShikiHighlighter;
  } catch {
    return null;
  }
}
