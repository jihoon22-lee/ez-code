import { useEffect, useMemo, useRef, useState } from "react";
import { ArrowRight, GitBranch, GitCompareArrows, MessageSquareShare, SearchCode } from "lucide-react";
import { api, ApiError, assertSessionStore } from "../../lib/api";
import { checkDelivery, collaborationTitle, deliverFirst, previewOf, type Attempt, type ContextPreview, type Destination } from "../../lib/collaboration";
import { mergeDraft } from "../../lib/draft-merge";
import { blockingTrust } from "../../lib/project-trust";
import { onlineProviders } from "../../lib/session-choice";
import type { Session } from "../../lib/types";
import { cn } from "../../lib/utils";
import { newRequestID } from "../../request-id";
import { useAppStore } from "../../store/app-store";
import { providerOfSessionKey } from "../../store/session-storage";
import { toast } from "../../store/toast-store";
import { useUI, type CollabAction } from "../../store/ui-store";
import { DialogActions, Modal } from "../../ui/dialog";
import { Button, Input, Select } from "../../ui/primitives";
import { Tick } from "../../ui/form";
import { ProjectTrustNotice } from "../ProjectTrust";

interface Opening {
  message: string;
  send: boolean;
  scope: string;
  source: string;
  epoch: string;
  generation: string;
  body: {
    project: string; workspace: string; provider: string; agent: string;
    model: string; title: string; requestId: string; reviewSource?: string; reviewSourceStore?: string;
  };
}

function messageFor(action: CollabAction, instruction: string, context: string) {
  const defaults = {
    review: "이 작업 경로의 Git 변경 사항을 읽기 전용으로 리뷰해 줘. 버그와 회귀 위험을 우선순위별로 정리해 줘.",
    worktree: "이 Git Worktree에서 요청한 변경 작업을 진행하고 테스트를 실행해 줘.",
    compare: "원래 세션과 같은 주제의 대안적 해법을 비교해 줘.",
    handoff: "현재 작업 경로와 변경 내역을 확인하고 진행하던 작업을 이어서 마무리해 줘.",
  };
  if (!context) return instruction || defaults[action];
  const body = action === "compare" ? context : `[최근 대화]\n${context}`;
  if (instruction) return `${body}\n\n[추가 지시]\n${instruction}`;
  return action === "compare" ? body : `${body}\n\n${defaults.handoff}`;
}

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
  const projects = useAppStore((s) => s.projects);
  const untrusted = blockingTrust(
    useAppStore((s) => s.features), projects, projects.find((p) => p.id === session.project),
    action === "worktree" ? undefined : session.workspace, provider, providers,
  );
  const ready = Boolean(provider && targetModel && agent && !untrusted);

  // A request already sent can still finish. Closing the dialog must not
  // start the next operation or navigate away from another session.
  const live = useRef(true);
  useEffect(() => {
    live.current = true;
    return () => { live.current = false; };
  }, []);
  const current = () => live.current && useUI.getState().collaborateSessionKey === session.key;
  const worktree = useRef({ branch: "", requestId: "" });

  const [withContext, setWithContext] = useState(action === "compare");
  const [read, setRead] = useState<{ source: string; result?: ContextPreview; error?: string }>();
  const [refresh, setRefresh] = useState(0);
  const [opening, setOpening] = useState<Opening>();
  const [created, setCreated] = useState<Destination>();
  const [uncertain, setUncertain] = useState<Attempt>();
  const [error, setError] = useState("");
  const held = busy || Boolean(opening);
  const source = session.storageScope ?? "";
  const wantsContext = action === "compare" || action === "handoff";
  const sourceId = JSON.stringify([source, session.key, action, refresh]);
  const selected = read?.source === sourceId ? read : undefined;
  const loaded = !wantsContext || !withContext || Boolean(selected?.result);
  const message = opening?.message ?? messageFor(action, promptText.trim(), withContext ? selected?.result?.text ?? "" : "");

  useEffect(() => {
    if (!wantsContext || !withContext || opening) return;
    const request = new AbortController();
    void api<{ messages?: { role: string; text?: string }[] }>(`/api/sessions/${encodeURIComponent(session.key)}`,
      { signal: request.signal, sessionStore: source }).then((page) => {
      if (request.signal.aborted) return;
      const result = previewOf(page.messages ?? [], action === "compare");
      setRead({ source: sourceId, result });
    }).catch(() => {
      if (!request.signal.aborted) setRead({ source: sourceId, error: "원래 대화를 읽지 못했습니다. 다시 읽거나 대화 포함을 해제하세요." });
    });
    return () => request.abort();
  }, [action, session.key, source, sourceId, wantsContext, withContext, opening]);

  function showDestination(dst: Destination, draft?: string) {
    if (!current()) return;
    assertSessionStore(dst.session.key, dst.scope);
    if (draft) setDraft(dst.session.key, mergeDraft(useUI.getState().drafts[dst.session.key] ?? "", draft));
    setSessionKey(null);
    if ((action === "compare" || action === "review") && window.innerWidth >= 768) openSession(dst.session.key, "other");
    else openSession(dst.session.key);
  }

  async function buildOpening(send: boolean): Promise<Opening | undefined> {
    if (!provider || !targetModel || !agent || !loaded) return;
    const scope = provider.storageScope ?? "";
    let workspace = session.workspace;
    assertSessionStore(session.key, source);
    if (action === "worktree") {
      const branch = branchName.trim();
      if (!worktree.current.requestId || worktree.current.branch !== branch) {
        worktree.current = { branch, requestId: newRequestID() };
      }
      const result = await api<{ workspace: string }>(
        `/api/workspaces/${encodeURIComponent(session.workspace)}/managed-worktrees`,
        { method: "POST", body: { requestId: worktree.current.requestId, branch: branch || undefined } },
      );
      if (!result.workspace || result.workspace === session.workspace) throw new Error("새 Worktree의 등록 경로를 확인할 수 없습니다.");
      workspace = result.workspace;
    }
    if (!current()) return;
    assertSessionStore(session.key, source);
    const titles = { review: "리뷰", compare: "비교", handoff: "이어가기", worktree: `Worktree ${branchName.trim() || "병렬"}` };
    return {
      message, send, scope, source, epoch: provider.epoch, generation,
      body: {
        requestId: newRequestID(), project: session.project, workspace, provider: provider.id, model: targetModel, agent,
        title: collaborationTitle(`[${titles[action]}] `, session.title),
        ...(action === "review" && { reviewSource: session.key, reviewSourceStore: source }),
      },
    };
  }

  async function openTarget(plan: Opening): Promise<Destination | undefined> {
    const { body, scope, source, epoch, generation } = plan;
    assertSessionStore(session.key, source);
    if (session.project !== body.project || (action !== "worktree" && session.workspace !== body.workspace)) {
      throw new Error("원래 세션의 작업 경로가 달라졌습니다.");
    }
    const result = await api<Session>("/api/sessions", { method: "POST", sessionStore: scope, body });
    if (!current()) return;
    assertSessionStore(session.key, source);
    if (!result.key || providerOfSessionKey(result.key) !== body.provider || result.key === session.key ||
        (result.storageScope !== undefined && result.storageScope !== scope) ||
        (result.project && result.project !== body.project) || (result.workspace && result.workspace !== body.workspace) ||
        Boolean(result.readOnlyReview) !== (action === "review")) {
      throw new Error("협업 세션을 확인할 수 없습니다.");
    }
    assertSessionStore(result.key, scope);
    const previous = useAppStore.getState().sessionsByKey[result.key];
    const target = {
      ...result,
      storageScope: scope, project: body.project, workspace: body.workspace, provider: body.provider,
      model: result.model || body.model, title: result.title || body.title, status: result.status || "idle", updated: result.updated || Date.now(),
    };
    if (previous && (previous.project !== target.project || previous.workspace !== target.workspace)) {
      throw new Error("협업 세션의 소속이 변경되었습니다.");
    }
    if (!previous) useAppStore.getState().upsertSession(target);
    return { session: target, scope, epoch, generation };
  }

  async function execute(send: boolean) {
    if (busy || !current()) return;
    setBusy(true);
    setError("");
    try {
      const plan = opening ?? await buildOpening(send);
      if (!plan || !current()) return;
      setOpening(plan);
      const dst = created ?? await openTarget(plan);
      if (!dst || !current()) return;
      setCreated(dst);
      assertSessionStore(session.key, plan.source);
      assertSessionStore(dst.session.key, dst.scope);
      if (!plan.send) {
        showDestination(dst, plan.message);
        return;
      }
      const result = uncertain ? await checkDelivery(dst, uncertain) : await deliverFirst(dst, plan.message, current);
      if (!current()) return;
      if (result.state === "unknown") {
        setUncertain(result.attempt);
        setError("첫 지시의 전송 여부를 확인하지 못했습니다. 확인 중에는 다시 보내지 않습니다.");
      } else if (result.state === "rejected") {
        setUncertain(undefined);
        setError(result.reason);
      } else {
        showDestination(dst);
        toast(result.state === "queued" ? "준비가 끝나면 첫 지시를 전송합니다." : "협업 세션에 첫 지시를 전달했습니다.", "success");
      }
    } catch (err) {
      if (!current()) return;
      const reason = err instanceof Error ? err.message : "처리 결과를 확인하지 못했습니다.";
      if (!created && err instanceof ApiError && [400, 403, 422].includes(err.status)) setOpening(undefined);
      setError(reason);
      toast("협업 요청을 확인하세요", "error", reason);
    } finally {
      setBusy(false);
    }
  }


  const actions: { id: CollabAction; label: string; desc: string; icon: React.ReactNode }[] = [
    { id: "review", label: "Git 변경 리뷰", desc: "도구 실행을 차단하고 현재 Git diff를 전달", icon: <SearchCode size={14} /> },
    { id: "compare", label: "같은 질문 비교", desc: "다른 모델에 같은 질문을 보내 비교", icon: <GitCompareArrows size={14} /> },
    { id: "handoff", label: "세션 이어가기", desc: "다른 Provider로 작업을 인계", icon: <MessageSquareShare size={14} /> },
    { id: "worktree", label: "Worktree 병렬 작업", desc: "별도 브랜치 Worktree에서 독립 실행", icon: <GitBranch size={14} /> },
  ];

  return (
    <Modal
      open
      onOpenChange={(o) => { if (!o) setSessionKey(null); }}
      title="다른 Provider와 협업"
      description="같은 프로젝트에서 새 세션을 엽니다. 전달할 범위와 첫 지시를 확인하세요."
      className="max-w-lg"
    >
      <form onSubmit={(event) => event.preventDefault()} className="space-y-4">
        <div className="grid grid-cols-2 gap-2">
          {actions.map((a) => (
            <button
              key={a.id}
              type="button"
              disabled={held}
              onClick={() => {
                if (action === a.id) return;
                setAction(a.id);
                setWithContext(a.id === "compare");
                setRead(undefined);
                setError("");
              }}
              className={cn(
                "text-left p-2.5 rounded-lg border transition-colors cursor-pointer space-y-1",
                action === a.id
                  ? "bg-accent/14 border-accent text-text"
                  : "bg-panel2/50 border-border hover:border-border2 text-dim",
              )}
            >
              <div className="flex items-center gap-1.5 text-13 font-semibold text-text">
                <span className={action === a.id ? "text-accent" : "text-faint"}>{a.icon}</span>
                <span>{a.label}</span>
              </div>
              <div className="text-12 text-dim">{a.desc}</div>
            </button>
          ))}
        </div>

        <div className="grid grid-cols-1 sm:grid-cols-2 gap-2.5">
          <div className="space-y-1">
            <label className="text-12 font-medium text-dim">대상 Provider</label>
            <Select aria-label="대상 Provider" disabled={held} value={provider?.id ?? ""} onChange={(e) => setTargetProvider(e.target.value)} className="w-full">
              {available.length === 0 && <option value="">사용 가능한 OpenCode 없음</option>}
              {available.map((p) => (
                <option key={p.id} value={p.id}>
                  {p.name} ({p.version}){p.id === session.provider ? " · 현재" : ""}
                </option>
              ))}
            </Select>
          </div>
          <div className="space-y-1">
            <label className="text-12 font-medium text-dim">대상 모델</label>
            <Select aria-label="대상 모델" disabled={held} value={targetModel ?? ""} onChange={(e) => setTargetModel(e.target.value)} className="w-full font-mono">
              {(provider?.models ?? []).map((m) => (
                <option key={m} value={m}>{m}</option>
              ))}
            </Select>
          </div>
        </div>

        {untrusted && <ProjectTrustNotice {...untrusted} />}

        {action === "worktree" && (
          <div className="space-y-1">
            <label className="text-12 font-medium text-dim">새 Worktree 브랜치 이름</label>
            <Input aria-label="새 Worktree 브랜치 이름" disabled={held} value={branchName} onChange={(e) => setBranchName(e.target.value)} className="font-mono" placeholder="feat/my-experiment" />
          </div>
        )}

        {wantsContext && (
          <div className="space-y-1 text-12">
            <Tick checked={withContext} disabled={held} onChange={(on) => { setWithContext(on); setRead(undefined); }}>
              {action === "compare" ? "마지막 사용자 질문 포함" : "최근 메시지 4개 중 사용자·에이전트 대화 포함"}
            </Tick>
            {!withContext ? <p className="text-dim">이전 대화는 전달하지 않습니다.</p> : selected?.error ? (
              <div role="alert">{selected.error} <Button size="24" onClick={() => setRefresh((n) => n + 1)}>다시 읽기</Button></div>
            ) : selected?.result ? (
              <p className="text-dim">
                {selected.result.count ? `대화 ${selected.result.count}개 포함` : "포함할 대화가 없습니다."}
                {action === "handoff" && " 메시지마다 앞 350자까지 전달합니다."}
                {selected.result.short && " 긴 메시지의 뒷부분을 생략했습니다."}
              </p>
            ) : <p role="status">원래 대화를 확인하고 있습니다.</p>}
          </div>
        )}
        <div className="space-y-1">
          <label className="text-12 font-medium text-dim">
            {withContext && selected?.result?.count ? "포함한 대화에 추가할 지시" : "전달할 지시"} (선택)
          </label>
          <textarea rows={2} aria-label="전달할 지시" disabled={held}
            value={promptText} onChange={(e) => setPromptText(e.target.value)}
            placeholder="비우면 아래 미리보기에 표시된 내용을 사용합니다."
            className="w-full rounded-md bg-bg border border-border px-2.5 py-2 text-13 text-text placeholder:text-faint focus:border-accent outline-none resize-none"
          />
        </div>
        {loaded && (
          <div className="space-y-1 text-12">
            <div className="font-medium">첫 지시 미리보기</div>
            <pre data-collaboration-preview className="rounded-md bg-panel2 p-2.5 whitespace-pre-wrap break-all max-h-44 overflow-auto font-sans">{message}</pre>
            {action === "review" && <p className="text-dim">전송할 때 현재 Git 변경 내역도 읽기 전용으로 전달합니다.</p>}
          </div>
        )}
        {error && (
          <div role="alert" className="space-y-1 rounded-md border border-warning/40 bg-warning/5 p-2.5 text-12 break-words">
            {created && <p>협업 세션을 만들었습니다. 같은 세션을 사용합니다.</p>}
            <p>{error}</p>
            {opening && !created && <p>같은 요청 번호로 세션을 확인합니다. 이전 요청이 도착하지 않았다면 한 번만 생성합니다.</p>}
          </div>
        )}
        <DialogActions>
          <Button variant="ghost" onClick={() => setSessionKey(null)}>취소</Button>
          {created && (
            <Button disabled={busy} onClick={() => {
              try { showDestination(created, uncertain ? undefined : message); }
              catch { setError("세션의 저장소가 바뀌었습니다. 세션 목록에서 다시 확인하세요."); }
            }}>{uncertain ? "만든 세션 열기" : "이 세션에서 초안 열기"}</Button>
          )}
          {!opening && <Button disabled={busy || !ready || !loaded} onClick={() => void execute(false)}>초안 열기</Button>}
          <Button variant="primary" disabled={busy || (!opening && (!ready || !loaded))} onClick={() => void execute(true)}>
            <span>{busy ? "실행 중…" : uncertain ? "전송 결과 확인" : created ? "전송 다시 시도" : opening ? "세션 생성 다시 확인" : "지금 전송"}</span>
            <ArrowRight size={13} />
          </Button>
        </DialogActions>
      </form>
    </Modal>
  );
}
