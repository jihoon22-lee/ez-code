import type { AttentionItem } from "../../lib/types";
import { useT } from "../../lib/use-t";
import { cn } from "../../lib/utils";

/** Beyond this the text of a request scrolls in a box of its own, with the buttons in reach. */
const LONG_LINES = 24;

/** The text as it is, with the lines a change adds and removes in their colours. */
function ChangedLines({ text }: { text: string }) {
  return text.split("\n").map((line, i) => {
    const sign = /^\s+([+-])(?!\1\1)/.exec(line)?.[1];
    return (
      <span key={i} className={sign === "+" ? "text-success" : sign === "-" ? "text-danger" : undefined}>
        {i > 0 && "\n"}
        {line}
      </span>
    );
  });
}

/**
 * What a request is about, in the words of its Provider. Each part stands on
 * its own: run together, a second command would read as part of the first.
 */
export function RequestText({ parts, prose }: {
  parts: string[];
  /** A sentence, not commands, paths and changes. */
  prose?: boolean;
}) {
  const { t } = useT();
  const text = parts.join("\n");
  const lines = text.split("\n").length;
  const long = lines > LONG_LINES || text.length > LONG_LINES * 80;
  if (!text) return null;
  return (
    <div>
      <div
        // A keyboard can scroll it too.
        tabIndex={long ? 0 : undefined}
        role={long ? "region" : undefined}
        aria-label={long ? t("approval.text") : undefined}
        className={cn(
          "text-text leading-relaxed whitespace-pre-wrap [overflow-wrap:anywhere] space-y-1",
          long ? "text-12" : "text-13",
          !prose && "font-mono",
          long && "max-h-[45dvh] overflow-y-auto overscroll-contain rounded-md border border-border bg-code-bg px-2.5 py-2",
        )}
      >
        {parts.map((part, i) => <div key={i}>{prose ? part : <ChangedLines text={part} />}</div>)}
      </div>
      {long && <div className="mt-1 text-12 text-dim">{t("approval.long", { count: lines })}</div>}
    </div>
  );
}

/** Whether a folder, as OpenCode asks for it, is the given one or that of the given file. */
function isPlaceOf(pattern: string, path: string): boolean {
  const folder = pattern.replace(/\/\*$/, "");
  return pattern !== folder && (path === folder || path.slice(0, path.lastIndexOf("/")) === folder);
}

/**
 * What a permission is asked for: what its CLI wrote about it or is about to
 * do, and all that it asks for besides. Only what stands there already is left
 * out: in a line of its own, as a part of the command, or as the folder of the file.
 */
export function RequestDetails({ item: { title, prompt = "", called, resources } }: {
  item: Pick<AttentionItem, "title" | "prompt" | "called" | "resources">;
}) {
  const { t } = useT();
  const lines = `\n${prompt}\n`;
  const told = (r: string) => lines.includes(`\n${r}\n`) || lines.includes(`: ${r}\n`);
  const done = (r: string) => called !== undefined &&
    (title === "shell" ? called.input.includes(r) : isPlaceOf(r, called.dir ?? "") || called.tool !== "shell" && isPlaceOf(r, called.input));
  return (
    <RequestText
      // A question an extension asks in one line, with nothing beside it.
      prose={!called && !resources?.length && !prompt.includes("\n")}
      parts={[
        prompt,
        called?.input ?? "",
        called?.dir ? t("approval.startsIn", { folder: called.dir }) : "",
        ...(resources ?? []).filter((r) => !told(r) && !done(r)),
      ].filter(Boolean)}
    />
  );
}
