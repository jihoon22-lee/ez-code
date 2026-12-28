import { useCallback, useEffect, useRef, useState } from "react";
import { CircleDot, GitPullRequest, Plus, RefreshCw } from "lucide-react";
import { api, ApiError } from "../../lib/api";
import { latestRequests } from "../../lib/latest-request";
import { GITHUB_HOSTS, githubHost, PUBLIC_GITHUB } from "../../lib/github-host";
import { connections, useGitHubConnection } from "../../store/github-hosts";
import { RegisterOrigin } from "../settings/ProjectGitHub";
import { cn } from "../../lib/utils";
import { useAppStore } from "../../store/app-store";
import { useUI } from "../../store/ui-store";
import { useWork } from "../../store/work";
import { Badge, Button } from "../../ui/primitives";
import { Trouble } from "../work/detail-parts";
import { taskWithItem, type GitHubItem, type GitHubKind } from "./github-item";
import { GitHubItemView } from "./GitHubItemView";

const KINDS = [
  { kind: "pulls", name: "PR", icon: GitPullRequest },
  { kind: "issues", name: "이슈", icon: CircleDot },
] as const;

type Props = { workspaceId: string; projectId: string; mobile?: boolean };
type Page = { items: GitHubItem[]; nextPage?: number };

export function GitHubPanel(props: Props) {
  const { workspaceId, projectId } = props;
  const supported = useAppStore((s) => s.features.includes(GITHUB_HOSTS));
  const project = useAppStore((s) => s.projects.find((p) => p.id === projectId));
  const { data, error } = useGitHubConnection(workspaceId);
  if (supported) {
    if (error || data?.error) {
      return <div className="p-3"><Trouble text={data?.error || "GitHub 저장소를 확인하지 못했습니다."} action="다시 시도" onAction={() => void connections.reload(workspaceId)} /></div>;
    }
    if (!data?.repository) return <p role="status" className="p-3 text-[12px] text-dim">저장소 확인 중…</p>;
    if (!data.registered) return <div className="p-3"><RegisterOrigin key={data.host} host={data.host} /></div>;
  }
  const allowed = Boolean(project?.githubLogin && (!supported || (project.githubLoginHost || PUBLIC_GITHUB) === data?.host));
  // No list, authentication choice or selected PR survives a change of origin.
  return <GitHubList key={`${workspaceId} ${data?.repository} ${allowed}`} {...props} repository={data?.repository} allowed={allowed} />;
}

function GitHubList({ workspaceId, projectId, mobile, repository, allowed }: Props & { repository?: string; allowed: boolean }) {
  const [kind, setKind] = useState<GitHubKind>("pulls");
  const [chosen, setChosen] = useState<boolean>();
  const useLogin = chosen ?? allowed;
  const [items, setItems] = useState<GitHubItem[]>([]);
  const [nextPage, setNextPage] = useState<number>();
  const [retry, setRetry] = useState(1);
  const [selected, setSelected] = useState<GitHubItem | null>(null);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState("");
  const tasks = useWork((s) => s.tasks);
  const making = useUI((s) => s.flowDialog?.kind === "pull");
  const listRequests = useRef(latestRequests()).current;

  const load = useCallback(async (start = 1) => {
    if (!workspaceId) return;
    const request = listRequests.begin();
    setLoading(true);
    setError("");
    let page = start;
    try {
      // /issues includes PRs. Look past an empty page, but leave further
      // reads up to the user instead of walking an entire large repository.
      for (;;) {
        const res = await api<Page>(`/api/workspaces/${encodeURIComponent(workspaceId)}/github/${kind}`, {
          method: "POST",
          body: { useGitHubLogin: useLogin, state: "open", repository, page },
        });
        if (!listRequests.isLatest(request)) return;
        const more = res.nextPage;
        if (!res.items.length && more && page === start) {
          page = more;
          continue;
        }
        setItems((old) => {
          if (start === 1) return res.items;
          const byNumber = new Map(old.map((item) => [item.number, item]));
          for (const item of res.items) byNumber.set(item.number, item);
          return [...byNumber.values()];
        });
        setNextPage(more);
        break;
      }
    } catch (err) {
      if (!listRequests.isLatest(request)) return;
      setRetry(page);
      setError(err instanceof ApiError ? err.message : "GitHub 정보를 불러올 수 없습니다.");
      if (start === 1) setItems([]);
    } finally {
      if (listRequests.isLatest(request)) setLoading(false);
    }
  }, [workspaceId, repository, kind, useLogin, listRequests]);

  useEffect(() => {
    if (!making) void load();
    return () => { listRequests.begin(); };
  }, [load, making, listRequests]);

  function reset() {
    setItems([]);
    setNextPage(undefined);
    setSelected(null);
    setLoading(true);
  }

  const pick = (next: GitHubKind) => {
    if (next === kind) return;
    reset();
    setKind(next);
  };

  async function refresh() {
    if (repository) {
      await connections.reload(workspaceId);
      const current = connections.get(workspaceId);
      if (current.error || current.data?.repository !== repository || !current.data.registered) return;
    }
    await load();
  }

  return (
    <div className="flex flex-col h-full min-h-0">
      {!(mobile && selected) && (
        <div className="px-2.5 py-2 border-b border-border space-y-2 shrink-0">
          <div className="flex items-center justify-between gap-2">
            <div className="inline-flex rounded-md border border-border bg-bg p-0.5 text-[12px]">
              {KINDS.map(({ kind: k, name, icon: Icon }) => (
                <button
                  key={k}
                  type="button"
                  aria-pressed={kind === k}
                  onClick={() => pick(k)}
                  className={cn("touch-hit px-2.5 py-0.5 rounded inline-flex items-center gap-1 cursor-pointer", kind === k ? "bg-panel2 text-text font-medium" : "text-dim")}
                >
                  <Icon size={12} aria-hidden /> {name}
                </button>
              ))}
            </div>
            <div className="flex items-center gap-1">
              {kind === "pulls" && (
                <Button size="xs" variant="ghost" className="touch-hit" onClick={() => useUI.getState().setFlowDialog({ kind: "pull", workspace: workspaceId })}>
                  <Plus size={12} aria-hidden /> PR 만들기
                </Button>
              )}
              <Button size="xs" variant="ghost" className="touch-hit" aria-label="새로고침" title="새로고침" onClick={() => void refresh()} disabled={loading}>
                <RefreshCw size={12} aria-hidden className={loading ? "animate-spin motion-reduce:animate-none" : ""} />
              </Button>
            </div>
          </div>
          {repository && <div className="font-mono break-all text-[12px] text-text">{githubHost(repository) === PUBLIC_GITHUB && PUBLIC_GITHUB + "/"}{repository}</div>}
          <label className="flex items-center gap-1.5 text-[12px] text-dim cursor-pointer">
            <input type="checkbox" checked={useLogin} onChange={(e) => { reset(); setChosen(e.target.checked); }} className="accent-accent" />
            <span>이 목록에 GitHub CLI(gh) 로그인 사용</span>
          </label>
        </div>
      )}

      <div className="flex-1 min-h-0 overflow-y-auto">
        {selected ? (
          <GitHubItemView key={`${kind} ${selected.number}`} workspaceId={workspaceId} projectId={projectId} kind={kind} repository={repository} item={selected} useLogin={useLogin} onBack={() => setSelected(null)} />
        ) : (
          <div className="p-2 space-y-1">
            {error && (
              <div className="p-2">
                <Trouble text={error} action="다시 시도" onAction={() => void (retry === 1 ? refresh() : load(retry))} />
              </div>
            )}
            {items.length === 0 && !error && !nextPage && (
              <div role="status" className="py-8 text-center text-[12px] text-faint">
                {loading ? "GitHub에서 불러오는 중…" : `열린 ${kind === "pulls" ? "PR이" : "이슈가"} 없습니다.`}
              </div>
            )}
            {items.map((item) => {
              const task = taskWithItem(tasks, kind, item);
              return (
                <button
                  key={item.number}
                  type="button"
                  onClick={() => setSelected(item)}
                  className="w-full text-left px-2.5 py-2 rounded-lg hover:bg-panel2 border border-transparent hover:border-border transition-colors cursor-pointer space-y-0.5"
                >
                  <div className="flex items-center gap-1.5 text-[12.5px] font-medium text-text">
                    <span className="font-mono text-accent text-[12px]">#{item.number}</span>
                    <span className="truncate flex-1">{item.title}</span>
                    {task && <Badge>작업 #{task.number}</Badge>}
                  </div>
                  <div className="text-[12px] text-faint">{item.author}</div>
                </button>
              );
            })}
            {nextPage && !error && (
              <div className="py-2 text-center">
                {items.length === 0 && <p className="mb-2 text-[12px] text-dim">여기까지는 PR만 있습니다. 다음 페이지에서 이슈를 더 찾을 수 있습니다.</p>}
                <Button disabled={loading} className="touch-hit" onClick={() => void load(nextPage)}>{loading ? "불러오는 중…" : "더 보기"}</Button>
              </div>
            )}
          </div>
        )}
      </div>
    </div>
  );
}
