// Keep the operation identity with its original owner until the daemon can
// prove delivery. Reconnecting browsers only read receipts.
export type PromptAttachment = { name:string; mime:string; data:string };
export type NativeReference = {kind: "agent"|"skill"|"file"|"command"; value: string; workspace: string};
export type PromptAttempt = {
  native?: {delivery?: "steer"; references?: NativeReference[]};
  attachments?: PromptAttachment[];
  id: string;
  text: string;
  project: string;
  workspace: string;
  epoch: string;
  generation: string;
};

export type PromptReceipt = {
  requestID: string;
  status: "unseen" | "uncertain" | "accepted" | "rejected";
};

const slot = (session: string) => "ez.prompt:" + session;
export function loadAttempt(session: string): PromptAttempt | undefined {
  const raw = localStorage.getItem(slot(session));
  if (!raw) return;
  const candidate = JSON.parse(raw);
  if (
    !candidate ||
    !/^[0-9a-f]{32}$/.test(candidate.id) ||
    !["text", "project", "workspace", "epoch", "generation"].every(
      (field) => typeof candidate[field] === "string",
    )
  )
    throw new Error("저장된 전송 정보를 확인할 수 없습니다.");
  return candidate;
}

export function storeAttempt(session: string, attempt: PromptAttempt) {
  localStorage.setItem(slot(session), JSON.stringify(attempt));
}

export function forgetAttempt(session: string, id: string) {
  if (loadAttempt(session)?.id === id) localStorage.removeItem(slot(session));
}
