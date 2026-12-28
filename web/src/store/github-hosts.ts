import { useCallback, useSyncExternalStore } from "react";
import { api } from "../lib/api";
import { GITHUB_HOSTS } from "../lib/github-host";
import { createKeyedQuery, type KeyedQuery } from "../lib/keyed-query";
import { streamBus, useAppStore } from "./app-store";

export type GitHubConnection =
  | { host: string; repository: string; registered: boolean; login: boolean; error?: never }
  | { error: string; host?: never; repository?: never; registered?: never; login?: never };

const hosts = createKeyedQuery<string[]>(async (_, signal) => (await api<{ hosts: string[] }>("/api/github/hosts", { signal })).hosts);
export const connections = createKeyedQuery<GitHubConnection>((workspace, signal) =>
  api(`/api/workspaces/${encodeURIComponent(workspace)}/github/connection`, { signal }),
);

function invalidate() {
  hosts.invalidateAll();
  connections.invalidateAll();
}

streamBus.onGitHubHosts(invalidate);
streamBus.onResync(invalidate);
streamBus.onWorkspaceChanged(({ workspace, kinds }) => {
  if (kinds.includes("git") || kinds.includes("github")) connections.invalidate(workspace);
});

function useQuery<T>(query: KeyedQuery<T>, key: string) {
  const enabled = useAppStore((s) => s.features.includes(GITHUB_HOSTS));
  const id = enabled ? key : "";
  const subscribe = useCallback((listener: () => void) => query.subscribe(id, listener), [query, id]);
  return useSyncExternalStore(subscribe, () => query.get(id));
}

export const useGitHubHosts = (active = true) => useQuery(hosts, active ? "hosts" : "");
export const useGitHubConnection = (workspace: string) => useQuery(connections, workspace);
export const reloadGitHubHosts = () => hosts.reload("hosts");

export async function registerGitHubHost(domain: string) {
  const { host } = await api<{ host: string }>("/api/github/hosts", { method: "POST", body: { host: domain.trim() } });
  connections.invalidateAll();
  await reloadGitHubHosts();
  return host;
}

export async function removeGitHubHost(host: string) {
  await api(`/api/github/hosts/${encodeURIComponent(host)}`, { method: "DELETE" });
  connections.invalidateAll();
  await reloadGitHubHosts();
}
