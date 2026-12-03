import { useState } from "react";
import { Dialog, DialogContent } from "./ui/dialog";
import { running, type Project, type Session } from "./state";
export function Unregister({
  project,
  sessions,
  close,
  removed,
}: {
  project: Project;
  sessions: Session[];
  close: () => void;
  removed: () => void;
}) {
  const [error, setError] = useState(""),
    [busy, setBusy] = useState(false);
  const blockers = sessions.filter(
    (s) =>
      s.project === project.id &&
      (running(s.status) || s.attention?.permissions || s.attention?.questions),
  );
  return (
    <Dialog
      open
      onOpenChange={(open) => {
        if (!open && !busy) close();
      }}
    >
      <DialogContent title={project.name + " 등록 해제"}>
        <p className="unregister-info">
          등록 목록에서 프로젝트를 제거합니다. 로컬 파일, Git 저장소와 OpenCode
          대화 기록은 보존됩니다.
        </p>
        {blockers.length > 0 && (
          <div role="status">
            <p>작업 종료 또는 응답 후 해제할 수 있습니다.</p>
            <ul>
              {blockers.map((s) => (
                <li key={s.key}>
                  {s.title} ·{" "}
                  {running(s.status)
                    ? "실행 중"
                    : "승인 " +
                      s.attention.permissions +
                      " · 질문 " +
                      s.attention.questions}
                </li>
              ))}
            </ul>
          </div>
        )}
        {error && <p role="alert">{error}</p>}
        <div className="dialog-actions">
          <button onClick={close} disabled={busy}>
            닫기
          </button>
          <button
            className="primary"
            disabled={busy || !!blockers.length}
            onClick={async () => {
              setBusy(true);
              try {
                const res = await fetch(
                  "/api/projects/" + encodeURIComponent(project.id),
                  { method: "DELETE" },
                );
                if (!res.ok) throw Error((await res.text()).trim());
                removed();
              } catch (e) {
                setError(e instanceof Error ? e.message : "등록 해제 실패");
              } finally {
                setBusy(false);
              }
            }}
          >
            등록 해제 확인
          </button>
        </div>
      </DialogContent>
    </Dialog>
  );
}
