// What a paste into the composer does. A clipboard from Office, a spreadsheet
// or a rich web page holds the text and an image of it: the text must still
// reach the composer, so the browser's insertion is blocked only when there
// is no text to insert. A read-only review takes no files, so it never blocks
// the paste at all.

export interface PasteInput {
  /** Files on the clipboard. */
  files: number;
  /** The clipboard's text/plain. */
  text: string;
  readOnly: boolean;
}

export function pasteDecision(input: PasteInput): { attach: boolean; preventDefault: boolean } {
  if (input.readOnly || input.files === 0) return { attach: false, preventDefault: false };
  return { attach: true, preventDefault: input.text === "" };
}
