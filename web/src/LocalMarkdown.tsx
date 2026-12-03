import { memo } from "react";
import MarkdownIt from "markdown-it";

function localParser() {
  return new MarkdownIt({ html: false, linkify: false, typographer: false })
    .disable(["image", "link", "autolink"]);
}

const conversation = localParser();
const review = localParser().disable(["fence", "code", "backticks"]);

export const LocalMarkdown = memo(function LocalMarkdown({ text, mode }: {
  text: string;
  mode: "conversation" | "review";
}) {
  const parser = mode === "conversation" ? conversation : review;
  // These parsers escape raw HTML, never emit link or image nodes, and use the
  // default escaped code renderer without syntax plugins.
  return <div className={mode === "review" ? "work-surface-review" : "conversation-markdown"}
    dangerouslySetInnerHTML={{ __html: parser.render(text) }} />;
});
