import MarkdownIt from "markdown-it";

const makeParser = () =>
  new MarkdownIt({ html: false, linkify: false, typographer: false }).disable([
    "image",
    "link",
    "autolink",
  ]);
const parsers = {
  conversation: makeParser(),
  review: makeParser().disable(["fence", "code", "backticks"]),
};
export type MarkdownMode = keyof typeof parsers;
export type MarkdownFrame = {
  mode: MarkdownMode;
  source: string;
  offset: number;
  closed: readonly string[];
  tail: string;
};

export function renderMarkdown(
  source: string,
  mode: MarkdownMode,
  previous?: MarkdownFrame,
): MarkdownFrame {
  const keep = previous?.mode === mode && source.startsWith(previous.source);
  const offset = keep ? previous.offset : 0,
    closed = keep ? previous.closed : [];
  const parser = parsers[mode],
    suffix = source.slice(offset),
    env = {};
  const tokens = parser.parse(suffix, env);
  // A later chunk may continue a list, close a fence, or turn the last line
  // into a setext heading. Keep the last two top-level blocks together.
  const starts: number[] = [];
  for (let i = 0; i < tokens.length; i++)
    if (tokens[i].level === 0 && tokens[i].map && tokens[i].nesting !== -1)
      starts.push(i);
  let cut = 0,
    tokenCut = 0;
  if (
    starts.length >= 3 &&
    suffix.length >= 1024 &&
    !suffix.includes("\r") &&
    closed.length < 256
  ) {
    const lines = [0];
    for (
      let at = suffix.indexOf("\n");
      at !== -1;
      at = suffix.indexOf("\n", at + 1)
    )
      lines.push(at + 1);
    for (let i = starts.length - 2; i > 0; i--) {
      const index = starts[i],
        at = lines[tokens[index].map![0]];
      if (at >= 512 && suffix.slice(at - 2, at) === "\n\n") {
        cut = at;
        tokenCut = index;
        break;
      }
    }
  }
  const render = (items: typeof tokens) =>
    parser.renderer.render(items, parser.options, env);
  return {
    source,
    mode,
    offset: offset + cut,
    closed: cut ? [...closed, render(tokens.slice(0, tokenCut))] : closed,
    tail: render(tokens.slice(tokenCut)),
  };
}
