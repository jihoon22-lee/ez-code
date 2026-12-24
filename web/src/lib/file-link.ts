import type { Project } from "./types";

/** A file that a link in an answer leads to. */
export type FileLink = {
  /** From the folder of the workspace when it is inside, otherwise as it was written. */
  path: string;
  line?: number;
  inside: boolean;
};

// Without a scheme, "handlers[i](event.type)" is no link. A path from the
// folder counts only when it ends like a file of a project.
const RELATIVE = /^(?:[\w@.-]+\/)*[\w@.-]+\.(?:tsx?|jsx?|mjs|cjs|go|py|rs|java|kt|c|cc|cpp|h|hpp|css|scss|html|json|ya?ml|toml|mdx?|sql|sh|bash|zsh|svelte|vue|rb|php|swift|xml|txt)$/i;
const LINE = /(?:#L(\d+)(?:C\d+)?(?:-L?\d+(?:C\d+)?)?|:(\d+)(?::\d+|-\d+)?)$/;

/**
 * Agents point at files with ordinary links: as file:// URLs, with whole paths
 * or from the folder they work in, and with a line behind it. The browser can
 * open none of them. Null is a link of another kind.
 */
export function fileLink(href: string, folder = ""): FileLink | null {
  let path = href.trim();
  const url = /^file:\/\/(?:localhost)?(?=\/)/i.exec(path);
  if (url) path = path.slice(url[0].length);
  try {
    path = decodeURIComponent(path);
  } catch {
    // It has a percent sign of its own.
  }
  const at = LINE.exec(path);
  if (at) path = path.slice(0, at.index);
  const line = at ? Number(at[1] ?? at[2]) : undefined;
  if (/[\0-\x1f]/.test(path) || path.split("/").includes("..")) return null;
  if (!path.startsWith("/")) return !url && RELATIVE.test(path) ? { path: path.replace(/^(?:\.\/)+/, ""), line, inside: folder !== "" } : null;
  if (path.startsWith("//")) return null;
  const root = folder.replace(/\/+$/, "") + "/";
  return folder && path.startsWith(root) && path.length > root.length ? { path: path.slice(root.length), line, inside: true } : { path, line, inside: false };
}

const folders = new WeakMap<readonly Project[], Map<string, string>>();

/** The folder of a workspace. Every text of a conversation asks, so the list is gone through once. */
export function workspaceFolder(projects: readonly Project[], workspace: string): string | undefined {
  let known = folders.get(projects);
  if (!known) folders.set(projects, (known = new Map(projects.flatMap((p) => (p.workspaces ?? []).map((w) => [w.id, w.directory])))));
  return known.get(workspace);
}
