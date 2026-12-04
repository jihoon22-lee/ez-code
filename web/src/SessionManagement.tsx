import { useRef, useState } from "react";
import { api, type Session, type Provider } from "./state";
import { Dialog, DialogContent } from "./ui/dialog";
export const sessionOperations = {
  rename: "세션 이름 변경",
  fork: "대화 분기",
  archive: "ez-code에 보관",
  restore: "보관 해제",
  delete: "Native 세션 삭제",
} as const;
export type SessionOperation = keyof typeof sessionOperations;
export function SessionManagement({
  session,
  provider,
  generation,
  action,
  close,
  open,
}: {
  session: Session;
  provider: Provider;
  generation: string;
  action: SessionOperation;
  close: () => void;
  open: (key: string) => void;
}) {
  const [title, setTitle] = useState(action === "rename" ? session.title : "");
  const [message, setMessage] = useState("");
  const lock = useRef(false);
  const [busy, setBusy] = useState(false);
  const [uncertain, setUncertain] = useState(false);
  async function submit() {
    if (lock.current || uncertain) return;
    lock.current = true;
    setBusy(true);
    setMessage("");
    try {
      const response = await api<{ key?: string }>(
        "/api/sessions/" + encodeURIComponent(session.key) + "/manage",
        {
          action,
          title,
          project: session.project,
          workspace: session.workspace,
          generation,
          epoch: provider.epoch,
        },
      );
      close();
      if (action === "fork" && response?.key) open(response.key);
    } catch (error) {
      const known = !!(
        error &&
        typeof error === "object" &&
        "status" in error &&
        typeof error.status === "number" &&
        error.status >= 400 &&
        error.status < 500
      );
      setUncertain(!known);
      setMessage(
        known && error instanceof Error
          ? error.message
          : "작업 결과를 확인할 수 없습니다. 세션 목록에서 상태를 확인하세요.",
      );
    } finally {
      lock.current = false;
      setBusy(false);
    }
  }
  return (
    <Dialog
      open
      onOpenChange={(v) => {
        if (!v && !busy) close();
      }}
    >
      <DialogContent title={sessionOperations[action]} className="modal">
        <form
          onSubmit={(e) => {
            e.preventDefault();
            void submit();
          }}
        >
          <p>
            {session.title} · {provider.name} {provider.version}
          </p>
          {action === "rename" && (
            <label>
              새 세션 이름
              <input
                autoFocus
                required
                value={title}
                onChange={(e) => setTitle(e.target.value)}
                maxLength={240}
              />
            </label>
          )}
          {action === "delete" && (
            <>
              <p>
                이 Provider의 세션과 대화 이력을 영구 삭제합니다. 확인하려면
                현재 이름을 입력하세요.
              </p>
              <label>
                삭제할 세션 이름
                <input
                  autoFocus
                  value={title}
                  onChange={(e) => setTitle(e.target.value)}
                  autoComplete="off"
                />
              </label>
            </>
          )}
          {action === "fork" && (
            <p>
              현재 대화 이력으로 같은 Workspace와 Provider에 새 세션을 만듭니다.
            </p>
          )}
          {action === "archive" && (
            <p>
              프로젝트 트리에서 접어 두고 보관함에서 다시 열 수 있습니다. Native
              대화 이력은 보존됩니다.
            </p>
          )}
          {action === "restore" && <p>프로젝트 트리에 다시 표시합니다.</p>}
          {message && <p role="alert">{message}</p>}
          <div className="actions">
            <button type="button" disabled={busy} onClick={close}>
              닫기
            </button>
            <button
              className={action === "delete" ? "danger" : "primary"}
              disabled={
                busy ||
                uncertain ||
                (action === "delete" && title !== session.title) ||
                (action === "rename" && !title.trim())
              }
            >
              {sessionOperations[action]}
            </button>
          </div>
        </form>
      </DialogContent>
    </Dialog>
  );
}
