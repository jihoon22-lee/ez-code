// Writes down where the work of a session stands, so that another session can
// go on with it: ez-code notes what it can tell, the session adds the rest.
import { useRef, useState } from "react";
import { NotebookPen, Send } from "lucide-react";
import { handOff, type HandoffAnswer } from "../../lib/work";
import { newRequestID } from "../../request-id";
import { useAppStore } from "../../store/app-store";
import { useUI } from "../../store/ui-store";
import { useWork } from "../../store/work";
import { refusalText } from "../../store/work-actions";
import { DialogActions, Modal } from "../../ui/dialog";
import { FormError } from "../../ui/form";
import { Button } from "../../ui/primitives";
import { SessionLine } from "./parts";

export function HandoffDialog({ session: key, onClose }: { session: string; onClose: () => void }) {
  const session = useAppStore((s) => s.sessionsByKey[key]);
  const provider = useAppStore((s) => s.providers.find((p) => p.id === s.sessionsByKey[key]?.provider));
  const [made, setMade] = useState<HandoffAnswer>();
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const request = useRef("");
  const task = useWork((s) => s.tasks.find((t) => t.id === made?.task));
  const tools = provider?.pluginPolicy !== "disabled";

  async function make() {
    if (busy) return;
    request.current ||= newRequestID();
    setBusy(true);
    setError("");
    try {
      setMade(await handOff(key, request.current));
    } catch (err) {
      setError(refusalText(err, "응답을 받지 못했습니다. 다시 누르면 이미 만든 노트를 찾아 보여 주고, 두 번 만들지 않습니다."));
    }
    setBusy(false);
  }

  /** The task it was about goes to a new session; other work becomes a task first. */
  function goOn({ note }: HandoffAnswer) {
    const ui = useUI.getState();
    if (task) return ui.setWorkDialog({ kind: "assign", task, fresh: true });
    ui.setWorkDialog({ kind: "new", project: session?.project, draft: { title: session?.title ?? note.title, links: [{ kind: "note", target: note.id, label: note.title }] } });
  }

  return (
    <Modal open onOpenChange={() => !busy && onClose()} title="인계 노트" description={session?.title} className="max-w-xl">
      <div className="space-y-3.5 text-[12.5px] leading-relaxed">
        {made ? (
          <>
            <p role="status" className="text-text">‘{made.note.title}’ 메모를 만들었습니다.</p>
            {made.asked ? (
              <div className="space-y-1.5 rounded-lg border border-border bg-bg px-3 py-2.5">
                <p className="text-dim">세션에 설명을 덧붙여 달라고 했습니다. 아래 작업이 끝난 뒤에 이어 가면 설명까지 전달됩니다.</p>
                <SessionLine sessionKey={key} />
              </div>
            ) : (
              <p className="text-dim">이 세션에는 메모를 쓰는 도구가 없어 ez-code가 확인한 사실만 적었습니다.</p>
            )}
          </>
        ) : (
          <>
            <p className="text-dim">다른 세션이 이 일을 이어서 할 수 있게 지금 상태를 메모로 남깁니다. 작업 경로와 브랜치, 바뀐 파일, 마지막 검사 결과, 남은 계획과 완료 조건은 ez-code가 확인해 적습니다.</p>
            <p className="text-dim">
              {tools
                ? "그다음 이 세션에 메시지를 하나 보내, 왜 그렇게 했는지와 다음에 할 일을 덧붙이게 합니다."
                : "이 세션의 Provider는 ez-code 도구가 꺼져 있어 세션의 설명은 덧붙지 않습니다."}
            </p>
          </>
        )}
        <FormError>{error}</FormError>
        <DialogActions>
          {made ? (
            <>
              <Button
                onClick={() => {
                  onClose();
                  useUI.getState().openWork(undefined, { kind: "note", project: session?.project ?? "", id: made.note.id });
                }}
              >
                메모 열기
              </Button>
              <Button variant="primary" disabled={Boolean(made.task) && !task} onClick={() => goOn(made)}>
                <Send size={13} aria-hidden /> 새 세션에 이어서
              </Button>
            </>
          ) : (
            <>
              <Button variant="ghost" disabled={busy} onClick={onClose}>
                취소
              </Button>
              <Button variant="primary" disabled={busy || !session} onClick={() => void make()} autoFocus>
                <NotebookPen size={13} aria-hidden /> {busy ? "확인하는 중…" : "인계 노트 만들기"}
              </Button>
            </>
          )}
        </DialogActions>
      </div>
    </Modal>
  );
}
