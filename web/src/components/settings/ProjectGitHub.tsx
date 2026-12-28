import { useState } from "react";
import { Plus } from "lucide-react";
import { api, ApiError } from "../../lib/api";
import { PUBLIC_GITHUB } from "../../lib/github-host";
import type { Project } from "../../lib/types";
import { connections, registerGitHubHost, useGitHubConnection } from "../../store/github-hosts";
import { workspaceFlow } from "../../store/flow";
import { Button } from "../../ui/primitives";
import { GithubIcon } from "../GithubIcon";
import { Trouble } from "../work/detail-parts";

export function RegisterOrigin({ host }: { host: string }) {
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);
  async function register() {
    setBusy(true);
    setError("");
    try {
      await registerGitHubHost(host);
    } catch (err) {
      setError(err instanceof ApiError ? err.message : "GitHub 서버를 등록하지 못했습니다.");
    } finally {
      setBusy(false);
    }
  }
  return (
    <div className="text-[12px] space-y-2 text-dim">
      <p className="break-words">origin의 <strong className="text-text font-mono">{host}</strong>이 GitHub Enterprise 서버라면 ez-code에 등록하세요. 이 서버의 다른 저장소에서도 사용할 수 있습니다.</p>
      <Button disabled={busy} className="touch-hit" onClick={() => void register()}>
        <Plus size={13} aria-hidden /> {busy ? "등록 중…" : "GitHub 서버 등록"}
      </Button>
      {error && <p role="alert" className="text-danger">{error}</p>}
    </div>
  );
}

/** Manual reads in the GitHub panel do not opt a project into the watch. */
export function ProjectGitHub({ project }: { project: Project }) {
  const workspace = project.workspaces.find((w) => w.directory === project.directory)?.id ?? project.workspaces[0]?.id ?? "";
  const { data, error } = useGitHubConnection(workspace);
  const [problem, setProblem] = useState("");
  const [busy, setBusy] = useState(false);
  const enabled = project.githubLogin;
  const bound = project.githubLoginHost || PUBLIC_GITHUB;
  if (!workspace || (data?.error && !enabled)) return null;

  async function setLogin(host?: string) {
    setBusy(true);
    setProblem("");
    try {
      await api<Project>(`/api/projects/${encodeURIComponent(project.id)}`, {
        method: "PATCH",
        body: host ? { githubLogin: true, githubHost: host } : { githubLogin: false },
      });
      for (const ws of project.workspaces) {
        workspaceFlow.invalidate(ws.id);
        connections.invalidate(ws.id);
      }
    } catch (err) {
      setProblem(err instanceof ApiError ? err.message : "GitHub 연결을 변경하지 못했습니다.");
    } finally {
      setBusy(false);
    }
  }

  return (
    <section className="pt-3 space-y-2 border-t border-border text-[12px] text-dim">
      <h3 className="flex gap-1.5 items-center font-semibold"><GithubIcon size={14} /> GitHub PR·CI 자동 조회</h3>
      {error ? (
        <Trouble text="origin을 확인하지 못했습니다." action="다시 시도" onAction={() => void connections.reload(workspace)} />
      ) : data?.host && !data.registered ? (
        <RegisterOrigin key={data.host} host={data.host} />
      ) : data?.host && (
        <>
          <p className="font-mono break-all text-text">{data.host === PUBLIC_GITHUB ? PUBLIC_GITHUB + "/" : ""}{data.repository}</p>
          <p>켜면 대화 화면을 닫아도 이 프로젝트의 PR과 CI 상태를 해당 서버의 gh 로그인으로 확인합니다.</p>
          {(!enabled || bound !== data.host) && (
            <Button disabled={busy} className="touch-hit" onClick={() => void setLogin(data.host)}>{enabled ? "현재 서버로 전환" : "자동 조회 켜기"}</Button>
          )}
        </>
      )}
      {enabled && (
        <div className="flex items-center gap-2">
          <span className="min-w-0 flex-1 break-words">{bound} {bound === data?.host ? "자동 조회 켜짐" : "연결 대기 중 · origin이 다릅니다"}</span>
          <Button className="touch-hit" disabled={busy} onClick={() => void setLogin()}>자동 조회 끄기</Button>
        </div>
      )}
      {problem && <p role="alert" className="text-danger">{problem}</p>}
    </section>
  );
}
