// Has another session hold the work on a task against its criteria. It can
// only read, and what it answers is an opinion among the comments.
import { useMemo, useRef, useState } from "react";
import { SearchCheck } from "lucide-react";
import { blockingTrust } from "../../lib/project-trust";
import { onlineProviders, settleChoice, type SessionChoice } from "../../lib/session-choice";
import { reviewTask } from "../../lib/work";
import { newRequestID } from "../../request-id";
import { useAppStore } from "../../store/app-store";
import { toast } from "../../store/toast-store";
import { useUI } from "../../store/ui-store";
import { taskArrived, type ListedTask } from "../../store/work";
import { refusalText } from "../../store/work-actions";
import { DialogActions, Modal } from "../../ui/dialog";
import { FormError } from "../../ui/form";
import { Button } from "../../ui/primitives";
import { ProjectTrustNotice } from "../ProjectTrust";
import { NewSessionFields, NoProvider } from "./NewSessionFields";

export function TaskReviewDialog({ task, onClose }: { task: ListedTask; onClose: () => void }) {
  const project = useAppStore((s) => s.projects.find((p) => p.id === task.project));
  const providers = useAppStore((s) => s.providers);
  const features = useAppStore((s) => s.features);
  const able = useMemo(() => onlineProviders(providers).filter((p) => p.capabilities.readOnlyGitReview), [providers]);
  const [picked, setPicked] = useState<Partial<SessionChoice>>({});
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  // Asked again after a lost answer, the Daemon goes on with the first try.
  const attempt = useRef({ of: "", id: "" });

  const choice = project && settleChoice(project, able, picked);
  const provider = able.find((p) => p.id === choice?.provider);
  const untrusted = blockingTrust(features, useAppStore((s) => s.projects), project, choice?.workspace, provider, providers);
  const ready = Boolean(provider && choice?.model && !untrusted);

  async function ask() {
    if (!ready || busy || !choice) return;
    const of = JSON.stringify([choice.provider, choice.model, choice.variant]);
    if (attempt.current.of !== of) attempt.current = { of, id: newRequestID() };
    setBusy(true);
    setError("");
    try {
      const review = { requestId: attempt.current.id, provider: choice.provider, model: choice.model, variant: choice.variant };
      const opened = await reviewTask(task.project, task.id, review, provider?.storageScope ?? "");
      taskArrived(task.project, opened.task);
      toast(`#${task.number} 리뷰를 시작했습니다`, "success", "답은 작업의 기록에 댓글로 남습니다.", { label: "세션 열기", run: () => useUI.getState().openSession(opened.session) });
      onClose();
    } catch (err) {
      setError(refusalText(err, "응답을 받지 못했습니다. 다시 누르면 하던 일을 이어서 확인하고, 두 번 맡기지 않습니다."));
      setBusy(false);
    }
  }

  return (
    <Modal open onOpenChange={() => !busy && onClose()} title="완료 조건에 맞춰 리뷰" description={`#${task.number} ${task.title}`} className="max-w-xl">
      <form
        className="space-y-3.5"
        onSubmit={(e) => {
          e.preventDefault();
          void ask();
        }}
      >
        <p className="text-13 leading-relaxed text-dim">
          새 읽기 전용 세션이 작업을 시작한 뒤의 변경 전체를 완료 조건 {task.total}개에 맞춰 봅니다. 답은 작업에 댓글로 남습니다. 의견일 뿐이라 작업의 상태나 조건 표시는 바뀌지 않습니다.
        </p>
        {untrusted && <ProjectTrustNotice {...untrusted} />}
        {!project || !choice || !able.length ? (
          <NoProvider>읽기 전용 리뷰를 할 수 있는 Provider가 실행 중이 아닙니다.</NoProvider>
        ) : (
          <NewSessionFields project={project} providers={able} choice={choice} disabled={busy} only={["provider", "model", "variant"]} onPick={(p) => setPicked((now) => ({ ...now, ...p }))} />
        )}
        <FormError>{error}</FormError>
        <DialogActions>
          <Button variant="ghost" disabled={busy} onClick={onClose}>
            취소
          </Button>
          <Button type="submit" variant="primary" disabled={!ready || busy}>
            <SearchCheck size={13} aria-hidden /> {busy ? "맡기는 중…" : "리뷰 맡기기"}
          </Button>
        </DialogActions>
      </form>
    </Modal>
  );
}
