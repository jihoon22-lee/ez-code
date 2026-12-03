import { useState } from "react";
import { Dialog, DialogContent } from "./ui/dialog";
import type { Preview, Proposal, WorkflowTask } from "./workflow-contract";

export function FollowUpDialog({ task, disabled, close, create }: {
  task: WorkflowTask;
  disabled: boolean;
  close: () => void;
  create: (goal: string, summary: string) => void;
}) {
  const [goal, setGoal] = useState("");
  const [summary, setSummary] = useState("");
  const [error, setError] = useState("");
  return <Dialog open onOpenChange={(open) => { if (!open && !disabled) close(); }}>
    <DialogContent title="후속 작업 제안" className="modal workflow-dialog">
      <p>{task.destination.directory} · {task.destination.provider} · {task.destination.model} · {task.destination.agent}</p>
      <form className="workflow-form" onSubmit={(event) => {
        event.preventDefault();
        const size = (value: string) => new TextEncoder().encode(value).length;
        if (!goal.trim() || size(goal.trim()) > 900 || size(summary) > 4096) {
          setError("목표와 요약의 길이를 확인하세요.");
          return;
        }
        create(goal.trim(), summary);
      }}>
        <label>후속 작업 목표<textarea maxLength={900} required value={goal} onChange={(event) => setGoal(event.target.value)} /></label>
        <label>전달할 요약<textarea maxLength={4096} value={summary} onChange={(event) => setSummary(event.target.value)} /></label>
        {error && <p role="alert">{error}</p>}
        <button type="submit" disabled={disabled}>후속 작업 제안 저장</button>
      </form>
    </DialogContent>
  </Dialog>;
}

export function ProposalDialog({ proposal, preview, message, disabled, close, approve }: {
  proposal: Proposal; preview: Preview; message: string; disabled: boolean;
  close: () => void; approve: () => void;
}) {
  const { scope } = preview;
  const destination = scope.steps[0];
  return <Dialog open onOpenChange={(open) => { if (!open && !disabled) close(); }}>
    <DialogContent title="후속 위임 전송 미리보기" className="modal workflow-dialog">
      <div className="workflow-preview">
        <dl>
          <dt>제안 원본</dt><dd>{scope.source.title} · {scope.source.workspace}</dd>
          <dt>대상 작업 경로</dt><dd>{destination.directory}</dd>
          <dt>실행 설정</dt><dd>{destination.provider} · {destination.model} · {destination.agent}</dd>
          <dt>목표</dt><dd><pre>{scope.goal}</pre></dd>
          <dt>요약</dt><dd><pre>{scope.summary || "없음"}</pre></dd>
          <dt>파일 스냅샷</dt><dd>{scope.files.length ? scope.files.map((file) =>
            <details key={file.path} open><summary>{file.path} · {file.size}바이트</summary><pre>{file.text}</pre></details>) : "없음"}</dd>
        </dl>
        <p>승인한 제안은 이 워크플로의 후속 작업으로 실행됩니다.</p>
        {message && <p role="alert">{message}</p>}
        <div className="actions">
          <button type="button" disabled={disabled || proposal.approved} onClick={approve}>제안 승인하고 실행</button>
          <button type="button" disabled={disabled} onClick={close}>승인하지 않고 닫기</button>
        </div>
      </div>
    </DialogContent>
  </Dialog>;
}
