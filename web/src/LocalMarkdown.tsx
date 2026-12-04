import { memo, useRef } from "react";
import {
  renderMarkdown,
  type MarkdownFrame,
  type MarkdownMode,
} from "./markdown-stream";
const Segment = memo(function Segment({ html }: { html: string }) {
  return (
    <div
      className="markdown-segment"
      dangerouslySetInnerHTML={{ __html: html }}
    />
  );
});
export const LocalMarkdown = memo(function LocalMarkdown({
  text,
  mode,
}: {
  text: string;
  mode: MarkdownMode;
}) {
  const cache = useRef<MarkdownFrame>(undefined);
  const frame = renderMarkdown(text, mode, cache.current);
  cache.current = frame;
  return (
    <div
      className={
        mode === "review" ? "work-surface-review" : "conversation-markdown"
      }
    >
      {frame.closed.map((html, i) => (
        <Segment key={i} html={html} />
      ))}
      <Segment key="tail" html={frame.tail} />
    </div>
  );
});
