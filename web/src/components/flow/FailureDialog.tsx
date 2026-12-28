// A failed check goes back to the agent: a prompt with the end of its log, to
// be read, changed and sent by the user.
import { useEffect, useState } from "react";
import { Send } from "lucide-react";
import { fetchFailure, type CheckFailure, type PullCheck } from "../../lib/flow";
import { shortcutLabel } from "../../lib/shortcuts";
import { createSender, SEND_LOST } from "../../store/send-to-session";
import { refusalText } from "../../store/work-actions";
import { DialogActions, Modal } from "../../ui/dialog";
import { Field, FormError, TextArea } from "../../ui/form";
import { Button } from "../../ui/primitives";
import { Trouble } from "../work/detail-parts";
import { Reading, sentBy, useTyped } from "./form-parts";
import { SessionChoice } from "./SessionChoice";

export function FailureDialog({ workspace, repository, number, check, session = "", onClose }: { workspace: string; repository?: string; number: number; check: PullCheck; session?: string; onClose: () => void }) {
  const { data, error: unread, again } = useFailure(workspace, number, check, repository);
  const typed = useTyped<"text">(`failure:${workspace}/${repository ?? ""}#${number}/${check.job ?? `${check.workflow ?? ""}/${check.name}`}`);
  const [to, setTo] = useState(session);
  const [send] = useState(createSender);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const text = typed.fields.text ?? data?.text;
  const ready = Boolean(text?.trim() && to);

  async function give() {
    if (busy || !text || !ready) return;
    setBusy(true);
    setError("");
    try {
      await send(to, text, "실패한 검사를 세션에 보냈습니다");
      typed.forget();
      onClose();
    } catch (err) {
      setError(refusalText(err, SEND_LOST));
      setBusy(false);
    }
  }

  const name = check.workflow ? `${check.workflow} / ${check.name}` : check.name;
  return (
    <Modal open onOpenChange={() => !busy && onClose()} title="실패한 검사 고치게 하기" description={`PR #${number}, ${name}`} className="sm:max-w-2xl">
      {text === undefined ? (
        unread ? (
          <Trouble text={`검사 내용을 읽지 못했습니다. ${unread}`} action="다시 시도" onAction={again} />
        ) : (
          <Reading>GitHub에서 검사의 로그를 읽는 중…</Reading>
        )
      ) : (
        <form className="space-y-3.5" {...sentBy(() => void give())}>
          {typed.note}
          <p className="text-[12.5px] text-dim">
            아직 보내지 않았습니다. {data && about(data)}
          </p>
          <Field label="보낼 메시지">
            <TextArea rows={14} value={text} disabled={busy} spellCheck={false} className="font-mono text-[12px]" onChange={(e) => typed.type({ text: e.target.value })} />
          </Field>
          <SessionChoice workspace={workspace} value={to} onChange={setTo} />
          <FormError>{error}</FormError>
          <DialogActions>
            <span className="mr-auto text-[12px] text-faint pointer-coarse:hidden">{shortcutLabel("Enter")}로 보내기</span>
            <Button variant="ghost" disabled={busy} onClick={onClose}>
              취소
            </Button>
            <Button variant="primary" disabled={busy || !ready} onClick={() => void give()}>
              <Send size={13} aria-hidden /> {busy ? "보내는 중…" : "보내기"}
            </Button>
          </DialogActions>
        </form>
      )}
    </Modal>
  );
}

/** Where the text is from: the log is what other people's code has printed. */
function about({ log, cut }: CheckFailure): string {
  if (!log) return "이 검사의 로그는 GitHub에서 읽을 수 없어 넣지 못했습니다. 검사 페이지에서 확인할 수 있습니다.";
  return `로그는 CI가 출력한 외부 글입니다. ${cut ? "길어서 끝부분만 넣었습니다. " : ""}비밀 값이나 엉뚱한 지시가 없는지 확인하고 보내세요.`;
}

function useFailure(workspace: string, number: number, check: PullCheck, repository?: string) {
  const [state, setState] = useState<{ data?: CheckFailure; error: string }>({ error: "" });
  const [turn, setTurn] = useState(0);
  // The object is a new one with each reading of the pull request; the dialog stays with what it was opened for.
  const [asked] = useState(check);
  useEffect(() => {
    const abort = new AbortController();
    fetchFailure(workspace, number, asked, abort.signal, repository).then(
      (data) => setState({ data, error: "" }),
      (err) => !abort.signal.aborted && setState({ error: refusalText(err) }),
    );
    return () => abort.abort();
  }, [workspace, number, asked, turn, repository]);
  const again = () => {
    setState({ error: "" });
    setTurn((n) => n + 1);
  };
  return { ...state, again };
}
