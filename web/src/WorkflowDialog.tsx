import { boundedJSON } from "./bounded-json";
import { useEffect,useRef, useState } from "react";
import { api, providerOnline, scopedReviewAvailable, type Message,type Project, type Provider, type Session } from "./state";
import { Dialog, DialogContent } from "./ui/dialog";
import {quickActions,quickDraft,availableTargets,reviewChanges,type QuickAction} from "./quick-workflow";
import { WorkflowDestination } from "./WorkflowDestination";
import { WorkflowGraph } from "./WorkflowGraph";
import { previewSchema, workflowDraft, workflowGraphDraft, type Destination, type Draft, type FileRef, type GraphNode, type Preview } from "./workflow-contract";
import "./workflow.css";

const blank: Destination = { workspace: "", provider: "", model: "", agent: "" };
const endpoint = "/api/workflows";

function useWorking() {
  const lock = useRef(false);
  const [busy, setBusy] = useState(false);
  async function run(operation: () => Promise<void>) {
    if (lock.current) return;
    lock.current = true;
    setBusy(true);
    try {
      await operation();
    } finally {
      lock.current = false;
      setBusy(false);
    }
  }
  return { busy, run };
}

export function WorkflowDialog({ source, projects, providers, close, refresh, returnFocus,quick }: {
  source: Session; quick?:{action:QuickAction;messages:Message[]};
  projects: Project[];
  providers: Provider[];
  close: () => void;
  refresh: () => void;
  returnFocus: () => void;
}) {
  const origin = projects.find(({ id }) => id === source.project);
  const [preset]=useState(()=>quick && quickDraft(quick.action,source,providers,quick.messages));
 const [preparing,setPreparing]=useState(quick?.action==="review");
  const [draft, setDraft] = useState<Draft>(preset?.draft ?? { source: source.key, goal: "", summary: "", files: [], steps: [{ ...blank, workspace: source.workspace }] });
  const [parallel, setParallel] = useState(quick?.action==="parallel" || quick?.action==="review");
  const [nodes, setNodes] = useState<GraphNode[]>(preset?.nodes ?? [{ ...blank, workspace: source.workspace, key: "step-1", mode: "write", after: [], delegates: [] }]);
  const [preview, setPreview] = useState<Preview>();
  const [allow, setAllow] = useState(false);
  const [message, setMessage] = useState("");
  const [uncertain, setUncertain] = useState(false);
  const { busy, run } = useWorking();
  const workspaces = projects.flatMap((project) => project.workspaces.map((workspace) => ({ project, workspace })));
  const labelWorkspace = (key: string) => {
    const item = workspaces.find(({ workspace }) => workspace.id === key);
    return item ? item.project.name + " · " + item.workspace.directory : key;
  };
  useEffect(()=>{
    if(quick?.action!=="review")return;
    const controller=new AbortController();
    reviewChanges(source.workspace,controller.signal).then(summary=>{if(!controller.signal.aborted)setDraft(d=>({...d,summary}));})
      .catch(()=>{if(!controller.signal.aborted)setMessage("Git 변경을 읽지 못했습니다. 전달할 검토 범위를 직접 입력하세요.");})
      .finally(()=>{if(!controller.signal.aborted)setPreparing(false)});
    return ()=>controller.abort();
  },[quick?.action,source.workspace]);
  function changeQuickTarget(id:string){
    if(!quick)return;
    const next=quickDraft(quick.action,source,providers,quick.messages,id);
    setDraft(d=>({...d,steps:next.draft.steps}));setNodes(next.nodes);
  }
  function setStep(index: number, value: Destination) {
    setDraft((previous) => ({ ...previous, steps: previous.steps.map((step, i) => i === index ? value : step) }));
  }
  function setFile(index: number, value: FileRef) {
    setDraft((previous) => ({ ...previous, files: previous.files.map((file, i) => i === index ? value : file) }));
  }
  async function prepare() {
    const { steps, ...shared } = draft;
    const data = parallel ? workflowGraphDraft.safeParse({ ...shared, dag: nodes }) : workflowDraft.safeParse(draft);
    const selected = parallel ? nodes.flatMap((node) => [node, ...node.delegates]) : steps;
    if (!data.success || !selected.every(({ provider, model, agent, workspace }) => {
      const item = providers.find((item) => item.id === provider);
      return workspaces.some((item) => item.workspace.id === workspace && (!parallel || item.project.id === source.project)) &&
        providerOnline(item) && item.models?.includes(model) && item.agents?.includes(agent);
    })) {
      setMessage("목표와 각 작업의 작업 경로, Provider, 모델 및 모드를 확인하세요.");
      return;
    }
    if (parallel) {
      const depths = new Map<string, number>();
      for (const node of nodes) {
        if (node.mode === "review" && !scopedReviewAvailable(providers.find(({ id }) => id === node.provider))) {
          setMessage("읽기 전용 검토를 지원하는 Provider를 선택하세요.");
          return;
        }
        const depth = 1 + Math.max(0, ...node.after.map((key) => depths.get(key) ?? 5));
        if (depth > 4 ||
          new Set(node.delegates.map(({ alias }) => alias)).size !== node.delegates.length) {
          setMessage("작업 의존 깊이(최대 4단계)와 고유한 위임 별칭을 확인하세요.");
          return;
        }
        depths.set(node.key, depth);
      }
    }
    setMessage("");
    await run(async () => {
      try {
        const response = previewSchema.parse(boundedJSON(await api(endpoint + "/preview", data.data)));
        const expected = parallel ? nodes : steps;
        if (response.scope.source.session !== source.key ||
          response.scope.source.project !== source.project || response.scope.source.workspace !== source.workspace ||
          response.scope.steps.length !== expected.length ||
          response.scope.steps.some((step, index) =>
            step.workspace !== expected[index].workspace || step.provider !== expected[index].provider ||
            step.model !== expected[index].model || step.agent !== expected[index].agent ||
            step.project !== source.project && (!response.crossProject || parallel),
          )) {
          throw Error("위임을 시작할 세션이나 전송 범위가 변경되었습니다.");
        }
        setAllow(false);
        setPreview(response);
      } catch (error) {
        setMessage(error instanceof Error ? error.message : "미리보기를 만들 수 없습니다.");
      }
    });
  }
  async function reject(edit: boolean) {
    if (!preview) return;
    await run(async () => {
      try {
        await api(endpoint + "/previews/" + encodeURIComponent(preview.preview), undefined, undefined, "DELETE");
        setPreview(undefined);
        setAllow(false);
        setMessage("");
        if (!edit) close();
      } catch {
        setMessage("미리보기 취소를 확인할 수 없습니다. 전송하지 않고 창을 닫을 수 있습니다.");
      }
    });
  }
  async function submit() {
    if (!preview || uncertain || (preview.crossProject && !allow)) return;
    if (Date.now() >= preview.expiresAt) {
      setMessage("미리보기가 만료되었습니다. 내용을 다시 확인해 주세요.");
      return;
    }
    setMessage("");
    await run(async () => {
      try {
        await api(endpoint, { preview: preview.preview, allowCrossProject: allow });
        refresh();
        close();
      } catch (error) {
        const status = typeof error === "object" && error ? (error as { status?: number }).status : undefined;
        if (status === 400 || status === 403 || status === 404 || status === 409 || status === 410) {
          setPreview(undefined);
          setAllow(false);
          setMessage("전송할 수 없습니다. 등록 상태를 확인하고 미리보기를 다시 만드세요.");
        } else {
          setUncertain(true);
          setMessage("전송 결과를 확인할 수 없습니다. 이 세션의 위임 목록에서 상태를 확인해 주세요.");
        }
        refresh();
      }
    });
  }

  return <Dialog open onOpenChange={(open) => { if (!open && !busy) close(); }}>
    <DialogContent title={quick?quickActions[quick.action]:"워크플로 위임"} className="modal workflow-dialog"
      onCloseAutoFocus={(event) => { event.preventDefault(); returnFocus(); }}>
      <p className="hint">원래 세션 · {origin?.name} · {source.title}</p>
      {message && <p role="alert">{message}</p>}
      {preview ? (
        <div className="workflow-preview">
          <h3>전송 미리보기</h3>
          <dl>
            <dt>목표</dt><dd><pre>{preview.scope.goal}</pre></dd>
            <dt>직접 입력한 요약</dt><dd><pre>{preview.scope.summary || "없음"}</pre></dd>
            <dt>파일 참조</dt><dd>{preview.scope.files.length ? <ul>{preview.scope.files.map((file, index) =>
              <li key={index}><details open>
                <summary>{labelWorkspace(file.workspace)} · {file.path} · {file.size}바이트</summary>
                <pre>{file.text}</pre>
              </details></li>)}</ul> : "없음"}</dd>
          </dl>
          <ol>{preview.scope.steps.map((step, index) => <li key={index}>
            <fieldset>
              <legend>단계 {index + 1}</legend>
              <p>{labelWorkspace(step.workspace)}</p>
              {step.mode && <p>{step.mode === "review" ? "읽기 전용 검토" : "쓰기 작업"}</p>}
              <p>{step.after?.length ? "선행 작업 · " + step.after.map((key) => preview.scope.steps.findIndex((entry) => entry.key === key) + 1).join(", ")
                : step.usesPreviousResult ? "입력 · 직전 단계에서 확정된 결과" : "입력 · 위에 표시된 목표, 요약, 파일 스냅샷"}</p>
              {step.delegates?.map(({ alias, destination }) => <p key={alias}>위임 제안 대상 · {alias} · {labelWorkspace(destination.workspace)} · {destination.provider} · {destination.model} · {destination.agent}</p>)}
              <p>{step.returnRequiresApproval ? "반환 · 별도 승인 필요" : "반환 · 원래 세션의 위임 내역"}</p>
              <p>{providers.find(({ id }) => id === step.provider)?.name ?? step.provider} · {step.model} · {step.agent}</p>
            </fieldset>
          </li>)}</ol>
          <p>반환된 단계 결과는 원래 세션의 위임 내역에 표시됩니다.</p>
          {preview.crossProject && <label>
            <input type="checkbox" checked={allow} onChange={(event) => setAllow(event.target.checked)} disabled={busy || uncertain} />
            다른 프로젝트에 표시된 내용과 파일 참조를 전송하는 데 동의합니다.
          </label>}
          <div className="actions">
            <button type="button" className="primary" disabled={busy || uncertain || (preview.crossProject && !allow)} onClick={() => void submit()}>승인하고 위임</button>
            <button type="button" disabled={busy || uncertain} onClick={() => void reject(true)}>내용 편집</button>
            <button type="button" disabled={busy} onClick={() => uncertain ? close() : void reject(false)}>{uncertain ? "닫기" : "위임 거절"}</button>
          </div>
        </div>
      ) : <form className="workflow-form" onSubmit={(event) => { event.preventDefault(); void prepare(); }}>
        <label>목표<textarea value={draft.goal} required maxLength={900} onChange={(event) => setDraft({ ...draft, goal: event.target.value })} /></label>
        <label>전달할 요약<textarea disabled={preparing} value={draft.summary} maxLength={4096} onChange={(event) => setDraft({ ...draft, summary: event.target.value })} /></label>
        {quick ? <section className="quick-destination">
          {quick.action!=="parallel" && <label>대상 Provider<select value={draft.steps[0]?.provider??""} onChange={e=>changeQuickTarget(e.target.value)}>
            {availableTargets(quick.action,source,providers).map(p=><option key={p.id} value={p.id}>{p.name.includes(p.version) ? p.name : p.name + " " + p.version}</option>)}
          </select></label>}
          {quick.action==="ask" && draft.steps[0] && <label>대상 모델<select value={draft.steps[0].model} onChange={e=>setStep(0,{...draft.steps[0],model:e.target.value})}>
            {providers.find(p=>p.id===draft.steps[0].provider)?.models?.filter(m=>draft.steps[0].provider!==source.provider || m!==source.model).map(m=><option key={m}>{m}</option>)}
          </select></label>}
          {quick.action==="review" && nodes.length===1 && source.model && source.agent &&
            providers.some(p=>p.id===source.provider && providerOnline(p) && p.models?.includes(source.model!) && p.agents?.includes(source.agent)) &&
            <label className="workflow-option"><input type="checkbox" checked={!!nodes[0].delegates.length} onChange={e=>setNodes([{...nodes[0],delegates:e.target.checked?[{alias:"source-agent",workspace:source.workspace,provider:source.provider,model:source.model!,agent:source.agent}]:[]}])}/>
              검토 Agent가 원래 Provider에 후속 작업을 제안하도록 허용</label>}
          <p>작업 경로 · {labelWorkspace(source.workspace)}</p>
          {draft.steps.map(step=><p key={step.provider}>{providers.find(p=>p.id===step.provider)?.name ?? step.provider} · {step.model} · {step.agent}</p>)}
          {preparing && <p role="status">검토할 Git 변경을 읽는 중…</p>}
        </section> : <>
        <section aria-label="파일 참조">
          {draft.files.map((file, index) => <fieldset key={index}>
            <legend>파일 참조 {index + 1}</legend>
            <label>원본 작업 경로<select value={file.workspace} onChange={(event) => setFile(index, { ...file, workspace: event.target.value })}>
              {origin?.workspaces.map((workspace) => <option key={workspace.id} value={workspace.id}>{workspace.directory}</option>)}
            </select></label>
            <label>상대 파일 경로<input value={file.path} required maxLength={4096} onChange={(event) => setFile(index, { ...file, path: event.target.value })} /></label>
            <button type="button" onClick={() => setDraft({ ...draft, files: draft.files.filter((_, i) => i !== index) })}>파일 참조 삭제</button>
          </fieldset>)}
          <div><button type="button" disabled={draft.files.length >= 6} onClick={() => setDraft({ ...draft, files: [...draft.files, { workspace: source.workspace, path: "" }] })}>파일 참조 추가</button></div>
        </section>
        <label>실행 구성<select value={parallel ? "parallel" : "linear"} onChange={(event) => setParallel(event.target.value === "parallel")}>
          <option value="linear">순차 위임</option>
          <option value="parallel">프로젝트 안에서 병렬 작업</option>
        </select></label>
        {parallel ? <WorkflowGraph nodes={nodes} sourceProject={origin} providers={providers} update={setNodes} />
          : <section aria-label="실행 단계">
            {draft.steps.map((step, index) => <fieldset key={index}>
              <legend>단계 {index + 1}</legend>
              <WorkflowDestination value={step} projects={projects} providers={providers} update={(target) => setStep(index, target)} />
              {draft.steps.length > 1 && <button type="button" onClick={() => setDraft({ ...draft, steps: draft.steps.filter((_, i) => i !== index) })}>단계 삭제</button>}
            </fieldset>)}
            <div><button type="button" disabled={draft.steps.length >= 4} onClick={() => setDraft({ ...draft, steps: [...draft.steps, { ...blank }] })}>단계 추가</button></div>
          </section>}</>}
        <div className="actions"><button type="submit" className="primary" disabled={busy||preparing}>전송 내용 미리보기</button></div>
      </form>}
    </DialogContent>
  </Dialog>;
}
