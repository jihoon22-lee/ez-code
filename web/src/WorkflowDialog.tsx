import { useRef, useState } from "react";
import { api, providerOnline, type Project, type Provider, type Session } from "./state";
import { Dialog, DialogContent } from "./ui/dialog";
import { previewSchema, workflowDraft, type Destination, type Draft, type FileRef, type Preview } from "./workflow-contract";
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

export function WorkflowDialog({ source, projects, providers, close, refresh, returnFocus }: {
  source: Session;
  projects: Project[];
  providers: Provider[];
  close: () => void;
  refresh: () => void;
  returnFocus: () => void;
}) {
  const origin = projects.find(({ id }) => id === source.project);
  const [draft, setDraft] = useState<Draft>({ source: source.key, goal: "", summary: "", files: [], steps: [{ ...blank, workspace: source.workspace }] });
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
  function setStep(index: number, value: Destination) {
    setDraft((previous) => ({ ...previous, steps: previous.steps.map((step, i) => i === index ? value : step) }));
  }
  function setFile(index: number, value: FileRef) {
    setDraft((previous) => ({ ...previous, files: previous.files.map((file, i) => i === index ? value : file) }));
  }
  async function prepare() {
    const data = workflowDraft.safeParse(draft);
    if (!data.success || !draft.steps.every(({ provider, model, agent, workspace }) => {
      const item = providers.find((item) => item.id === provider);
      return workspaces.some((item) => item.workspace.id === workspace) &&
        providerOnline(item) && item.models?.includes(model) && item.agents?.includes(agent);
    })) {
      setMessage("목표와 각 단계의 작업 경로, Provider, 모델 및 모드를 확인하세요.");
      return;
    }
    setMessage("");
    await run(async () => {
      try {
        const response = previewSchema.parse(await api(endpoint + "/preview", data.data));
        if (response.scope.source.session !== source.key ||
          response.scope.source.project !== source.project || response.scope.source.workspace !== source.workspace ||
          response.scope.steps.some((step) => step.project !== source.project) && !response.crossProject) {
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
    <DialogContent title="워크플로 위임" className="modal workflow-dialog"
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
              <p>{step.usesPreviousResult ? "입력 · 직전 단계에서 확정된 결과" : "입력 · 위에 표시된 목표, 요약, 파일 스냅샷"}</p>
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
        <label>전달할 요약<textarea value={draft.summary} maxLength={4096} onChange={(event) => setDraft({ ...draft, summary: event.target.value })} /></label>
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
        <section aria-label="실행 단계">
          {draft.steps.map((step, index) => {
            const provider = providers.find(({ id }) => id === step.provider);
            return <fieldset key={index}>
              <legend>단계 {index + 1}</legend>
              <label>대상 작업 경로<select required value={step.workspace} onChange={(event) => setStep(index, { ...step, workspace: event.target.value })}>
                <option value="">작업 경로 선택</option>
                {projects.map((project) => <optgroup key={project.id} label={project.name}>
                  {project.workspaces.map((workspace) => <option key={workspace.id} value={workspace.id}>{workspace.directory}</option>)}
                </optgroup>)}
              </select></label>
              <label>대상 Provider<select required value={step.provider} onChange={(event) => setStep(index, { ...step, provider: event.target.value, model: "", agent: "" })}>
                <option value="">Provider 선택</option>
                {providers.map((provider) => <option key={provider.id} value={provider.id} disabled={!providerOnline(provider)}>{provider.name}{providerOnline(provider) ? "" : " · 오프라인"}</option>)}
              </select></label>
              <label>대상 모델<select required value={step.model} disabled={!providerOnline(provider)} onChange={(event) => setStep(index, { ...step, model: event.target.value })}>
                <option value="">모델 선택</option>
                {provider?.models?.map((model) => <option key={model} value={model}>{model}</option>)}
              </select></label>
              <label>대상 모드<select required value={step.agent} disabled={!providerOnline(provider)} onChange={(event) => setStep(index, { ...step, agent: event.target.value })}>
                <option value="">모드 선택</option>
                {provider?.agents?.map((agent) => <option key={agent} value={agent}>{agent}</option>)}
              </select></label>
              {draft.steps.length > 1 && <button type="button" onClick={() => setDraft({ ...draft, steps: draft.steps.filter((_, i) => i !== index) })}>단계 삭제</button>}
            </fieldset>;
          })}
          <div><button type="button" disabled={draft.steps.length >= 4} onClick={() => setDraft({ ...draft, steps: [...draft.steps, { ...blank }] })}>단계 추가</button></div>
        </section>
        <div className="actions"><button type="submit" className="primary" disabled={busy}>전송 내용 미리보기</button></div>
      </form>}
    </DialogContent>
  </Dialog>;
}
