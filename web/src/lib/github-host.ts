export const GITHUB_HOSTS = "github-hosts-v1";
export const PUBLIC_GITHUB = "github.com";

/** Stored public repositories remain owner/repo. Enterprise keys include the web domain. */
export function githubHost(repository?: string): string {
  const parts = repository?.split("/");
  return parts?.length === 3 ? parts[0] : PUBLIC_GITHUB;
}

/** The server checks this against the live origin before acting on an Enterprise PR. */
export function pullTarget(repository?: string): string {
  return repository && githubHost(repository) !== PUBLIC_GITHUB ? `?repository=${encodeURIComponent(repository)}` : "";
}

export function githubLoginCommand(host: string): string {
  return host === PUBLIC_GITHUB ? "gh auth login" : `gh auth login --hostname ${host}`;
}
