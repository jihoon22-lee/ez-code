// An issue or a pull request, as the user names it and as a task keeps it:
// owner/name#12 (internal/tasks). The app does not ask GitHub about it.

export type RepoItemKind = "issue" | "pr";

const ADDRESS = /^(?:https?:\/\/)?(?:www\.)?github\.com\/([\w.-]+)\/([\w.-]+)\/(issues|pull)\/([1-9]\d*)(?:[/?#].*)?$/i;
const SHORT = /^([\w.-]+)\/([\w.-]+)#([1-9]\d*)$/;

/** `kind` only when the text says it: an address does. */
export function readRepoItem(text: string): { kind?: RepoItemKind; target: string } | undefined {
  const address = ADDRESS.exec(text.trim());
  if (address) return { kind: address[3].toLowerCase() === "pull" ? "pr" : "issue", target: `${address[1]}/${address[2]}#${address[4]}` };
  const short = SHORT.exec(text.trim());
  return short ? { target: short[0] } : undefined;
}

/** Where it can be read; nothing for a target of another form. */
export function repoItemAddress(kind: RepoItemKind, target: string): string | undefined {
  const item = SHORT.exec(target);
  return item ? `https://github.com/${item[1]}/${item[2]}/${kind === "pr" ? "pull" : "issues"}/${item[3]}` : undefined;
}
