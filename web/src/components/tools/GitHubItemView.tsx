// One issue or pull request: what it says, and what can be made of it here.
import { useCallback, useEffect, useState } from "react";
import { ArrowLeft, ArrowUpRight, CheckCircle2, ExternalLink, GitBranch, ListPlus, MessageSquarePlus, XCircle } from "lucide-react";
import { api, ApiError, assertSessionStore } from "../../lib/api";
import type { Session } from "../../lib/types";
import { useAppStore } from "../../store/app-store";
import { toast } from "../../store/toast-store";
import { useUI } from "../../store/ui-store";
import { useWork } from "../../store/work";
import { Badge, Button } from "../../ui/primitives";
import { MarkdownChunk } from "../MessageTurn";
import { Trouble } from "../work/detail-parts";
import { quotedItem, taskOfItem, taskWithItem, type GitHubItem, type GitHubKind } from "./github-item";

interface Props {
  workspaceId: string;
  projectId: string;
  repository?: string;
  kind: GitHubKind;
  /** As the list has it, without its text. */
  item: GitHubItem;
  useLogin: boolean;
  onBack: () => void;
}

export function GitHubItemView({ workspaceId, projectId, kind, repository, item: listed, useLogin, onBack }: Props) {
  const { item: read, error, again } = useItem(workspaceId, kind, listed.number, useLogin, repository);
  const item = read ?? listed;
  const task = useWork((s) => taskWithItem(s.tasks, kind, item));
  const [busy, setBusy] = useState(false);

  async function checkout() {
    setBusy(true);
    try {
      const res = await api<{ branch?: string }>(`/api/workspaces/${encodeURIComponent(workspaceId)}/github/pulls/checkout`, { method: "POST", body: { number: item.number, repository } });
      toast(`PR #${item.number} 체크아웃 완료${res.branch ? ` (${res.branch})` : ""}`, "success");
    } catch (err) {
      toast("PR 체크아웃 실패", "error", err instanceof ApiError ? err.message : undefined);
    } finally {
      setBusy(false);
    }
  }

  return (
    <div className="p-3 space-y-3">
      <div className="flex flex-wrap items-center gap-1.5">
        <Button size="xs" variant="ghost" className="touch-hit mr-auto" onClick={onBack}>
          <ArrowLeft size={12} aria-hidden /> 목록
        </Button>
        {kind === "pulls" && (
          <Button size="xs" className="touch-hit" disabled={busy} onClick={() => void checkout()}>
            <GitBranch size={12} aria-hidden /> 체크아웃
          </Button>
        )}
        <Button size="xs" className="touch-hit" disabled={!read} onClick={() => read && void startSession(projectId, workspaceId, kind, read)}>
          <MessageSquarePlus size={12} aria-hidden /> 세션 시작
        </Button>
        {!task && (
          <Button size="xs" variant="primary" className="touch-hit" disabled={!read} onClick={() => read && useUI.getState().setWorkDialog({ kind: "new", project: projectId, draft: taskOfItem(kind, read) })}>
            <ListPlus size={12} aria-hidden /> 작업으로 만들기
          </Button>
        )}
      </div>

      {task && (
        <div className="flex items-center justify-between gap-2 rounded-md border border-border bg-panel2 py-1.5 pl-2.5 pr-1.5 text-[12.5px]">
          <span className="min-w-0 break-words text-dim">
            이미 작업으로 만들었습니다: <span className="text-text">#{task.number} {task.title}</span>
          </span>
          <Button size="xs" className="touch-hit" onClick={() => useUI.getState().openWork(undefined, { kind: "task", project: task.project, id: task.id })}>
            <ArrowUpRight size={12} aria-hidden /> 작업 열기
          </Button>
        </div>
      )}

      <div>
        <div className="text-[12px] font-mono text-faint">
          {repository && <span className="break-all">{repository} </span>}#{item.number} · {item.author}
        </div>
        <h3 className="mt-0.5 break-words text-[14px] font-semibold text-text">{item.title}</h3>
        {item.url && (
          <a href={item.url} target="_blank" rel="noopener noreferrer" data-native-menu="" className="touch-hit mt-1 inline-flex items-center gap-1 text-[12px] text-accent hover:underline">
            GitHub에서 보기 <ExternalLink size={11} aria-hidden />
          </a>
        )}
      </div>

      {item.checksUnavailable && <Trouble text="CI 검사를 읽지 못했습니다." action="다시 시도" onAction={again} />}
      {item.moreChecks && <p className="text-[12px] text-dim">CI 검사 일부만 표시합니다. 전체 검사는 GitHub에서 확인하세요.</p>}
      {item.checks && item.checks.length > 0 && (
        <div className="space-y-1">
          <div className="text-[12px] font-semibold text-faint">CI 검사</div>
          <div className="flex flex-wrap gap-1">
            {item.checks.map((ck, i) => (
              <Badge key={i} className={ck.conclusion === "success" ? "text-success border-success/35" : ck.conclusion === "failure" ? "text-danger border-danger/35" : ""}>
                {ck.conclusion === "success" ? <CheckCircle2 size={10} aria-label="통과" /> : ck.conclusion === "failure" ? <XCircle size={10} aria-label="실패" /> : null}
                {ck.name}
              </Badge>
            ))}
          </div>
        </div>
      )}

      {error ? (
        <Trouble text={`본문을 읽지 못했습니다. ${error}`} action="다시 시도" onAction={again} />
      ) : (
        <div className="rounded-lg border border-border bg-panel2/50 p-3">
          {!read ? (
            <p role="status" className="text-[12.5px] text-dim">본문과 코멘트를 불러오는 중…</p>
          ) : read.body?.trim() ? (
            <Outside text={read.body} workspaceId={workspaceId} />
          ) : (
            <p className="text-[12.5px] text-dim">본문이 없습니다.</p>
          )}
        </div>
      )}

      {item.commentsUnavailable && <Trouble text="코멘트를 읽지 못했습니다." action="다시 시도" onAction={again} />}
      {item.moreComments && <p className="text-[12px] text-dim">코멘트는 처음 20개만 표시합니다. 전체 코멘트는 GitHub에서 확인하세요.</p>}
      {item.comments && item.comments.length > 0 && (
        <div className="space-y-2 pt-2 border-t border-border">
          <div className="text-[12px] font-semibold text-faint">코멘트 ({item.comments.length})</div>
          {item.comments.map((cm, i) => (
            <div key={i} className="rounded-md bg-panel2/40 border border-border p-2.5 space-y-1">
              <div className="font-mono text-[12px] text-accent">{cm.author}</div>
              <Outside text={cm.body} workspaceId={workspaceId} />
            </div>
          ))}
        </div>
      )}
    </div>
  );
}

/**
 * Other people's Markdown: the chat's renderer shows no images, and here no
 * button brings a command of theirs to the terminal. `!` since the button's own
 * rule in theme.css is outside of the layers and would win.
 */
function Outside({ text, workspaceId }: { text: string; workspaceId: string }) {
  return <MarkdownChunk text={text} workspaceId={workspaceId} className="break-words text-[12.5px] [&_[data-run-code]]:hidden!" />;
}

function useItem(workspaceId: string, kind: GitHubKind, number: number, useGitHubLogin: boolean, repository?: string) {
  const [state, setState] = useState<{ item?: GitHubItem; error: string }>({ error: "" });
  const read = useCallback(
    async (signal?: AbortSignal) => {
      setState({ error: "" });
      try {
        const { item } = await api<{ item?: GitHubItem }>(`/api/workspaces/${encodeURIComponent(workspaceId)}/github/${kind}`, { method: "POST", body: { useGitHubLogin, number, repository }, signal });
        if (!signal?.aborted) setState({ item, error: item ? "" : "GitHub 응답을 확인할 수 없습니다." });
      } catch (err) {
        if (!signal?.aborted) setState({ error: err instanceof ApiError ? err.message : "GitHub 정보를 불러올 수 없습니다." });
      }
    },
    [workspaceId, kind, number, useGitHubLogin, repository],
  );
  useEffect(() => {
    const abort = new AbortController();
    void read(abort.signal);
    return () => abort.abort();
  }, [read]);
  return { ...state, again: () => void read() };
}

/** A session with a first message about it that the user can look at and send. */
async function startSession(project: string, workspace: string, kind: GitHubKind, item: GitHubItem) {
  const provider = useAppStore.getState().providers.find((p) => p.lifecycle === "running" && p.health?.api);
  if (!provider) return toast("실행 중인 Provider가 없습니다", "error");
  const what = `${kind === "pulls" ? "PR" : "이슈"} #${item.number}`;
  try {
    const scope = provider.storageScope ?? "";
    const made = await api<Session>("/api/sessions", {
      sessionStore: scope,
      method: "POST",
      body: {
        project,
        workspace,
        provider: provider.id,
        model: provider.defaultModel || provider.models[0] || "",
        agent: provider.agents[0] || "build",
        title: `${what}: ${item.title.slice(0, 40)}`,
      },
    });
    assertSessionStore(made.key, scope);
    useAppStore.getState().upsertSession({
      ...made,
      storageScope: scope,
      project: made.project || project,
      workspace: made.workspace || workspace,
      provider: made.provider || provider.id,
      status: made.status || "idle",
      updated: made.updated || Date.now(),
    });
    const ui = useUI.getState();
    ui.setDraft(made.key, `GitHub ${what}의 내용을 검토하고 해결 방안을 제안해 주세요.\n\n제목: ${item.title}\n\n${quotedItem(kind, item)}`);
    ui.openSession(made.key);
    toast(`#${item.number} 세션을 생성했습니다`, "success");
  } catch (err) {
    toast("세션 생성 실패", "error", err instanceof ApiError ? err.message : undefined);
  }
}
