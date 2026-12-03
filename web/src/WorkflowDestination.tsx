import { providerOnline, scopedReviewAvailable, type Project, type Provider } from "./state";
import type { Destination } from "./workflow-contract";

export function WorkflowDestination({ value, projects, providers, review = false, update }: {
  value: Destination; projects: Project[]; providers: Provider[]; review?: boolean; update: (value: Destination) => void;
}) {
  const candidates = review ? providers.filter(scopedReviewAvailable) : providers;
  const provider = candidates.find(({ id }) => id === value.provider);
  const staleProvider = review && value.provider && !provider;
  const reviewNotice = !review ? "" : staleProvider
    ? "선택한 Provider에서 읽기 전용 검토를 사용할 수 없습니다. Provider를 다시 선택하세요."
    : candidates.length === 0
      ? "읽기 전용 검토를 지원하는 Provider가 없습니다."
      : candidates.every((option) => !providerOnline(option))
        ? "읽기 전용 검토를 지원하는 Provider가 모두 오프라인입니다."
        : "";
  return <>
    <label>대상 작업 경로<select required value={value.workspace} onChange={(event) => update({ ...value, workspace: event.target.value })}>
      <option value="">작업 경로 선택</option>
      {projects.map((project) => <optgroup key={project.id} label={project.name}>
        {project.workspaces.map((workspace) => <option key={workspace.id} value={workspace.id}>{workspace.directory}</option>)}
      </optgroup>)}
    </select></label>
    <label>대상 Provider<select required value={provider?.id ?? ""} disabled={candidates.length === 0} onChange={(event) => update({ ...value, provider: event.target.value, model: "", agent: "" })}>
      <option value="">Provider 선택</option>
      {candidates.map((option) => <option key={option.id} value={option.id} disabled={!providerOnline(option)}>{option.name}{providerOnline(option) ? "" : " · 오프라인"}</option>)}
    </select></label>
    {reviewNotice && <p className="hint" role="status">{reviewNotice}</p>}
    <label>대상 모델<select required value={provider ? value.model : ""} disabled={!providerOnline(provider)} onChange={(event) => update({ ...value, model: event.target.value })}>
      <option value="">모델 선택</option>
      {provider?.models?.map((model) => <option key={model} value={model}>{model}</option>)}
    </select></label>
    <label>대상 모드<select required value={provider ? value.agent : ""} disabled={!providerOnline(provider)} onChange={(event) => update({ ...value, agent: event.target.value })}>
      <option value="">모드 선택</option>
      {provider?.agents?.map((agent) => <option key={agent} value={agent}>{agent}</option>)}
    </select></label>
  </>;
}
