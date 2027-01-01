// What the repository brings along and the user trusted, and how that is taken back.
import { useState } from "react";
import { api, ApiError } from "../../lib/api";
import type { TrustQuestion } from "../../lib/project-trust";
import { CLAUDE_CODE } from "../../lib/provider-protocols";
import type { Project } from "../../lib/types";
import { useAppStore } from "../../store/app-store";
import { toast } from "../../store/toast-store";
import { DialogActions, Modal } from "../../ui/dialog";
import { FormError } from "../../ui/form";
import { Button } from "../../ui/primitives";
import { Group, Row } from "./SettingsFrame";

const PARTS: Record<TrustQuestion, { title: string; detail: string }> = {
  repository: { title: "에이전트 설정", detail: "플러그인, MCP 서버, 권한 규칙을 신뢰합니다." },
  claude: { title: "Claude Code 설정", detail: "Hook, MCP 서버, 권한 규칙, 에이전트와 스킬을 신뢰합니다." },
};

export function RepositoryTrust({ project }: { project: Project }) {
  // What it says stays while the dialog closes.
  const [kind, setKind] = useState<TrustQuestion>("repository");
  const [open, setOpen] = useState(false);
  const trusted = (["repository", "claude"] as const).filter((k) => (k === "claude" ? project.configTrustClaude : project.configTrusted));
  if (trusted.length === 0 && !open) return null;
  return (
    <Group title="저장소에 든 것" data-project-trust="trusted">
      {trusted.map((k) => (
        <Row key={k} title={PARTS[k].title} detail={PARTS[k].detail}>
          <Button size="24" className="touch-hit ml-auto" aria-label={`${PARTS[k].title} 신뢰 철회`} onClick={() => { setKind(k); setOpen(true); }}>
            신뢰 철회…
          </Button>
        </Row>
      ))}
      {open && <Withdrawal project={project} kind={kind} onClose={() => setOpen(false)} />}
    </Group>
  );
}

function Withdrawal({ project, kind, onClose }: { project: Project; kind: TrustQuestion; onClose: () => void }) {
  const providers = useAppStore((s) => s.providers);
  const [busy, setBusy] = useState(false);
  const [failure, setFailure] = useState("");
  const { title } = PARTS[kind];
  const external = kind === "repository"
    ? providers.filter((p) => p.lifecycle === "running" && p.management === "external" && p.protocol !== CLAUDE_CODE && p.enableProjectConfig !== false)
      .map((p) => p.name)
    : [];

  async function withdraw() {
    if (busy) return;
    setBusy(true);
    setFailure("");
    try {
      const saved = await api<Project>(`/api/projects/${encodeURIComponent(project.id)}/config-trust/${kind}`, { method: "DELETE" });
      if (saved?.id !== project.id || (kind === "repository" ? saved.configTrusted !== false : saved.configTrustClaude)) {
        setFailure("신뢰가 철회됐는지 확인하지 못했습니다. 등록 상태를 다시 확인하세요.");
        return;
      }
      useAppStore.setState((s) => ({ projects: s.projects.map((p) => (p.id === saved.id ? saved : p)) }));
      toast(`${project.name}의 ${title} 신뢰를 철회했습니다`, "success");
      onClose();
    } catch (err) {
      setFailure(err instanceof ApiError ? err.message : "설정 사용 상태를 확인하지 못했습니다.");
    } finally {
      setBusy(false);
    }
  }

  return (
    <Modal
      open
      onOpenChange={(next) => { if (!next && !busy) onClose(); }}
      title={`${title}의 신뢰를 철회할까요?`}
      // The button that asked is gone with the trust. What comes instead stands at the top of the part.
      returnFocus={(was) => was ?? document.querySelector<HTMLElement>("[data-settings] h1")}
    >
      <div data-project-trust="withdraw" className="space-y-3 text-13 leading-relaxed text-text break-keep [overflow-wrap:anywhere]">
        <p>이 설정을 읽는 Provider는 이 프로젝트와 그 아래 경로에서 다시 신뢰하기 전까지 세션을 실행할 수 없습니다.</p>
        <p>프로젝트 등록, 대화, 작업과 다른 프로젝트를 쓰도록 한 허락은 남습니다. 실행 중인 것은 멈추지 않습니다.</p>
        {external.length > 0 && (
          <p className="text-warning">외부에서 관리하는 {external.join(", ")}의 설정 사용이 끝났는지 확인하려면 실행이 끝난 뒤 Provider 관리에서 해당 Provider를 중지하세요.</p>
        )}
        <FormError>{failure}</FormError>
        <DialogActions>
          <Button size="32" variant="ghost" className="touch-hit" disabled={busy} onClick={onClose}>취소</Button>
          <Button size="32" variant="danger" className="touch-hit" disabled={busy} onClick={() => void withdraw()}>{busy ? "사용 상태 확인 중…" : "신뢰 철회"}</Button>
        </DialogActions>
      </div>
    </Modal>
  );
}
