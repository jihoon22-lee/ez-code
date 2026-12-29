import type { PendingEntry } from "./pending-prompts";

// Only the browser which held the original prompt can resume it. A paired
// browser can approve or reject the batch without inheriting that draft.
export interface WaitingTransfer {
  id: string;
  entry: PendingEntry;
}

export function approvedBody({ id, entry }: WaitingTransfer): Record<string, unknown> {
  const first = entry.sentBody;
  if (!first || first.requestId !== entry.requestId || !first.native) throw new Error("전달 요청 원문을 찾을 수 없습니다.");
  const body = { ...first, native: { ...first.native, grants: [id] } };
  // The user may have written a new draft while permission was pending.
  Reflect.deleteProperty(body, "clearDraft");
  return body;
}

export function transferStatus(status?: string) {
  switch (status) {
    case "approved": return "허용됨 · 이 메시지만 한 번 전송할 수 있습니다.";
    case "rejected": return "전달을 거절했습니다.";
    case "changed": return "자료가 바뀌었습니다. 다시 확인한 뒤 요청하세요.";
    case "used": return "이미 사용한 승인입니다.";
    default: return "요청이 만료됐거나 등록 상태가 변경되었습니다.";
  }
}
