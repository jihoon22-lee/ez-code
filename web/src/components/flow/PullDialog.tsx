// Making a pull request of a Workspace's branch. What is not committed goes
// with it if the user wants, and the Daemon pushes the branch.
import { useEffect, useState, type ReactNode } from "react";
import { GitPullRequest } from "lucide-react";
import { githubHost } from "../../lib/github-host";
import { createPull, type PullRequest } from "../../lib/flow";
import { shortcutLabel } from "../../lib/shortcuts";
import { fetchTask } from "../../lib/work";
import { pullsArrived, usePull, useWorkspaceFlow, workspaceFlow } from "../../store/flow";
import { useUI } from "../../store/ui-store";
import { refusalText } from "../../store/work-actions";
import { useWorkspaceGit } from "../../store/workspace-git";
import { DialogActions, Modal } from "../../ui/dialog";
import { Field, FormError, TextArea } from "../../ui/form";
import { Button, Input, Select } from "../../ui/primitives";
import { Trouble } from "../work/detail-parts";
import { checkWarnings, filesText } from "./flow-words";
import { Check, Done, Reading, sentBy, useTyped, Warnings } from "./form-parts";
import { basesOf, bodyOfTask, noPull, stepsText } from "./pull-draft";
import { PullLink } from "./PullRow";
import { flowRow } from "./next-focus";
import { pullNow } from "./use-step";
import { useTaskOf } from "./workspace-of";

const LOST = "응답을 받지 못했습니다. 다시 누르면 하던 일을 이어서 하고, PR을 두 번 만들지 않습니다.";

/** `card`: the task whose card it was opened from. */
export function PullDialog({ workspace, task: id, card, onClose }: { workspace: string; task?: string; card?: string; onClose: () => void }) {
  const { data: flow, error: unread } = useWorkspaceFlow(workspace);
  const { view } = usePull(flow);
  const { data: git } = useWorkspaceGit(workspace);
  const task = useTaskOf(workspace, id);
  const body = useTaskBody(task);
  const typed = useTyped<"title" | "body" | "commit" | "base">(`pull:${workspace}`);
  const [draft, setDraft] = useState(false);
  const [withOpen, setWithOpen] = useState(true);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  /** GitHub may not have it on its list yet. */
  const [made, setMade] = useState<{ pull?: PullRequest }>();

  const open = flow?.open.files ? flow.open : undefined;
  const bases = flow ? basesOf(flow, git?.branches) : [];
  const title = typed.fields.title ?? task?.title ?? flow?.commits?.[0]?.subject ?? "";
  const text = typed.fields.body ?? body.text;
  const commit = open && withOpen ? (typed.fields.commit ?? title) : undefined;
  const base = bases.find((b) => b === typed.fields.base) ?? bases[0] ?? "";
  const there = view?.pull?.state === "open" ? view.pull : undefined;
  const no = flow && noPull(flow);
  // Sent now, it would go without what the task says.
  const early = body.busy && typed.fields.body === undefined;

  async function make() {
    if (busy || early || !flow || no) return;
    if (!title.trim()) return setError("제목을 입력하세요.");
    if (commit !== undefined && !commit.trim()) return setError("커밋 메시지를 입력하세요.");
    if (commit === undefined && !flow.ahead) return setError("커밋이 없으면 PR을 만들 수 없습니다. 커밋하지 않은 파일을 함께 커밋하세요.");
    setBusy(true);
    setError("");
    try {
      const update = await createPull(workspace, { title: title.trim(), body: text, base, draft: draft || undefined, commit: commit?.trim() }, flow.repository);
      pullsArrived(update);
      done(update.pulls[0]?.pull);
    } catch (err) {
      // It may be there all the same: the answer got lost, or came before GitHub's list had it.
      const pull = await pullNow(workspace, flow.repository);
      if (pull?.state === "open") done(pull);
      else setError(refusalText(err, LOST));
    }
    setBusy(false);
    void workspaceFlow.reload(workspace);
  }

  function done(pull: PullRequest | undefined) {
    typed.forget();
    setMade({ pull });
  }

  const shell = (children: ReactNode) => (
    <Modal
      open
      onOpenChange={() => !busy && onClose()}
      title="PR 만들기"
      description={flow?.repository}
      className="max-w-xl"
      // The button that opened it is gone with the pull request.
      returnFocus={(was) => was ?? flowRow("PR")}
    >
      {children}
    </Modal>
  );
  if (made) {
    return shell(
      <Done
        onClose={onClose}
        next={
          <Button
            variant="primary"
            onClick={() => {
              onClose();
              useUI.getState().showFlowRow(workspace, "CI", card);
            }}
          >
            CI 보기
          </Button>
        }
      >
        <p>{draft ? "초안 PR을 만들었습니다." : "PR을 만들었습니다."}</p>
        {made.pull && <PullLink pull={made.pull} />}
      </Done>,
    );
  }
  if (!flow) {
    return shell(
      unread ? (
        <Trouble text={`변경을 읽지 못했습니다. ${refusalText(unread)}`} action="다시 시도" onAction={() => void workspaceFlow.reload(workspace)} />
      ) : (
        <Reading>변경을 확인하는 중…</Reading>
      ),
    );
  }
  if (no) return shell(<p className="text-[13px] text-dim">{no}</p>);
  if (there && !busy) return shell(<p className="text-[13px] text-dim">이 브랜치에 열린 PR이 이미 있습니다: #{there.number} {there.title}. 커밋을 푸시하면 그 PR에 들어갑니다.</p>);

  return shell(
    <form className="space-y-3.5" {...sentBy(() => void make())}>
      {typed.note}
      <Field label="제목">
        <Input autoFocus value={title} maxLength={256} disabled={busy} onChange={(e) => typed.type({ title: e.target.value })} />
      </Field>
      <Field label="설명 (Markdown)">
        <TextArea rows={8} value={text} disabled={busy} placeholder={body.busy ? "작업 내용을 읽는 중…" : undefined} onChange={(e) => typed.type({ body: e.target.value })} />
      </Field>
      {body.error && typed.fields.body === undefined && <Trouble text={`작업 내용을 읽지 못했습니다. ${body.error}`} action="다시 시도" onAction={body.again} />}
      <div className="flex flex-wrap items-end gap-x-4 gap-y-2">
        <Field label="기준 브랜치" className="w-56">
          <Select className="w-full" value={base} disabled={busy} onChange={(e) => typed.type({ base: e.target.value })}>
            {bases.map((b) => (
              <option key={b}>{b}</option>
            ))}
          </Select>
        </Field>
        <Check checked={draft} disabled={busy} onChange={setDraft}>
          초안으로 만들기
        </Check>
      </div>
      {open && (
        <div className="space-y-1.5">
          <Check checked={withOpen} disabled={busy} onChange={setWithOpen}>
            커밋하지 않은 {filesText(open)} 모두 커밋하기
          </Check>
          {withOpen ? (
            <Field label="커밋 메시지" className="pl-5.5">
              <TextArea rows={2} value={commit} disabled={busy} onChange={(e) => typed.type({ commit: e.target.value })} />
            </Field>
          ) : (
            <p className="pl-5.5 text-[12px] text-dim">커밋하지 않은 내용은 여기에 남고 PR에 들어가지 않습니다.</p>
          )}
        </div>
      )}
      <Warnings>{checkWarnings(flow.checks)}</Warnings>
      <div className="space-y-1 text-[12.5px] text-dim">
        <p>{stepsText(flow, { commit: commit !== undefined, draft })}</p>
        {!flow.login && <p>이 프로젝트의 {githubHost(flow.repository)} 연결도 켜집니다. ez-code가 해당 서버의 gh 로그인으로 PR과 CI를 자동 조회합니다.</p>}
      </div>
      <FormError>{error}</FormError>
      <DialogActions>
        <span className="mr-auto text-[12px] text-faint pointer-coarse:hidden">{shortcutLabel("Enter")}로 만들기</span>
        <Button variant="ghost" disabled={busy} onClick={onClose}>
          취소
        </Button>
        <Button variant="primary" disabled={busy || early} onClick={() => void make()}>
          <GitPullRequest size={13} aria-hidden /> {busy ? "만드는 중…" : "PR 만들기"}
        </Button>
      </DialogActions>
    </form>,
  );
}

/** What the task says. The list of tasks has no texts: they are read here. */
function useTaskBody(task: { project: string; id: string } | undefined) {
  const [state, setState] = useState({ of: "", text: "", error: "" });
  const [turn, setTurn] = useState(0);
  const { project, id = "" } = task ?? {};
  useEffect(() => {
    if (!project || !id) return;
    const abort = new AbortController();
    fetchTask(project, id, abort.signal).then(
      (found) => setState({ of: id, text: bodyOfTask(found), error: "" }),
      (err) => !abort.signal.aborted && setState({ of: id, text: "", error: refusalText(err) }),
    );
    return () => abort.abort();
  }, [project, id, turn]);
  return { ...state, busy: state.of !== id, again: () => setTurn((n) => n + 1) };
}
