import { useState } from "react";
import { Plus } from "lucide-react";
import { api, ApiError } from "../../lib/api";
import { PUBLIC_GITHUB } from "../../lib/github-host";
import type { Project } from "../../lib/types";
import { connections, registerGitHubHost, useGitHubConnection } from "../../store/github-hosts";
import { workspaceFlow } from "../../store/flow";
import { FormError } from "../../ui/form";
import { Button } from "../../ui/primitives";
import { Group, Row, SwitchRow, UnreadRow } from "./SettingsFrame";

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
    <div className="space-y-2 text-12 text-dim">
      <p className="break-keep [overflow-wrap:anywhere]">origin의 <strong className="text-text font-mono">{host}</strong>이 GitHub Enterprise 서버라면 ez-code에 등록하세요. 이 서버의 다른 저장소에서도 사용할 수 있습니다.</p>
      <Button size="32" disabled={busy} className="touch-hit" onClick={() => void register()}>
        <Plus size={13} aria-hidden /> {busy ? "등록 중…" : "GitHub 서버 등록"}
      </Button>
      {error && <p role="alert" className="text-danger">{error}</p>}
    </div>
  );
}

/** Manual reads in the GitHub panel do not opt a project into the watch. */
export function ProjectGitHub({ project }: { project: Project }) {
  const workspace = project.workspaces.find((w) => w.directory === project.directory)?.id ?? project.workspaces[0]?.id ?? "";
  const { data, error, loading = false } = useGitHubConnection(workspace);
  const [problem, setProblem] = useState("");
  const [busy, setBusy] = useState(false);
  const enabled = Boolean(project.githubLogin);
  const bound = project.githubLoginHost || PUBLIC_GITHUB;
  const ready = data?.host && data.registered ? data.host : "";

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

  const again = <Button size="24" className="touch-hit ml-auto" disabled={loading} onClick={() => void connections.reload(workspace)}>다시 확인</Button>;
  return (
    <Group title="PR·CI 자동 조회">
      {error ? (
        <UnreadRow text="origin을 확인하지 못했습니다." busy={loading} onRetry={() => void connections.reload(workspace)} />
      ) : !data ? (
        <Row detail={workspace ? "origin을 확인하는 중…" : "등록한 작업 경로가 없습니다."} />
      ) : data.host && !data.registered ? (
        <Row><RegisterOrigin key={data.host} host={data.host} /></Row>
      ) : ready ? (
        <Row title="저장소" detail={<span className="font-mono">{ready === PUBLIC_GITHUB ? `${PUBLIC_GITHUB}/` : ""}{data.repository}</span>} />
      ) : (
        <Row title="연결할 저장소가 없습니다" detail={data.error}>{again}</Row>
      )}
      {(enabled || ready) && (
        <SwitchRow
          checked={enabled}
          disabled={busy || (!enabled && !ready)}
          onChange={(on) => void setLogin(on ? ready : undefined)}
          label="PR과 CI 상태를 자동으로 확인"
          description="대화를 닫아도 이 프로젝트의 PR과 CI 상태를 이 서버의 gh 로그인으로 확인합니다."
        />
      )}
      {enabled && ready && bound !== ready && (
        <Row detail={`지금은 ${bound}에 연결되어 있어, origin이 있는 ${ready}의 상태를 확인하지 않습니다.`}>
          <Button size="24" className="touch-hit ml-auto" disabled={busy} onClick={() => void setLogin(ready)}>{ready}로 바꾸기</Button>
        </Row>
      )}
      {problem && <Row><FormError>{problem}</FormError></Row>}
    </Group>
  );
}
