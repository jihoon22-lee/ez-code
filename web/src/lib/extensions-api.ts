import { api, ApiError } from "./api";
import type { ImpactItem } from "./extensions";

export type AskImpact = (affected: ImpactItem[]) => Promise<boolean>;

/**
 * POST with the Daemon's active-work confirmation flow: a 409 carrying a
 * confirmation token lists the affected sessions; the request is repeated
 * with the token only when the user agrees. Returns null when declined.
 */
export async function postWithConfirmation<T>(url: string, body: Record<string, unknown>, ask: AskImpact): Promise<T | null> {
  return sendWithConfirmation<T>("POST", url, { ...body, confirmation: "" }, ask);
}

/**
 * Any method with the same flow. The token goes in the body, or for a DELETE
 * (no body) in the `confirmation` query parameter. A second 409 after
 * confirming (the affected sessions changed) is thrown to the caller.
 */
export async function sendWithConfirmation<T>(method: string, url: string, body: Record<string, unknown> | undefined, ask: AskImpact): Promise<T | null> {
  try {
    return await api<T>(url, { method, body });
  } catch (err) {
    const payload = err instanceof ApiError && err.status === 409 ? (err.payload as { confirmation?: string; affected?: ImpactItem[] } | undefined) : undefined;
    if (!payload?.confirmation) throw err;
    if (!(await ask(payload.affected ?? []))) return null;
    if (body === undefined) {
      const sep = url.includes("?") ? "&" : "?";
      return api<T>(`${url}${sep}confirmation=${encodeURIComponent(payload.confirmation)}`, { method });
    }
    return api<T>(url, { method, body: { ...body, confirmation: payload.confirmation } });
  }
}

export function providerPath(providerId: string, ...parts: string[]): string {
  return ["/api/providers", providerId, ...parts].map((p, i) => (i === 0 ? p : encodeURIComponent(p))).join("/");
}
