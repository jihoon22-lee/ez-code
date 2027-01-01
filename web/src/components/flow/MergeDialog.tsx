// Merging the pull request of a Workspace's branch: the commit the user looks
// at, and no other that arrives meanwhile.
import { useState, type ReactNode } from "react";
import { GitMerge } from "lucide-react";
import { mergePull, type PullRepository, type PullRequest, type WorkspaceFlow } from "../../lib/flow";
import { shortcutLabel } from "../../lib/shortcuts";
import { pullsArrived, usePull, useWorkspaceFlow, workspaceFlow } from "../../store/flow";
import { refusalText } from "../../store/work-actions";
import { DialogActions, Modal } from "../../ui/dialog";
import { Choice, Field, FormError, TextArea } from "../../ui/form";
import { Button, Input } from "../../ui/primitives";
import { Trouble } from "../work/detail-parts";
import { LeftoverSteps, useLeftovers } from "./EndRows";
import { ciState, mergeState, mergeWarnings } from "./flow-words";
import { Check, Done, Reading, sentBy, useTyped, Warnings } from "./form-parts";
import { keepMergeChoice, mergeChoice, METHODS } from "./merge-choice";
import { flowRow } from "./next-focus";
import { pullNow } from "./use-step";
import { useTaskOf } from "./workspace-of";

export function MergeDialog({ workspace, task, onClose }: { workspace: string; task?: string; onClose: () => void }) {
  const { data: flow } = useWorkspaceFlow(workspace);
  const { repository, view } = usePull(flow);
  const [busy, setBusy] = useState(false);
  /** It was merged here, and not before the dialog opened. What GitHub says of it can be a moment late. */
  const [merged, setMerged] = useState(false);
  const pull = view?.pull;
  const body = (): ReactNode => {
    if (!flow || !view || !repository) return <Reading>PR을 확인하는 중…</Reading>;
    // The answer to the merge arrives in the store before the form has heard of it.
    if (pull && !merged && (pull.state === "open" || busy)) {
      return (
        <MergeForm
          key={`${pull.repository}#${pull.number}`}
          workspace={workspace}
          flow={flow}
          repository={repository}
          pull={pull}
          busy={busy}
          setBusy={setBusy}
          onMerged={() => setMerged(true)}
          onClose={onClose}
        />
      );
    }
    if (pull && (merged || pull.state === "merged")) return <Merged workspace={workspace} flow={flow} pull={pull} task={task} here={merged} onClose={onClose} />;
    return <p className="text-[13px] text-dim">이 브랜치에 열린 PR이 없습니다.</p>;
  };
  return (
    <Modal
      open
      onOpenChange={() => !busy && onClose()}
      title="PR 병합"
      description={pull && `${pull.repository}#${pull.number} ${pull.title}`}
      // The button that opened it is gone with the merge.
      returnFocus={(was) => was ?? flowRow("정리")}
    >
      {body()}
    </Modal>
  );
}

/** What is left to do is done from here as well. */
function Merged({ workspace, flow, pull, task: id, here, onClose }: { workspace: string; flow: WorkspaceFlow; pull: PullRequest; task?: string; here: boolean; onClose: () => void }) {
  const left = useLeftovers(workspace, flow, pull, useTaskOf(workspace, id));
  return (
    <Done onClose={onClose} next={<LeftoverSteps workspace={workspace} left={left} dialog />}>
      <p className="break-words">{here ? `${pull.base} 브랜치에 병합했습니다.` : "이미 병합한 PR입니다."}</p>
      {left.text && <p className="text-dim">{left.text}</p>}
    </Done>
  );
}

interface Props {
  workspace: string;
  flow: WorkspaceFlow;
  repository: PullRepository;
  pull: PullRequest;
  busy: boolean;
  setBusy: (busy: boolean) => void;
  onMerged: () => void;
  onClose: () => void;
}

function MergeForm({ workspace, flow, repository, pull, busy, setBusy, onMerged, onClose }: Props) {
  const [last] = useState(() => mergeChoice(repository.name, repository.methods));
  const [method, setMethod] = useState(last.methods[0]);
  const [remove, setRemove] = useState(last.deleteBranch);
  const [head, setHead] = useState(pull.head);
  const [error, setError] = useState("");
  const typed = useTyped<"title" | "body">(`merge:${pull.repository}#${pull.number}`);
  const title = typed.fields.title ?? `${pull.title} (#${pull.number})`;
  const text = typed.fields.body ?? "";
  const { can, mark, text: state } = mergeState(pull, repository);
  const moved = pull.head !== head;
  const words = method !== "rebase";
  const deletes = !repository.deletes && remove;

  async function merge() {
    if (busy || !can || moved || !method) return;
    setBusy(true);
    setError("");
    try {
      pullsArrived(await mergePull(workspace, { number: pull.number, head, method, ...(words && { title: title.trim(), body: text.trim() }), deleteBranch: deletes || undefined }, pull.repository));
      return done();
    } catch (err) {
      const now = await pullNow(workspace, pull.repository);
      if (now?.number === pull.number && now.state === "merged") return done();
      setError(refusalText(err, "응답을 받지 못했습니다. 다시 누르면 병합됐는지 확인하고, 두 번 병합하지 않습니다."));
    }
    setBusy(false);
  }

  function done() {
    keepMergeChoice(repository.name, { method, deleteBranch: remove });
    typed.forget();
    void workspaceFlow.reload(workspace);
    onMerged();
    setBusy(false);
  }

  if (!method) return <p className="text-[13px] text-dim">이 저장소에서 쓸 수 있는 병합 방식을 읽지 못했습니다. 카드에서 새로고침한 뒤 다시 여세요.</p>;
  return (
    <form className="space-y-3.5" {...sentBy(() => void merge())}>
      {typed.note}
      <p className="break-words text-[12.5px] text-dim">
        <span className="font-mono text-text">{pull.branch}</span> 브랜치를 <span className="font-mono text-text">{pull.base}</span> 브랜치에 병합합니다.
        {ciState(pull) === "passed" && " CI를 통과했습니다."}
      </p>
      <Warnings>{[...(mark === "ok" ? [] : [state]), ...mergeWarnings(flow, pull)]}</Warnings>
      <div className="space-y-1.5">
        <div className="flex flex-wrap gap-1.5" role="radiogroup" aria-label="병합 방식">
          {last.methods.map((m) => (
            <Choice key={m} checked={m === method} disabled={busy} onClick={() => setMethod(m)}>
              {METHODS[m].name}
            </Choice>
          ))}
        </div>
        <p className="text-[12px] text-dim">{METHODS[method].does}</p>
      </div>
      {words && (
        <>
          <Field label="커밋 제목">
            <Input value={title} disabled={busy} onChange={(e) => typed.type({ title: e.target.value })} />
          </Field>
          <Field label="커밋 내용 (선택)">
            <TextArea rows={3} value={text} disabled={busy} placeholder="비워 두면 GitHub의 기본 내용을 씁니다." onChange={(e) => typed.type({ body: e.target.value })} />
          </Field>
        </>
      )}
      {repository.deletes ? (
        <p className="text-[12px] text-dim">병합한 뒤 GitHub가 {pull.branch} 브랜치를 지웁니다.</p>
      ) : (
        <Check checked={remove} disabled={busy} onChange={setRemove}>
          <span className="min-w-0 break-words">병합한 뒤 GitHub에서 {pull.branch} 브랜치 삭제</span>
        </Check>
      )}
      {moved && !busy && <Trouble quiet text="그사이 PR에 새 커밋이 올라왔습니다. 확인한 뒤 병합하세요." action="새 커밋도 병합" onAction={() => setHead(pull.head)} />}
      <FormError>{error}</FormError>
      <DialogActions>
        <span className="mr-auto text-[12px] text-faint pointer-coarse:hidden">{shortcutLabel("Enter")}로 병합</span>
        <Button variant="ghost" disabled={busy} onClick={onClose}>
          취소
        </Button>
        <Button variant="primary" disabled={busy || !can || moved} onClick={() => void merge()}>
          <GitMerge size={13} aria-hidden /> {busy ? "병합하는 중…" : "병합"}
        </Button>
      </DialogActions>
    </form>
  );
}
