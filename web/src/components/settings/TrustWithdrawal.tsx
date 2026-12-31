import { useState } from "react";
import { api, ApiError } from "../../lib/api";
import type { Project } from "../../lib/types";
import type { TrustQuestion } from "../../lib/project-trust";
import { useAppStore } from "../../store/app-store";
import { toast } from "../../store/toast-store";
import { Button } from "../../ui/primitives";

export function TrustWithdrawal({ project }: { project: Project }) {
  const providers = useAppStore((s) => s.providers);
  const [kind, choose] = useState<TrustQuestion>();
  const [busy, setBusy] = useState(false);
  const [failure, setFailure] = useState("");
  const label = (which: TrustQuestion) => which === "claude" ? "Claude Code 설정" : "에이전트 설정";
  const choices = (["repository", "claude"] as const).filter((k) => k === "claude" ? project.configTrustClaude : project.configTrusted);
  const external = providers.filter((p) => p.lifecycle === "running" && p.management === "external" &&
    p.protocol !== "claude-code" && p.enableProjectConfig !== false).map((p) => p.name);
  if (!choices.length) return null;

  async function revoke(which: TrustQuestion) {
    if (busy) return;
    setBusy(true);
    setFailure("");
    try {
      const saved = await api<Project>(`/api/projects/${encodeURIComponent(project.id)}/config-trust/${which}`, { method: "DELETE" });
      if (saved?.id !== project.id || (which === "repository" ? saved.configTrusted !== false : saved.configTrustClaude)) {
        setFailure("신뢰가 철회됐는지 확인하지 못했습니다. 등록 상태를 다시 확인하세요.");
        return;
      }
      useAppStore.setState((s) => ({ projects: s.projects.map((p) => p.id === saved.id ? saved : p) }));
      toast(`${project.name}의 ${label(which)} 신뢰를 철회했습니다`, "success");
      choose(undefined);
    } catch (err) {
      setFailure(err instanceof ApiError ? err.message : "설정 사용 상태를 확인하지 못했습니다.");
    } finally {
      setBusy(false);
    }
  }

  return (
    <section className="space-y-2 text-[12px]" data-project-trust="withdraw">
      <div className="font-medium">저장소 설정 신뢰</div>
      <div className="flex gap-2 flex-wrap">
        {choices.map((k) => <Button key={k} size="xs" disabled={busy} aria-expanded={k === kind}
          onClick={() => { setFailure(""); choose(k); }}>{label(k)} 신뢰 철회…</Button>)}
      </div>
      {kind && choices.includes(kind) && (
        <div className="space-y-2 rounded-md bg-panel2 border border-border p-2.5">
          <p>{project.name}의 {label(kind)} 신뢰를 철회합니다. 이 설정을 읽는 Provider는 이 프로젝트와 그 아래 경로에서 다시 신뢰하기 전까지 작업을 시작할 수 없습니다.</p>
          <p className="text-dim">프로젝트 등록, 대화, 작업과 다른 프로젝트를 쓰도록 한 허락은 남습니다. 진행 중인 작업은 중단하지 않습니다.</p>
          {kind === "repository" && external.length > 0 && (
            <p className="text-warning break-words">외부에서 관리하는 {external.join(", ")}의 설정 사용이 끝났는지 확인하려면 작업 종료 후 Provider 관리에서 해당 Provider를 중지하세요.</p>
          )}
          {failure && <p role="alert" className="text-danger break-words">{failure}</p>}
          <div className="flex gap-2">
            <Button size="xs" variant="danger" disabled={busy} onClick={() => void revoke(kind)}>{busy ? "사용 상태 확인 중…" : "신뢰 철회"}</Button>
            <Button size="xs" variant="ghost" disabled={busy} onClick={() => choose(undefined)}>취소</Button>
          </div>
        </div>
      )}
    </section>
  );
}
