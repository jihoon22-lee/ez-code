import { useEffect, useMemo, useRef, useState } from "react";
import { ArrowRight, GitBranch, GitCompareArrows, MessageSquareShare, SearchCode } from "lucide-react";
import { api, ApiError, assertSessionStore } from "../../lib/api";
import { buildNativePromptBody, buildQueueMutation } from "../../lib/contracts";
import { WORKSPACE_PREPARING } from "../../lib/flow";
import { onlineProviders } from "../../lib/session-choice";
import type { Session } from "../../lib/types";
import { cn } from "../../lib/utils";
import { newRequestID } from "../../request-id";
import { useAppStore } from "../../store/app-store";
import { providerOfSessionKey } from "../../store/session-storage";
import { toast } from "../../store/toast-store";
import { useUI, type CollabAction } from "../../store/ui-store";
import { Modal } from "../../ui/dialog";
import { Button, Input, Select } from "../../ui/primitives";


export function CollaborateModal() {
  const sessionKey = useUI((s) => s.collaborateSessionKey);
  const session = useAppStore((s) => (sessionKey ? s.sessionsByKey[sessionKey] : undefined));
  return session ? <Collaboration key={session.key} session={session} /> : null;
}

function Collaboration({ session }: { session: Session }) {
  const setSessionKey = useUI((s) => s.setCollaborateSessionKey);
  const openSession = useUI((s) => s.openSession);
  const setDraft = useUI((s) => s.setDraft);
  const providers = useAppStore((s) => s.providers);
  const generation = useAppStore((s) => s.generation);
  const online = useMemo(() => onlineProviders(providers), [providers]);
  const [action, setAction] = useState<CollabAction>(() => useUI.getState().collaborateAction);
  const [targetProvider, setTargetProvider] = useState(() => online.find((p) => p.id !== session.provider)?.id ?? "");
  const [pickedModel, setTargetModel] = useState("");
  const [branchName, setBranchName] = useState(() => `feat/parallel-${Math.random().toString(36).slice(2, 6)}`);
  const [promptText, setPromptText] = useState("");
  const [busy, setBusy] = useState(false);
  const available = action === "review" ? online.filter((p) => p.capabilities.readOnlyGitReview) : online;
  const provider = available.find((p) => p.id === targetProvider) ?? available[0];
  const targetModel = provider && [pickedModel, provider.defaultModel, provider.models[0]]
    .find((model) => model && provider.models.includes(model));
  const agent = action === "review" && provider?.agents.includes("plan") ? "plan" : provider?.agents[0];
  const ready = Boolean(provider && targetModel && agent);

  // A request already sent can still finish. Closing the dialog must not
  // start the next operation or navigate away from another session.
  const live = useRef(true);
  useEffect(() => {
    live.current = true;
    return () => { live.current = false; };
  }, []);
  const current = () => live.current && useUI.getState().collaborateSessionKey === session.key;
  const worktree = useRef({ branch: "", requestId: "" });

  async function execute(e: React.FormEvent) {
    e.preventDefault();
    if (!provider || !targetModel || !agent || busy || !current()) return;
    const scope = provider.storageScope ?? "";
    const source = session.storageScope ?? "";
    setBusy(true);
    try {
      assertSessionStore(session.key, source);
      let targetWorkspace = session.workspace;

      // Optional: create a dedicated git worktree for parallel work
      if (action === "worktree") {
        const branch = branchName.trim();
        if (!worktree.current.requestId || worktree.current.branch !== branch) {
          worktree.current = { branch, requestId: newRequestID() };
        }
        const wt = await api<{ workspace: string }>(
          `/api/workspaces/${encodeURIComponent(session.workspace)}/managed-worktrees`,
          {
            method: "POST",
            body: {
              requestId: worktree.current.requestId,
              branch: branch || undefined,
            },
          },
        );
        if (!wt.workspace || wt.workspace === session.workspace) throw new Error("새 Worktree의 등록 경로를 확인할 수 없습니다.");
        targetWorkspace = wt.workspace;
      }

      if (!current()) return;
      const titles: Record<CollabAction, string> = {
        review: `[리뷰] ${session.title}`,
        compare: `[비교] ${session.title}`,
        handoff: `[이어가기] ${session.title}`,
        worktree: `[워크트리 ${branchName.trim() || "병렬"}] ${session.title}`,
      };

      assertSessionStore(session.key, source);
      const created = await api<Session>("/api/sessions", {
        sessionStore: scope,
        method: "POST",
        body: {
          project: session.project,
          workspace: targetWorkspace,
          ...(action === "review" ? { reviewSource: session.key } : {}),
          ...(action === "review" && useAppStore.getState().features.includes("session-store-requests-v1")
            ? { reviewSourceStore: source } : {}),
          provider: provider.id,
          model: targetModel,
          agent,
          title: titles[action],
        },
      });
      assertSessionStore(session.key, source);
      if (!current()) return;
      if (!created.key || providerOfSessionKey(created.key) !== provider.id || created.key === session.key ||
          (created.storageScope !== undefined && created.storageScope !== scope) ||
          (action === "review" && !created.readOnlyReview)) {
        throw new Error("협업 세션을 확인할 수 없습니다.");
      }
      assertSessionStore(created.key, scope);
      useAppStore.getState().upsertSession({
        ...created,
        storageScope: scope,
        project: created.project || session.project,
        workspace: created.workspace || targetWorkspace,
        provider: created.provider || provider.id,
        model: created.model || targetModel,
        title: created.title || titles[action],
        status: created.status || "idle",
        updated: created.updated || Date.now(),
      });

      let lastUserMsg = "";
      let recentSummary = "";
      if ((action === "compare" || action === "handoff") && !promptText.trim()) {
        try {
          const detail = await api<{ messages?: { role: string; text: string }[] }>(
            `/api/sessions/${encodeURIComponent(session.key)}`,
            { sessionStore: source },
          );
          const msgs = detail.messages ?? [];
          lastUserMsg = [...msgs].reverse().find((m) => m.role === "user")?.text?.trim() ?? "";
          recentSummary = msgs
            .slice(-4)
            .filter((m) => m.role === "user" || m.role === "assistant")
            .map((m) => `${m.role === "user" ? "사용자" : "에이전트"}: ${m.text.slice(0, 350)}`)
            .join("\n\n");
        } catch (err) {
          if (err instanceof ApiError && err.code === "session-store-changed") throw err;
        }
      }

      const defaultPrompt: Record<CollabAction, string> = {
        review: "현재 워크스페이스의 Git 변경 사항을 읽기 전용으로 꼼꼼히 리뷰해줘. 버그, 회귀 위험, 보안 및 설계 개선점을 우선순위별로 정리해줘.",
        compare: lastUserMsg || "원래 세션과 동일한 주제로 대안적 해법과 트레이드오프를 비교해줘.",
        handoff: recentSummary
          ? `"${session.title}" 세션에서 진행하던 작업을 이어받아 마무리해줘.\n\n[최근 대화 맥락]\n${recentSummary}\n\n먼저 현재 워크스페이스 상태와 변경 내역을 확인해줘.`
          : `"${session.title}" 세션에서 진행하던 작업을 이어받아 마무리해줘. 먼저 현재 워크스페이스 상태와 변경 내역을 확인해줘.`,
        worktree: "이 독립 Git 워크트리에서 요청한 변경 작업을 안전하게 진행하고 테스트까지 검증해줘.",
      };

      if (!current()) return;
      assertSessionStore(session.key, source);
      assertSessionStore(created.key, scope);
      const messageToSend = promptText.trim() || defaultPrompt[action];
      if (action === "review" || promptText.trim() || (action === "compare" && Boolean(lastUserMsg))) {
        const target = { project: session.project, workspace: targetWorkspace };
        await api(`/api/sessions/${encodeURIComponent(created.key)}/prompt`, {
          method: "POST",
          // Nothing here reads the receipt afterwards: giving up early would
          // show a failure for a prompt the Daemon still delivers, and a
          // second try would open a second session.
          timeoutMs: false,
          sessionStore: scope,
          body: buildNativePromptBody({
            text: messageToSend,
            requestId: newRequestID(),
            session: target,
            epoch: provider.epoch,
            generation,
          }),
        }).catch((err) => {
          if (!(err instanceof ApiError && err.code === WORKSPACE_PREPARING)) throw err;
          if (!current()) return;
          assertSessionStore(session.key, source);
          assertSessionStore(created.key, scope);
          // The new Worktree is prepared first; the prompt waits for that.
          return api(`/api/sessions/${encodeURIComponent(created.key)}/queue`, {
            method: "POST",
            sessionStore: scope,
            body: buildQueueMutation({ id: newRequestID(), session: target, epoch: provider.epoch, generation, action: "add", text: messageToSend }),
          });
        });
      } else {
        setDraft(created.key, messageToSend);
      }

      if (!current()) return;
      assertSessionStore(created.key, scope);
      setSessionKey(null);
      // Auto-open side-by-side split view for Compare & Git Review on desktop!
      if ((action === "compare" || action === "review") && window.innerWidth >= 768) {
        openSession(created.key, "other");
      } else {
        openSession(created.key);
      }
      toast(`${provider.name}에서 협업 세션을 열었습니다`, "success");
    } catch (err) {
      if (current()) toast("협업 세션 실행 실패", "error", err instanceof ApiError ? err.message : undefined);
    } finally {
      setBusy(false);
    }
  }

  const actions: { id: CollabAction; label: string; desc: string; icon: React.ReactNode }[] = [
    { id: "review", label: "Git 변경 리뷰", desc: "도구 실행을 차단하고 현재 Git diff를 전달", icon: <SearchCode size={14} /> },
    { id: "compare", label: "같은 질문 비교", desc: "다른 모델에 같은 질문을 보내 비교", icon: <GitCompareArrows size={14} /> },
    { id: "handoff", label: "세션 이어가기", desc: "다른 Provider로 작업을 인계", icon: <MessageSquareShare size={14} /> },
    { id: "worktree", label: "워크트리 병렬 작업", desc: "별도 브랜치 Worktree에서 독립 실행", icon: <GitBranch size={14} /> },
  ];

  return (
    <Modal
      open
      onOpenChange={(o) => { if (!o) setSessionKey(null); }}
      title="다른 Provider와 협업"
      description="두 OpenCode V2 바이너리 간 1클릭 리뷰·비교·이어가기·병렬 실행을 시작합니다."
      className="max-w-lg"
    >
      <form onSubmit={execute} className="space-y-4">
        <div className="grid grid-cols-2 gap-2">
          {actions.map((a) => (
            <button
              key={a.id}
              type="button"
              disabled={busy}
              onClick={() => setAction(a.id)}
              className={cn(
                "text-left p-2.5 rounded-lg border transition-colors cursor-pointer space-y-1",
                action === a.id
                  ? "bg-accent/14 border-accent text-text"
                  : "bg-panel2/50 border-border hover:border-border2 text-dim",
              )}
            >
              <div className="flex items-center gap-1.5 text-[12.5px] font-semibold text-text">
                <span className={action === a.id ? "text-accent" : "text-faint"}>{a.icon}</span>
                <span>{a.label}</span>
              </div>
              <div className="text-[12px] text-dim">{a.desc}</div>
            </button>
          ))}
        </div>

        <div className="grid grid-cols-1 sm:grid-cols-2 gap-2.5">
          <div className="space-y-1">
            <label className="text-[12px] font-medium text-dim">대상 Provider</label>
            <Select aria-label="대상 Provider" disabled={busy} value={provider?.id ?? ""} onChange={(e) => setTargetProvider(e.target.value)} className="w-full">
              {available.length === 0 && <option value="">사용 가능한 OpenCode 없음</option>}
              {available.map((p) => (
                <option key={p.id} value={p.id}>
                  {p.name} ({p.version}){p.id === session.provider ? " · 현재" : ""}
                </option>
              ))}
            </Select>
          </div>
          <div className="space-y-1">
            <label className="text-[12px] font-medium text-dim">대상 모델</label>
            <Select aria-label="대상 모델" disabled={busy} value={targetModel ?? ""} onChange={(e) => setTargetModel(e.target.value)} className="w-full font-mono">
              {(provider?.models ?? []).map((m) => (
                <option key={m} value={m}>{m}</option>
              ))}
            </Select>
          </div>
        </div>

        {action === "worktree" && (
          <div className="space-y-1">
            <label className="text-[12px] font-medium text-dim">새 Worktree 브랜치 이름</label>
            <Input aria-label="새 Worktree 브랜치 이름" disabled={busy} value={branchName} onChange={(e) => setBranchName(e.target.value)} className="font-mono" placeholder="feat/my-experiment" />
          </div>
        )}

        <div className="space-y-1">
          <label className="text-[12px] font-medium text-dim">전달할 지시 (선택)</label>
          <textarea
            rows={3}
            aria-label="전달할 지시"
            disabled={busy}
            value={promptText}
            onChange={(e) => setPromptText(e.target.value)}
            placeholder="비워두면 선택한 협업 유형에 맞는 기본 프롬프트를 사용합니다."
            className="w-full rounded-md bg-bg border border-border px-2.5 py-2 text-[12.5px] text-text placeholder:text-faint focus:border-accent outline-none resize-none"
          />
        </div>

        <div className="flex justify-end gap-2">
          <Button variant="ghost" onClick={() => setSessionKey(null)}>취소</Button>
          <Button type="submit" variant="primary" disabled={busy || !ready}>
            <span>{busy ? "실행 중…" : "협업 시작"}</span>
            <ArrowRight size={13} />
          </Button>
        </div>
      </form>
    </Modal>
  );
}
