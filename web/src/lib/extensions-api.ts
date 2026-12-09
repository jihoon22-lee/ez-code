import { api, ApiError } from "./api";
import type { ImpactItem } from "./extensions";

export type AskImpact = (affected: ImpactItem[]) => Promise<boolean>;

/**
 * POST with the Daemon's active-work confirmation flow: a 409 carrying a
 * confirmation token lists the affected sessions; the request is repeated
 * with the token only when the user agrees. Returns null when declined.
 */
export async function postWithConfirmation<T>(url: string, body: Record<string, unknown>, ask: AskImpact): Promise<T | null> {
  try {
    return await api<T>(url, { method: "POST", body: { ...body, confirmation: "" } });
  } catch (err) {
    const payload = err instanceof ApiError && err.status === 409 ? (err.payload as { confirmation?: string; affected?: ImpactItem[] } | undefined) : undefined;
    if (!payload?.confirmation) throw err;
    if (!(await ask(payload.affected ?? []))) return null;
    return api<T>(url, { method: "POST", body: { ...body, confirmation: payload.confirmation } });
  }
}

export function providerPath(providerId: string, ...parts: string[]): string {
  return ["/api/providers", providerId, ...parts].map((p, i) => (i === 0 ? p : encodeURIComponent(p))).join("/");
}
