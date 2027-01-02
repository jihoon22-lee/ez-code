import { useEffect, useState } from "react";
import { api, ApiError } from "../../../lib/api";
import type { ApplyResult, ImpactItem } from "../../../lib/extensions";
import { providerPath } from "../../../lib/extensions-api";
import { DialogActions, Modal } from "../../../ui/dialog";
import { Button } from "../../../ui/primitives";
import { AffectedSessions } from "../../AffectedSessions";

interface Review {
  affected: ImpactItem[];
  confirmation: string;
}

function reviewOf(raw: unknown): Review | undefined {
  const value = raw as Partial<Review> | undefined;
  if (!value?.confirmation || typeof value.confirmation !== "string" || !Array.isArray(value.affected) ||
    !value.affected.every((row) => row && typeof row.reason === "string")) return;
  return value as Review;
}

export function McpDeleteDialog({ provider, providerName, name, close, saved }: {
  provider: string;
  providerName: string;
  name: string;
  close: () => void;
  saved: (result?: ApplyResult) => void;
}) {
  const path = providerPath(provider, "mcp", name);
  const [review, setReview] = useState<Review>();
  const [error, setError] = useState("");
  const [refresh, setRefresh] = useState(0);
  const [deleting, setDeleting] = useState(false);
  useEffect(() => {
    const request = new AbortController();
    void api(path + "/delete-impact", { signal: request.signal }).then((value) => {
      if (request.signal.aborted) return;
      const result = reviewOf(value);
      if (result) setReview(result);
      else setError("영향받는 세션을 확인하지 못했습니다.");
    }).catch((err) => {
      if (!request.signal.aborted) setError(err instanceof ApiError ? err.message : "영향받는 세션을 확인하지 못했습니다.");
    });
    return () => request.abort();
  }, [path, refresh]);

  async function remove() {
    if (!review || deleting) return;
    setDeleting(true);
    try {
      const result = await api<{ apply?: ApplyResult }>(path + "?confirmation=" + encodeURIComponent(review.confirmation), { method: "DELETE" });
      saved(result.apply);
      close();
    } catch (err) {
      const changed = err instanceof ApiError && err.status === 409 ? reviewOf(err.payload) : undefined;
      setReview(changed);
      setError(changed ? "삭제 대상이나 적용 범위가 바뀌었거나 확인 시간이 지났습니다. 아래 내용을 다시 확인하세요."
        : err instanceof ApiError ? err.message : "삭제 결과를 확인하지 못했습니다. 현재 상태를 다시 확인하세요.");
      setDeleting(false);
    }
  }

  return (
    <Modal open onOpenChange={(open) => { if (!open && !deleting) close(); }} title={`${name} 서버를 삭제할까요?`}
      description={`ez-code 관리 설정에서 정의를 지우고 연결을 끊습니다. ${providerName} Provider를 쓰는 모든 프로젝트에서 사라집니다.`}>
      <div className="space-y-3 text-13">
        {error && <p role="alert" className="text-danger">{error}</p>}
        {review ? review.affected.length ? (
          <>
            <p>영향을 받는 세션 {review.affected.length}개 · 진행하면 도구 호출이 실패할 수 있습니다.</p>
            <AffectedSessions rows={review.affected} />
          </>
        ) : <p>지금 영향을 받는 세션이 없습니다.</p> : !error && <p role="status">영향받는 세션을 확인하고 있습니다.</p>}
        <DialogActions>
          <Button variant="ghost" disabled={deleting} onClick={close}>취소</Button>
          {error && !review ? <Button onClick={() => { setError(""); setRefresh((v) => v + 1); }}>다시 확인</Button>
            : <Button variant="danger" disabled={!review || deleting} onClick={() => void remove()}>{deleting ? "삭제 중…" : "삭제"}</Button>}
        </DialogActions>
      </div>
    </Modal>
  );
}
