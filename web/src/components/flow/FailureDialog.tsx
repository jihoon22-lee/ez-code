// A failed check goes back to the agent: a prompt with the end of its output,
// to be read, changed and sent by the user.
import { useEffect, useState } from "react";
import { Send } from "lucide-react";
import type { CheckFailure } from "../../lib/flow";
import { shortcutLabel } from "../../lib/shortcuts";
import { createSender, SEND_LOST } from "../../store/send-to-session";
import type { FailedCheck } from "../../store/ui/flow";
import { refusalText } from "../../store/work-actions";
import { DialogActions, Modal } from "../../ui/dialog";
import { Field, FormError, TextArea } from "../../ui/form";
import { Button } from "../../ui/primitives";
import { Trouble } from "../work/detail-parts";
import { failureKey, failureSent, failureWords, readFailure } from "./failed-check";
import { Reading, sentBy, useTyped } from "./form-parts";
import { SessionChoice } from "./SessionChoice";

export function FailureDialog({ workspace, failed: now, session = "", onClose }: { workspace: string; failed: FailedCheck; session?: string; onClose: () => void }) {
  // The object is a new one with each reading of the card; the dialog stays with what it was opened for.
  const [failed] = useState(now);
  const words = failureWords(failed);
  const { data, error: unread, again } = useFailure(workspace, failed);
  const typed = useTyped<"text">(`failure:${workspace}/${failureKey(failed)}`);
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
      failureSent(failed);
      typed.forget();
      onClose();
    } catch (err) {
      setError(refusalText(err, SEND_LOST));
      setBusy(false);
    }
  }

  return (
    <Modal open onOpenChange={() => !busy && onClose()} title="실패한 검사 고치게 하기" description={words.name} className="sm:max-w-2xl">
      {text === undefined ? (
        unread ? (
          <Trouble text={`검사 내용을 읽지 못했습니다. ${unread}`} action="다시 시도" onAction={again} />
        ) : (
          <Reading>{words.reading}</Reading>
        )
      ) : (
        <form className="space-y-3.5" {...sentBy(() => void give())}>
          {typed.note}
          <p className="text-[12.5px] text-dim">
            아직 보내지 않았습니다. {data && (data.log ? `${words.said} ${data.cut ? "길어서 끝부분만 넣었습니다. " : ""}비밀 값이나 엉뚱한 지시가 없는지 확인하고 보내세요.` : words.none)}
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

function useFailure(workspace: string, failed: FailedCheck) {
  const [state, setState] = useState<{ data?: CheckFailure; error: string }>({ error: "" });
  const [turn, setTurn] = useState(0);
  useEffect(() => {
    const abort = new AbortController();
    readFailure(workspace, failed, abort.signal).then(
      (data) => setState({ data, error: "" }),
      (err) => !abort.signal.aborted && setState({ error: refusalText(err) }),
    );
    return () => abort.abort();
  }, [workspace, failed, turn]);
  const again = () => {
    setState({ error: "" });
    setTurn((n) => n + 1);
  };
  return { ...state, again };
}
