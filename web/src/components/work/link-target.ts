// Existing public targets remain owner/name#12. A server name in a stored
// task is data, never consent to contact that server.
import { PUBLIC_GITHUB } from "../../lib/github-host";

export type RepoItemKind = "issue" | "pr";

const ADDRESS = /^(?:https?:\/\/)?([a-z0-9.-]+)\/([\w-][\w.-]*)\/(\.*[\w-][\w.-]*)\/(issues|pull)\/([1-9]\d{0,9})(?:[/?#].*)?$/i;
const SHORT = /^(?:([a-z0-9.-]+)\/)?([\w-][\w.-]*)\/(\.*[\w-][\w.-]*)#([1-9]\d{0,9})$/i;

function server(value?: string): string | undefined {
  const host = value?.toLowerCase() || PUBLIC_GITHUB;
  if (host === "www.github.com") return PUBLIC_GITHUB;
  if (host.length > 253 || !/\.[a-z][a-z0-9-]*$/.test(host) || host.endsWith(".localhost") || host === "api.github.com") return;
  if (host.split(".").every((part) => /^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$/.test(part))) return host;
}

/** Parse an item returned by the Daemon or typed by a user. Only the latter
 * needs the list of hosts here. Opening a link always checks that list. */
export function readRepoItem(text: string, hosts?: readonly string[]): { kind?: RepoItemKind; target: string } | undefined {
  const match = ADDRESS.exec(text.trim()) ?? SHORT.exec(text.trim());
  if (!match) return;
  const host = server(match[1]);
  if (!host || (host !== PUBLIC_GITHUB && hosts && !hosts.includes(host))) return;
  const target = `${host === PUBLIC_GITHUB ? "" : host + "/"}${match[2]}/${match[3]}#${match[5] ?? match[4]}`;
  if (!match[5]) return { target };
  return { kind: match[4].toLowerCase() === "pull" ? "pr" : "issue", target };
}

export function repoItemAddress(kind: RepoItemKind, target: string, hosts: readonly string[] = []): string | undefined {
  const item = SHORT.exec(target);
  if (!item) return;
  const host = server(item[1]);
  if (!host || (host !== PUBLIC_GITHUB && !hosts.includes(host))) return;
  return `https://${host}/${item[2]}/${item[3]}/${kind === "pr" ? "pull" : "issues"}/${item[4]}`;
}
