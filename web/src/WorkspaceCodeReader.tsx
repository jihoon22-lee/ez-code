import { useEffect, useRef } from "react";
import { EditorState, RangeSetBuilder } from "@codemirror/state";
import { Decoration, EditorView, lineNumbers } from "@codemirror/view";
import { javascript } from "@codemirror/lang-javascript";
import { json } from "@codemirror/lang-json";
import {
  defaultHighlightStyle,
  syntaxHighlighting,
} from "@codemirror/language";

const theme = EditorView.theme(
  {
    "&": {
      color: "var(--text)",
      backgroundColor: "var(--bg)",
      fontSize: "12px",
    },
    ".cm-scroller": { fontFamily: "var(--mono)" },
    ".cm-gutters": {
      color: "var(--muted)",
      backgroundColor: "var(--side)",
      borderRight: "1px solid var(--border)",
    },
    ".cm-content": { padding: "7px 0", minHeight: "5rem" },
    ".cm-diff-added": { backgroundColor: "var(--selected)" },
    ".cm-diff-deleted": { backgroundColor: "var(--danger-bg)" },
    ".cm-diff-range": { backgroundColor: "var(--panel)", color: "var(--muted)" },
  },
  { dark: true },
);

export function WorkspaceCodeReader({
  text,
  path,
  diff = false,
}: {
  text: string;
  path: string;
  diff?: boolean;
}) {
  const parent = useRef<HTMLDivElement>(null);

  useEffect(() => {
    if (!parent.current) return;
    const extension = /\.(?:[cm]?[jt]s|[jt]sx)$/i.test(path)
      ? javascript({
          typescript: /\.(?:[cm]?ts|tsx)$/i.test(path),
          jsx: /\.[jt]sx$/i.test(path),
        })
      : /\.json$/i.test(path)
        ? json()
        : [];
    const editor = new EditorView({
      parent: parent.current,
      state: EditorState.create({
        doc: text,
        extensions: [
          EditorState.readOnly.of(true),
          EditorView.editable.of(false),
          EditorView.contentAttributes.of({
            "aria-label": diff ? "Git diff" : "파일 내용",
            "aria-readonly": "true",
            tabindex: "0",
          }),
          EditorView.lineWrapping,
          lineNumbers(),
          theme,
          diff ? [] : [extension, syntaxHighlighting(defaultHighlightStyle)],
          ...(diff
            ? [
                EditorView.decorations.compute(["doc"], (state) => {
                  const lines = new RangeSetBuilder<Decoration>();
                  for (let number = 1; number <= state.doc.lines; number++) {
                    const line = state.doc.line(number);
                    const token = line.text[0];
                    const className = line.text.startsWith("@@")
                      ? "cm-diff-range"
                      : token === "+" && !line.text.startsWith("+++")
                        ? "cm-diff-added"
                        : token === "-" && !line.text.startsWith("---")
                          ? "cm-diff-deleted"
                          : "";
                    if (className)
                      lines.add(
                        line.from,
                        line.from,
                        Decoration.line({ class: className }),
                      );
                  }
                  return lines.finish();
                }),
              ]
            : []),
        ],
      }),
    });
    return () => editor.destroy();
  }, [text, path, diff]);

  return <div className="workspace-code" ref={parent} />;
}
