import MarkdownIt from "markdown-it";
import { expect, it } from "vitest";
import { renderMarkdown, type MarkdownFrame } from "./markdown-stream";
it("matches full safe Markdown on append, replacement and mode changes", () => {
  const repeat =
    "A representative paragraph with **bold**, 한글, escaped <script> and immutable text. ".repeat(
      12,
    );
  const table = "Header | Value\n--- | ---\nFirst | 1\nSecond | 2";
  const content = [
    repeat,
    "> A blockquote\n>\n> continuation",
    "- First item\n\n- Second item",
    "~~~js\n" + repeat + "\n\n# Code, not heading\n~~~",
    table,
    "# Heading",
    repeat,
    "a\n---",
    "[a]: https://example.invalid",
    "end",
  ].join("\n\n");
  const plain = new MarkdownIt({
    html: false,
    linkify: false,
    typographer: false,
  }).disable(["image", "link", "autolink"]);
  for (const mode of ["conversation", "review"] as const) {
    if (mode === "review") plain.disable(["fence", "code", "backticks"]);
    let frame: MarkdownFrame | undefined;
    for (let i = 0; i < content.length + 37; i += 37) {
      const prefix = content.slice(0, i);
      frame = renderMarkdown(prefix, mode, frame);
      expect(frame.closed.join("") + frame.tail).toBe(plain.render(prefix));
    }
    expect(frame!.closed.length).toBeGreaterThan(0);
    const replaced = renderMarkdown("new <script>bad()</script>", mode, frame);
    expect(replaced.closed.join("") + replaced.tail).toBe(
      plain.render(replaced.source),
    );
  }
});
