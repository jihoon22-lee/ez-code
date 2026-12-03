import { boundedJSON } from "./bounded-json";
import { useCallback, useEffect, useRef, useState } from "react";
import { api, useStore, type Project, type Session } from "./state";
import type { ConversationEvents } from "./ConversationEvents";
import { Dialog, DialogContent } from "./ui/dialog";
import { FollowUpDialog, ProposalDialog } from "./WorkflowProposal";
import { WorkflowDialog } from "./WorkflowDialog";
import {
  returnPreviewSchema, previewSchema, workflowList, type Preview, type Proposal, type ReturnPreview, type Workflow, type WorkflowTask,
} from "./workflow-contract";
import "./workflow.css";

const statuses: Record<string, string> = {
  pending: "대기", dispatching: "전송 중", running: "실행 중",
  uncertain: "상태 확인 필요", review: "검토 필요", "result-ready": "결과 확인 필요",
  reviewed: "검토 완료", succeeded: "완료", failed: "실패", cancel_requested: "취소 요청됨",
  cancelled: "취소됨", interrupted: "중단됨", blocked: "차단됨",
};
const statusLabel = (status: string) => statuses[status] ?? status;

function ownerLabel(projects: Project[], owner: { project: string; workspace: string }) {
  const project = projects.find(({ id }) => id === owner.project);
  const workspace = project?.workspaces.find(({ id }) => id === owner.workspace);
  return [project?.name ?? owner.project, workspace?.directory ?? owner.workspace].join(" · ");
}

function useWorkflows(events: ConversationEvents, session?: string) {
  const [items, update] = useState<Workflow[]>();
  const [error, setError] = useState("");
  const refresh = useRef<() => void>(() => {});
  useEffect(() => {
    let timeout: ReturnType<typeof setTimeout>;
    let active: AbortController | undefined;
    const load = () => {
      clearTimeout(timeout);
      active?.abort();
      if (document.hidden) return;
      const request = new AbortController();
      active = request;
      const query = session ? "?" + new URLSearchParams({ session }) : "";
      void api("/api/workflows" + query, undefined, request.signal).then((result) => {
        if (request.signal.aborted) return;
        const { workflows } = workflowList.parse(boundedJSON(result));
        update(session ? workflows.filter((workflow) =>
          workflow.source.session === session || workflow.tasks.some((task) => task.session === session),
        ) : workflows);
        setError("");
      }).catch(() => {
        if (!request.signal.aborted) setError("위임 상태를 확인할 수 없습니다.");
      }).finally(() => {
        if (!request.signal.aborted) timeout = setTimeout(load, 12000);
      });
    };
    refresh.current = load;
    load();
    const kinds = ["open", "summary:snapshot", "summary:resync"];
    kinds.forEach((kind) => events.addEventListener(kind, load));
    const workflowChanged = (event: Event) => {
      if (!session) { load(); return; }
      try {
        const row = JSON.parse((event as MessageEvent).data);
        if (row.source === session || row.session === session) load();
      } catch {
        // A later snapshot or refresh will reconcile invalidations.
      }
    };
    events.addEventListener("summary:workflow", workflowChanged);
    document.addEventListener("visibilitychange", load);
    return () => {
      document.removeEventListener("visibilitychange", load);
      kinds.forEach((kind) => events.removeEventListener(kind, load));
      events.removeEventListener("summary:workflow", workflowChanged);
      refresh.current = () => {};
      clearTimeout(timeout);
      active?.abort();
    };
  }, [events, session]);
  return { items, error, refresh: useCallback(() => refresh.current(), []) };
}

export function SessionWorkflows({ session, events, openSession }: {
  session: Session; events: ConversationEvents; openSession: (key: string) => void;
}) {
  const projects = useStore((state) => state.projects);
  const providers = useStore((state) => state.providers);
  const [editing, setEditing] = useState(false);
  const [open, setOpen] = useState(false);
  const trigger = useRef<HTMLButtonElement | null>(null);
  const refresh = useRef<(() => void) | undefined>(undefined);
  const registerRefresh = useCallback((callback: () => void) => { refresh.current = callback; }, []);
  return <div className="workflow-entry">
    <button className="attention-session-link" type="button" aria-expanded={open} onClick={() => setOpen(!open)}>위임 내역</button>
    <button className="attention-session-link" type="button" aria-haspopup="dialog" ref={trigger} onClick={() => setEditing(true)}>워크플로 위임</button>
    {open && <div className="workflow-panel">
      <WorkflowList key={session.key} events={events} scope={session.key} projects={projects} openSession={openSession}
        registerRefresh={registerRefresh} />
    </div>}
    {editing && <WorkflowDialog source={session} projects={projects} providers={providers}
      close={() => setEditing(false)} refresh={() => { setOpen(true); refresh.current?.(); }} returnFocus={() => trigger.current?.focus()} />}
  </div>;
}

export function WorkflowList({ events, projects, scope, openSession, registerRefresh }: {
  events: ConversationEvents; projects: Project[]; scope?: string; openSession: (key: string) => void;
  registerRefresh?: (callback: () => void) => void;
}) {
  const { items, error, refresh } = useWorkflows(events, scope);
  useEffect(() => { registerRefresh?.(refresh); }, [registerRefresh, refresh]);
  return <section className="workflow-list" aria-label="워크플로 위임 현황">
    {!scope && <h3>워크플로 위임</h3>}
    {error && <p role="alert">{error} <button type="button" onClick={refresh}>다시 불러오기</button></p>}
    {!items && !error && <p className="hint">위임을 불러오는 중</p>}
    {items?.length === 0 && <p className="hint">위임 내역이 없습니다.</p>}
    {items?.map((workflow) => <WorkflowRow key={workflow.id} workflow={workflow} scope={scope} projects={projects}
      openSession={openSession} refresh={refresh} />)}
  </section>;
}

function WorkflowRow({ workflow, scope, projects, openSession, refresh }: {
  workflow: Workflow; scope?: string; projects: Project[];
  openSession: (key: string) => void; refresh: () => void;
}) {
  const base = "/api/workflows/" + encodeURIComponent(workflow.id);
  const [active, setActive] = useState("");
  const [message, setMessage] = useState("");
  const [followUp, setFollowUp] = useState<WorkflowTask>();
  const [proposalReview, setProposalReview] = useState<{ proposal: Proposal; preview: Preview }>();
  const [cancellation, confirmCancellation] = useState(false);
  const [returning, setReturning] = useState<{ task: WorkflowTask; preview: ReturnPreview }>();
  const locked = useRef(false);
  const ambiguous = useRef(new Set<string>());
  const original = scope === workflow.source.session;
  async function act(action: string, url: string, data: object, onResult?: (data: unknown) => void) {
    if (locked.current || ambiguous.current.has(action)) return;
    locked.current = true;
    setActive(action);
    setMessage("");
    try {
      const result = await api(url, data);
      onResult?.(result);
      return true;
    } catch (error) {
      const status = typeof error === "object" && error ? (error as { status?: number }).status : undefined;
      if (status === 400 || status === 403 || status === 404 || status === 409 || status === 410) {
        setMessage("요청 상태가 변경되었습니다. 최신 위임 내역을 확인해 주세요.");
      } else if (onResult) {
        setMessage("미리보기를 확인할 수 없습니다.");
      } else {
        ambiguous.current.add(action);
        setMessage("요청 결과를 확인할 수 없습니다. 최신 위임 내역을 확인해 주세요.");
      }
    } finally {
      setActive("");
      locked.current = false;
      refresh();
    }
  }
  function canAct(action: string) { return !active && !ambiguous.current.has(action); }
  function prepareReturn(task: WorkflowTask) {
    const id = encodeURIComponent(task.id);
    void act("preview:" + task.id, base + "/tasks/" + id + "/return-preview", {}, (result) => {
      const preview = returnPreviewSchema.parse(boundedJSON(result));
      if (!preview.crossProject || preview.scope.source.session !== scope ||
        preview.scope.source.session !== task.session || preview.scope.source.project !== task.destination.project ||
        preview.scope.source.workspace !== task.destination.workspace ||
        preview.scope.destination.session !== workflow.source.session ||
        preview.scope.destination.project !== workflow.source.project ||
        preview.scope.destination.workspace !== workflow.source.workspace) throw Error("결과 반환 범위가 변경되었습니다.");
      setReturning({ task, preview });
    });
  }
  function prepareProposal(proposal: Proposal) {
    void act("proposal-preview:" + proposal.id, base + "/proposals/" + encodeURIComponent(proposal.id) + "/preview", {}, (result) => {
      const preview = previewSchema.parse(boundedJSON(result));
      const target = preview.scope.steps[0];
      if (preview.crossProject || preview.scope.steps.length !== 1 ||
        preview.scope.goal !== proposal.goal || preview.scope.source.project !== workflow.source.project || target.project !== workflow.source.project ||
        target.workspace !== proposal.destination.workspace || target.provider !== proposal.destination.provider ||
        target.model !== proposal.destination.model || target.agent !== proposal.destination.agent) throw Error("위임 제안 범위가 바뀌었습니다.");
      setProposalReview({ proposal, preview });
    });
  }
  const canCancel = original && ["pending", "running", "review", "uncertain"].includes(workflow.status);
  return <article>
    <details open={scope ? true : undefined}>
      <summary>{workflow.goal} · {statusLabel(workflow.status)}</summary>
      <p className="hint">{ownerLabel(projects, workflow.source)} · {workflow.source.title}</p>
      {!original && <button type="button" onClick={() => openSession(workflow.source.session)}>원래 세션 열기</button>}
      {message && <p role="alert">{message}</p>}
      <ol>{workflow.tasks.map((task, index) => {
        const atTask = !!scope && scope === task.session;
        const allowed = atTask || !task.returnRequired || task.returned;
        return <li key={task.id}>
          <strong>단계 {index + 1} · {statusLabel(task.status)}</strong>
          {task.destination.mode && <p>{task.destination.mode === "review" ? "읽기 전용 검토" : "쓰기 작업"}</p>}
          {task.destination.after?.length ? <p>선행 작업 · {task.destination.after.map((key) =>
            workflow.tasks.findIndex(({ destination }) => destination.key === key) + 1).join(", ")}</p> : null}
          <p className="hint">{ownerLabel(projects, task.destination)} · {task.destination.provider} · {task.destination.model} · {task.destination.agent}</p>
          {task.evidence && <p>{task.evidence}</p>}
          {task.session && scope !== task.session && <button type="button" onClick={() => openSession(task.session!)}>대상 세션 열기</button>}
          {task.returnRequired && !task.returned && <p>다른 프로젝트로 결과를 반환하려면 대상 세션에서 승인이 필요합니다.</p>}
          {task.returnRequired && !task.returned && atTask && task.result &&
            <button type="button" disabled={!canAct("preview:" + task.id) || !canAct("return:" + task.id)} onClick={() => prepareReturn(task)}>반환 내용 미리보기</button>}
          {allowed && task.result && <><pre>{task.result.text}</pre>{task.truncated && <p className="hint">결과 미리보기 일부</p>}</>}
          {original && workflow.parallel && task.status === "result-ready" &&
            <button type="button" disabled={!canAct("continue:" + task.id)} onClick={() => void act("continue:" + task.id, base + "/continue", { task: task.id })}>이 작업 결과 확인</button>}
          {original && workflow.parallel && task.destination.mode === "write" &&
            ["succeeded", "reviewed", "failed", "blocked", "cancelled", "interrupted", "result-ready"].includes(task.status) &&
            !["cancel_requested", "cancelled"].includes(workflow.status) &&
            <button type="button" disabled={!canAct("follow-up:" + task.id)} onClick={() => setFollowUp(task)}>후속 작업 제안</button>}
        </li>;
      })}</ol>
      {original && !workflow.parallel && workflow.status === "review" && workflow.tasks.some((task) => task.status === "result-ready" && (!task.returnRequired || task.returned)) &&
        <button type="button" disabled={!canAct("continue")} onClick={() => void act("continue", base + "/continue", {})}>확정 결과 확인 후 계속</button>}
      {workflow.composed?.length ? <details>
        <summary>병렬 작업 결과 모아보기</summary>
        <ol>{workflow.composed.map((entry) => <li key={entry.task}>
          <p>{entry.key} · {statusLabel(entry.status)}</p>
          {entry.result && <pre>{entry.result.text}</pre>}
          {entry.truncated && <p className="hint">결과 미리보기 일부</p>}
        </li>)}</ol>
      </details> : null}
      {original && workflow.proposals?.length ? <section aria-label="후속 작업 제안 목록">
        <h4>후속 작업 제안</h4>
        {workflow.proposals.map((proposal) => <div key={proposal.id}>
          <p>{proposal.goal} · {ownerLabel(projects, proposal.destination)}</p>
          {proposal.approved ? <p>승인됨</p> : <button type="button" disabled={!canAct("proposal-preview:" + proposal.id) || !canAct("proposal-approve:" + proposal.id)}
            onClick={() => prepareProposal(proposal)}>위임 제안 미리보기</button>}
        </div>)}
      </section> : null}
      {canCancel && (cancellation ? <div role="group" aria-label="위임 취소 확인">
        <p>대기 중인 작업을 취소하고 실행 중인 작업에는 중단을 요청합니다.</p>
        <button type="button" disabled={!canAct("cancel")} onClick={() => {
          confirmCancellation(false);
          void act("cancel", base + "/cancel", {});
        }}>위임 취소 확인</button>
        <button type="button" onClick={() => confirmCancellation(false)}>계속 실행</button>
      </div> : <button type="button" disabled={!canAct("cancel")} onClick={() => confirmCancellation(true)}>위임 취소</button>)}
    </details>
    {followUp && <FollowUpDialog task={followUp} disabled={!canAct("follow-up:" + followUp.id)} close={() => setFollowUp(undefined)}
      create={(goal, summary) => {
        const task = followUp.id;
        setFollowUp(undefined);
        void act("follow-up:" + task, base + "/follow-up", { task, goal, summary });
      }} />}
    {proposalReview && <ProposalDialog proposal={proposalReview.proposal} preview={proposalReview.preview} message={message}
      disabled={!canAct("proposal-approve:" + proposalReview.proposal.id)}
      close={() => setProposalReview(undefined)} approve={() => {
        const { proposal, preview } = proposalReview;
        if (Date.now() >= preview.expiresAt) { setMessage("제안 미리보기가 만료되었습니다."); return; }
        setProposalReview(undefined);
        void act("proposal-approve:" + proposal.id, base + "/proposals/" + encodeURIComponent(proposal.id) + "/approve", { preview: preview.preview });
      }} />}
    {returning && <ReturnDialog preview={returning.preview} projects={projects} close={() => setReturning(undefined)}
      disabled={!canAct("return:" + returning.task.id)} message={message} submit={() => {
        const { task, preview } = returning;
        if (Date.now() >= preview.expiresAt) { setMessage("반환 미리보기가 만료되었습니다."); return; }
        setReturning(undefined);
        void act("return:" + task.id, base + "/tasks/" + encodeURIComponent(task.id) + "/return", {
          preview: preview.preview, allowCrossProject: true,
        });
      }} />}
  </article>;
}

function ReturnDialog({ preview, projects, disabled, message, close, submit }: {
  preview: ReturnPreview; projects: Project[]; disabled: boolean; message: string; close: () => void; submit: () => void;
}) {
  const [allow, setAllow] = useState(false);
  const { source, destination, truncated, result } = preview.scope;
  return <Dialog open onOpenChange={(open) => { if (!open) close(); }}>
    <DialogContent title="프로젝트 간 결과 반환" className="modal workflow-dialog">
      <div className="workflow-preview">
        <dl>
          <dt>결과가 만들어진 세션</dt><dd>{ownerLabel(projects, source)} · {source.title}</dd>
          <dt>결과를 받을 원래 세션</dt><dd>{ownerLabel(projects, destination)} · {destination.title}</dd>
          <dt>반환할 내용</dt><dd><pre>{result.text}</pre>{truncated && <p>반환에는 위에 표시된 일부만 포함됩니다.</p>}</dd>
        </dl>
        {message && <p role="alert">{message}</p>}
        <label><input type="checkbox" checked={allow} onChange={(event) => setAllow(event.target.checked)} /> 표시된 결과를 원래 세션으로 반환하는 데 동의합니다.</label>
        <div className="actions">
          <button type="button" disabled={disabled || !allow} onClick={submit}>승인하고 반환</button>
          <button type="button" onClick={close}>반환 거절</button>
        </div>
      </div>
    </DialogContent>
  </Dialog>;
}
