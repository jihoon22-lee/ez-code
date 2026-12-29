import { api, ApiError, assertSessionStore } from "./api";
import { buildNativePromptBody, buildQueueMutation, parseQueueResponse } from "./contracts";
import { receiptOutcome } from "./conversation-state";
import { WORKSPACE_PREPARING } from "./flow";
import type { Session } from "./types";
import { newRequestID } from "../request-id";

interface SourceMessage { role: string; text?: string }
export interface ContextPreview { text: string; short: boolean; count: number }

export function previewOf(messages: SourceMessage[], compare: boolean): ContextPreview {
  if (compare) {
    const text = [...messages].reverse().find((m) => m.role === "user")?.text?.trim() ?? "";
    return { text, count: text ? 1 : 0, short: false };
  }
  const parts = messages.slice(-4).filter((m) => (m.role === "user" || m.role === "assistant") && m.text?.trim());
  let short = false;
  const shown = parts.map((m) => {
    const points = Array.from(m.text!);
    const cut = points.length > 350;
    short ||= cut;
    return `${m.role === "user" ? "사용자" : "에이전트"} · ${points.slice(0, 350).join("")}${cut ? "…" : ""}`;
  });
  return { text: shown.join("\n\n"), short, count: shown.length };
}

export function collaborationTitle(prefix: string, title: string) {
  const bytes = new TextEncoder();
  let out = "";
  for (const char of prefix + title) {
    if (bytes.encode(out + char).length > 240) break;
    out += char;
  }
  return out;
}

export interface Destination {
  session: Pick<Session, "project" | "workspace" | "key">;
  scope: string;
  epoch: string;
  generation: string;
}
export interface Attempt { id: string; queued: boolean }
export type Delivery =
  | { state: "accepted" | "queued" }
  | { state: "rejected"; reason: string }
  | { state: "unknown"; attempt: Attempt };

function base(dst: Destination) {
  assertSessionStore(dst.session.key, dst.scope);
  return `/api/sessions/${encodeURIComponent(dst.session.key)}`;
}

async function inQueue(dst: Destination, id: string) {
  const answer = await api<unknown>(base(dst) + "/queue", { sessionStore: dst.scope });
  if (!Array.isArray(answer) && !Array.isArray((answer as { items?: unknown })?.items)) throw new Error("대기열 응답을 확인하지 못했습니다.");
  return parseQueueResponse(answer).some((row) => row.id === id);
}

// Never resend on a lost response. Check both the queue and the receipt.
// An unseen ID must be fenced before another attempt can take its place.
export async function checkDelivery(dst: Destination, attempt: Attempt): Promise<Delivery> {
  const unknown = { state: "unknown", attempt } as const;
  try {
    if (attempt.queued && await inQueue(dst, attempt.id)) return { state: "queued" };
    const path = base(dst) + "/prompt-receipts/" + encodeURIComponent(attempt.id);
    const options = { sessionStore: dst.scope };
    const value = await api(path, options);
    if (!value) return unknown;
    let outcome = receiptOutcome(value);
    if (outcome.unseen) {
      assertSessionStore(dst.session.key, dst.scope);
      const fenced = await api(path + "/abandon", { ...options, method: "POST", body: {} });
      if (!fenced) return unknown;
      outcome = receiptOutcome(fenced);
    }
    if (outcome.state === "accepted") return { state: "accepted" };
    if (attempt.queued && await inQueue(dst, attempt.id)) return { state: "queued" };
    if (outcome.state !== "failed" || outcome.unseen) return unknown;
    return { state: "rejected", reason: outcome.error ?? "메시지가 전달되지 않았습니다." };
  } catch {
    return unknown;
  }
}

const refused = (err: unknown): err is ApiError =>
  err instanceof ApiError && err.status >= 400 && err.status < 500 && err.status !== 408 && err.status !== 429;

export async function deliverFirst(dst: Destination, text: string, current: () => boolean): Promise<Delivery> {
  const { session, scope: sessionStore, epoch, generation } = dst;
  const attempt = { id: newRequestID(), queued: false };
  try {
    const result = receiptOutcome(await api(base(dst) + "/prompt", {
      method: "POST", sessionStore,
      body: buildNativePromptBody({ text, requestId: attempt.id, session, epoch, generation }),
    }));
    if (result.state === "accepted") return { state: "accepted" };
    if (result.state === "failed" && !result.unseen) return { state: "rejected", reason: result.error ?? "메시지가 전달되지 않았습니다." };
  } catch (err) {
    if (refused(err)) {
      if (err.code !== WORKSPACE_PREPARING || !current()) return { state: "rejected", reason: err.message };
      const queued = { id: newRequestID(), queued: true };
      try {
        await api(base(dst) + "/queue", {
          method: "POST", sessionStore,
          body: buildQueueMutation({ id: queued.id, action: "add", session, epoch, generation, text }),
        });
        return { state: "queued" };
      } catch (error) {
        if (refused(error)) return { state: "rejected", reason: error.message };
        return checkDelivery(dst, queued);
      }
    }
  }
  return checkDelivery(dst, attempt);
}
