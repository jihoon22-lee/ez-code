import { sessionScope } from "../store/session-storage";
import { reportUnauthorized } from "./auth-events";

/** The response header in which the Daemon names a refusal (a Daemon with "error-codes-v1"). */
export const ERROR_CODE_HEADER = "Ez-Error";
/** Structured parameters for client-side localization of a refusal (a Daemon with "i18n-codes-v1"). */
export const ERROR_PARAMS_HEADER = "Ez-Error-Params";
/** The approval a `project-boundary` refusal waits for (a Daemon with "project-scope-v1"). */
export const APPROVAL_HEADER = "Ez-Approval";

/**
 * The refusals the Daemon names, as the page uses them. The sentence in the
 * body is for the user; code that has to tell refusals apart reads this, and
 * falls back to what it did before only for a Daemon that sends no code.
 */
export type ApiErrorCode =
  | "session-running"
  | "prompt-in-flight"
  | "terminal-directory-missing"
  | "terminal-directory-invalid"
  | "update-held"
  | "update-draining"
  | "store-unavailable"
  | "session-store-changed"
  | "project-untrusted"
  | "project-path-wide"
  | "project-boundary"
  | "access-unsaved"
  | "project-scope-unverified"
  | "provider-offline"
  | "budget-auto-paused"
  | "git-conflict"
  | "git-dirty"
  | "project-delete-active"
  | "removal-changed"
  | "push-hook"
  | "hook-failed"
  | "hook-stopped"
  | "git-busy"
  | "invalid-open-token"
  | "invalid-pair-code";

export class ApiError extends Error {
  status: number;
  payload?: unknown;
  /** Which refusal this is, when the Daemon said so; a name this page does not know is kept as it came. */
  code?: ApiErrorCode | (string & {});
  /** The approval a `project-boundary` refusal waits for. */
  approval?: string;
  /** Optional structured parameters for localized error formatting. */
  params?: Record<string, string>;
  constructor(
    status: number,
    message: string,
    payload?: unknown,
    code?: string,
    approval?: string,
    params?: Record<string, string>,
  ) {
    super(message);
    this.status = status;
    this.payload = payload;
    if (code) this.code = code;
    if (approval) this.approval = approval;
    if (params) this.params = params;
  }
}

/**
 * No answer within the limit. Status 0, like a lost connection: the request
 * may or may not have reached the Daemon, so callers that must not repeat a
 * write (prompts, queue adds) treat it as an unknown outcome, never as a
 * rejection.
 */
export class ApiTimeoutError extends ApiError {
  constructor() {
    super(0, "서버 응답이 없어 요청을 중단했습니다. 네트워크 상태를 확인한 뒤 다시 시도하세요.");
  }
}

/** Longer than anything the Daemon bounds on its side (a Native call is cut at 20 s, a few may follow each other). */
export const DEFAULT_TIMEOUT_MS = 60_000;

// Calls with their own limit, decided per endpoint here because most callers
// only know `api(url)`.
const CALL_LIMITS: { method: string; path: RegExp; ms: number }[] = [
  // Registering a project may clone its repository (5 minutes on the Daemon).
  { method: "POST", path: /^\/api\/projects(\/new)?$/, ms: 330_000 },
  // Every Provider is asked about every folder of the Project, for 20 s at the
  // most. Ending it asks again, and closes what is open there.
  { method: "GET", path: /^\/api\/projects\/[^/]+\/removal$/, ms: 90_000 },
  { method: "POST", path: /^\/api\/projects\/[^/]+\/removal$/, ms: 150_000 },
  // Start, stop and restart wait for the Native process (40 s to be ready).
  { method: "POST", path: /^\/api\/providers\/[^/]+\/[^/]+$/, ms: 120_000 },
  // Push, pull and fetch talk to a remote (45 s on the Daemon).
  { method: "POST", path: /^\/api\/workspaces\/[^/]+\/git\/remote$/, ms: 90_000 },
  // Making a pull request commits, pushes and then asks GitHub a few times.
  { method: "POST", path: /^\/api\/workspaces\/[^/]+\/pull$/, ms: 180_000 },
  { method: "POST", path: /^\/api\/workspaces\/[^/]+\/pull\/[^/]+$/, ms: 90_000 },
  { method: "GET", path: /^\/api\/workspaces\/[^/]+\/pull(\/failure)?$/, ms: 60_000 },
  // A prompt: the user is watching "보내는 중…". Giving up early is safe, the
  // Daemon keeps a receipt per request ID and the client reads it afterwards.
  { method: "POST", path: /^\/api\/sessions\/[^/]+\/prompt$/, ms: 30_000 },
  // Reading or fencing that receipt: for an unsettled one the Daemon asks the
  // Native first, up to two calls of 20 s each.
  { method: "GET", path: /^\/api\/sessions\/[^/]+\/prompt-receipts\/[^/]+$/, ms: 45_000 },
  { method: "POST", path: /^\/api\/sessions\/[^/]+\/prompt-receipts\/[^/]+\/abandon$/, ms: 45_000 },
  // Giving a task, and a schedule run by hand, may check out a Worktree and
  // open a session in it (2 minutes on the Daemon).
  { method: "POST", path: /^\/api\/projects\/[^/]+\/tasks\/[^/]+\/assign$/, ms: 150_000 },
  { method: "POST", path: /^\/api\/schedules\/[^/]+\/run$/, ms: 150_000 },
];

/** A body is allowed 1 ms per 64 bytes on top: a 16 MB attachment still goes out over a slow uplink. */
const UPLOAD_BYTES_PER_MS = 64;

/**
 * How long a call may take before it is given up. A stalled request (sleep,
 * roaming, a half-open connection) otherwise never settles, and whatever
 * waits for it ("보내는 중…") waits forever.
 */
export function timeoutFor(method: string, url: string, bodyBytes: number): number {
  const path = url.split(/[?#]/, 1)[0];
  const own = CALL_LIMITS.find((c) => c.method === method && c.path.test(path));
  return (own?.ms ?? DEFAULT_TIMEOUT_MS) + Math.ceil(bodyBytes / UPLOAD_BYTES_PER_MS);
}

export interface ApiOptions {
  sessionStore?: string;
  method?: string;
  body?: unknown;
  signal?: AbortSignal;
  /** Limit in ms instead of `timeoutFor`'s; `false` for none. */
  timeoutMs?: number | false;
  /** "caller": this call handles its own 401 (the sign-in check itself). */
  unauthorized?: "caller";
  /** The request may finish after the page is gone (small bodies only; see fetch's keepalive). */
  keepalive?: boolean;
}

/** Before exposing a delayed response or sending a follow-up request. */
export function assertSessionStore(key: string, scope: string) {
  if (sessionScope(key) !== scope) {
    throw new ApiError(409, "세션 저장소가 변경되었습니다.", undefined, "session-store-changed");
  }
}

export async function api<T = unknown>(url: string, options?: ApiOptions): Promise<T> {
  const method = options?.method ?? (options?.body !== undefined ? "POST" : "GET");
  // GETs name the same public session key after a database change. Bind
  // the request and a delayed response to the store used by this tab.
  const target = url.match(/^\/api\/sessions\/([^/?#]+)/);
  const session = target ? decodeURIComponent(target[1]) : undefined;
  const scope = options?.sessionStore ?? (session ? sessionScope(session) : undefined);
  const body = options?.body !== undefined ? JSON.stringify(options.body) : undefined;
  const limit = options?.timeoutMs ?? timeoutFor(method, url, body?.length ?? 0);

  // One signal for the whole exchange, headers and body: the caller's abort
  // and the time limit both end it.
  const controller = new AbortController();
  const caller = options?.signal;
  const onCallerAbort = () => controller.abort(caller?.reason);
  if (caller?.aborted) onCallerAbort();
  else caller?.addEventListener("abort", onCallerAbort, { once: true });
  let timedOut = false;
  const timer =
    limit !== false && Number.isFinite(limit) && limit > 0
      ? setTimeout(() => {
          timedOut = true;
          controller.abort();
        }, limit)
      : undefined;

  try {
    const result = await exchange<T>(url, {
      method,
      credentials: "same-origin",
      signal: controller.signal,
      headers: body !== undefined || scope !== undefined ? {
        ...(body !== undefined ? { "Content-Type": "application/json" } : {}),
        ...(scope !== undefined ? { "X-Ez-Session-Store": "v1:" + scope } : {}),
      } : undefined,
      body,
      ...(options?.keepalive ? { keepalive: true } : {}),
    });
    if (method === "GET" && session && scope !== undefined) assertSessionStore(session, scope);
    return result;
  } catch (err) {
    // An answer that did arrive keeps its status; anything else cut by the limit is a timeout.
    if (timedOut && !(err instanceof ApiError && err.status > 0)) throw new ApiTimeoutError();
    if (err instanceof ApiError && err.status === 401 && options?.unauthorized !== "caller" && url.startsWith("/api/")) {
      reportUnauthorized();
    }
    throw err;
  } finally {
    if (timer !== undefined) clearTimeout(timer);
    caller?.removeEventListener("abort", onCallerAbort);
  }
}

async function exchange<T>(url: string, init: RequestInit): Promise<T> {
  let res: Response;
  try {
    res = await fetch(url, init);
  } catch (err) {
    if (err instanceof DOMException && err.name === "AbortError") {
      throw err;
    }
    throw new ApiError(0, "서버와 연결할 수 없습니다. 네트워크 또는 Daemon 상태를 확인하세요.");
  }
  return answerOf<T>(res);
}

/** What an answer says; thrown when that is a refusal or a failure. Also for one the Daemon kept (store/hook-runs.ts). */
export async function answerOf<T>(res: Response): Promise<T> {
  if (res.status === 204) {
    return undefined as T;
  }
  const contentType = res.headers.get("content-type") ?? "";
  const isJSON = contentType.includes("application/json");
  if (!res.ok) {
    let message = `요청 실패 (${res.status})`;
    let payload: unknown;
    if (isJSON) {
      payload = await res.json().catch(() => undefined);
      if (payload && typeof payload === "object" && "message" in payload && typeof (payload as { message?: unknown }).message === "string") {
        message = (payload as { message: string }).message;
      } else if (payload && typeof payload === "object" && "error" in payload && typeof (payload as { error?: unknown }).error === "string") {
        message = (payload as { error: string }).error;
      }
    } else {
      const text = (await res.text().catch(() => "")).trim();
      if (text) message = text;
    }
    let params: Record<string, string> | undefined;
    const rawParams = res.headers.get(ERROR_PARAMS_HEADER);
    if (rawParams) {
      try {
        const parsed = JSON.parse(rawParams) as unknown;
        if (parsed && typeof parsed === "object" && !Array.isArray(parsed)) {
          const out: Record<string, string> = {};
          for (const [k, v] of Object.entries(parsed as Record<string, unknown>)) {
            if (typeof v === "string") out[k] = v;
          }
          if (Object.keys(out).length > 0) params = out;
        }
      } catch {
        /* ignore malformed header */
      }
    }
    throw new ApiError(
      res.status,
      message,
      payload,
      res.headers.get(ERROR_CODE_HEADER)?.trim() || undefined,
      res.headers.get(APPROVAL_HEADER)?.trim() || undefined,
      params,
    );
  }
  if (isJSON) {
    return (await res.json()) as T;
  }
  return (await res.text()) as T;
}
