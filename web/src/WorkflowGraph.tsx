import { useRef, useState } from "react";
import { scopedReviewAvailable, type Project, type Provider } from "./state";
import { WorkflowDestination } from "./WorkflowDestination";
import type { Destination, GraphNode } from "./workflow-contract";

const blankTarget: Destination = { workspace: "", provider: "", model: "", agent: "" };

export function WorkflowGraph({ nodes, sourceProject, providers, update }: {
  nodes: GraphNode[]; sourceProject?: Project; providers: Provider[]; update: (nodes: GraphNode[]) => void;
}) {
  const serial = useRef(1);
  const [selectionReset, setSelectionReset] = useState<string[]>([]);
  const projects = sourceProject ? [sourceProject] : [];
  function patch(key: string, changes: Partial<GraphNode>) {
    update(nodes.map((node) => node.key === key ? { ...node, ...changes } : node));
  }
  return <section aria-label="병렬 작업 설계">
    <p className="hint">현재 프로젝트의 작업 경로에서 실행합니다. 앞 단계가 없는 작업은 독립적으로 시작할 수 있습니다.</p>
    {nodes.map((node, index) => <fieldset key={node.key}>
      <legend>작업 {index + 1}</legend>
      <label>작업 방식<select value={node.mode} onChange={(event) => {
        if (event.target.value === "review") {
          const provider = providers.find(({ id }) => id === node.provider);
          const supported = scopedReviewAvailable(provider);
          if (node.provider && !supported) setSelectionReset((before) => [...before.filter((key) => key !== node.key), node.key]);
          patch(node.key, {
            mode: "review",
            ...(!supported ? { provider: "", model: "", agent: "" } : {}),
          });
        } else {
          setSelectionReset((before) => before.filter((key) => key !== node.key));
          patch(node.key, { mode: "write", delegates: [] });
        }
      }}>
        <option value="write">쓰기 작업</option>
        <option value="review">읽기 전용 검토</option>
      </select></label>
      {selectionReset.includes(node.key) && <p className="hint" role="status">이전에 선택한 Provider는 읽기 전용 검토를 지원하지 않습니다. 다른 Provider를 선택하세요.</p>}
      <WorkflowDestination value={node} review={node.mode === "review"} projects={projects} providers={providers} update={(target) => {
        if (target.provider) setSelectionReset((before) => before.filter((key) => key !== node.key));
        patch(node.key, target);
      }} />
      {index > 0 && <fieldset>
        <legend>먼저 완료할 작업</legend>
        {nodes.slice(0, index).map((prior, priorIndex) => <label key={prior.key} className="workflow-option">
          <input type="checkbox" checked={node.after.includes(prior.key)} onChange={(event) => patch(node.key, {
            after: event.target.checked ? [...node.after, prior.key] : node.after.filter((key) => key !== prior.key),
          })} /> 작업 {priorIndex + 1}
        </label>)}
      </fieldset>}
      {node.mode === "review" && <fieldset>
        <legend>검토에서 제안할 수 있는 위임 대상</legend>
        <p className="hint">이 목록은 제안 범위를 정합니다. 제안이 도착하면 내용을 검토하고 따로 승인할 수 있습니다.</p>
        {node.delegates.map((delegate, delegateIndex) => <fieldset key={delegateIndex}>
          <legend>위임 대상 {delegateIndex + 1}</legend>
          <label>대상 별칭<input value={delegate.alias} required pattern="[a-z][a-z0-9-]{0,23}" maxLength={24} onChange={(event) => patch(node.key, {
            delegates: node.delegates.map((row, position) => position === delegateIndex ? { ...row, alias: event.target.value } : row),
          })} /></label>
          <WorkflowDestination value={delegate} projects={projects} providers={providers} update={(target) => patch(node.key, {
            delegates: node.delegates.map((row, position) => position === delegateIndex ? { ...row, ...target } : row),
          })} />
          <button type="button" onClick={() => patch(node.key, { delegates: node.delegates.filter((_, position) => position !== delegateIndex) })}>위임 대상 삭제</button>
        </fieldset>)}
        <button type="button" disabled={node.delegates.length >= 2}
          onClick={() => {
            const next = Array.from({ length: 3 }, (_, index) => "target-" + (index + 1)).find((alias) => !node.delegates.some((row) => row.alias === alias))!;
            patch(node.key, { delegates: [...node.delegates, { ...blankTarget, alias: next }] });
          }}>위임 대상 추가</button>
      </fieldset>}
      {nodes.length > 1 && <button type="button" onClick={() => update(nodes
        .filter((row) => row.key !== node.key)
        .map((row) => ({ ...row, after: row.after.filter((key) => key !== node.key) })),
      )}>작업 삭제</button>}
    </fieldset>)}
    <div><button type="button" disabled={nodes.length >= 8} onClick={() => {
      let key: string;
      do { key = "step-" + ++serial.current; } while (nodes.some((node) => node.key === key));
      update([...nodes, { ...blankTarget, key, mode: "write", after: [], delegates: [] }]);
    }}>병렬 작업 추가</button></div>
  </section>;
}
