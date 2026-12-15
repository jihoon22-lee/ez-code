// What a paste into the composer does. A clipboard from Office, a spreadsheet
// or a rich web page holds the text and an image of it: the text must still
// reach the composer, so the browser's insertion is blocked only when there
// is no text to insert. A file copied in a file manager also carries text,
// but only a reference to the file itself (its name in macOS Finder, its path
// or file:// URI on GNOME, and on Nautilus 3.30–3.36 the URIs after the lines
// "x-special/nautilus-clipboard" and "copy" or "cut"): that text is not
// inserted either. A read-only review takes no files, so it never blocks the
// paste at all.

export interface PasteInput {
  /** Names of the files on the clipboard. */
  files: string[];
  /** The clipboard's text/plain. */
  text: string;
  readOnly: boolean;
}

export function pasteDecision(input: PasteInput): { attach: boolean; preventDefault: boolean } {
  if (input.readOnly || input.files.length === 0) return { attach: false, preventDefault: false };
  return { attach: true, preventDefault: onlyNamesFiles(input.text, input.files) };
}

// An absolute path: "/…", "~/…" or a Windows drive path ("C:\…", "C:/…").
const ABSOLUTE_PATH = /^(\/|~\/|[A-Za-z]:[\\/])/;

// The first two lines of the text Nautilus 3.30–3.36 offers for copied files
// (convert_file_list_to_string() in nautilus-clipboard.c); file URIs follow.
const NAUTILUS_MARKER = "x-special/nautilus-clipboard";

/** True when every non-empty line of text only names one of the pasted files. */
function onlyNamesFiles(text: string, files: string[]): boolean {
  const names = new Set(files);
  let lines = text.split(/\r\n?|\n/);
  if (lines[0] === NAUTILUS_MARKER && (lines[1] === "copy" || lines[1] === "cut")) lines = lines.slice(2);
  return lines
    .map((line) => line.trim())
    .filter((line) => line !== "")
    .every((line) => {
      if (names.has(line)) return true;
      if (/^file:\/\//i.test(line)) return true;
      if (!ABSOLUTE_PATH.test(line)) return false;
      const last = line.split(/[\\/]/).pop() ?? "";
      return names.has(last);
    });
}
