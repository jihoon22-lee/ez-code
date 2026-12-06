export class ApiError extends Error {
  status: number;
  payload?: unknown;
  constructor(status: number, message: string, payload?: unknown) {
    super(message);
    this.status = status;
    this.payload = payload;
  }
}

export async function api<T = unknown>(
  url: string,
  options?: {
    method?: string;
    body?: unknown;
    signal?: AbortSignal;
  },
): Promise<T> {
  const method = options?.method ?? (options?.body !== undefined ? "POST" : "GET");
  const init: RequestInit = {
    method,
    credentials: "same-origin",
    signal: options?.signal,
    headers: options?.body !== undefined ? { "Content-Type": "application/json" } : undefined,
    body: options?.body !== undefined ? JSON.stringify(options.body) : undefined,
  };
  let res: Response;
  try {
    res = await fetch(url, init);
  } catch (err) {
    if (err instanceof DOMException && err.name === "AbortError") {
      throw err;
    }
    throw new ApiError(0, "서버와 연결할 수 없습니다. 네트워크 또는 Daemon 상태를 확인하세요.");
  }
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
    throw new ApiError(res.status, message, payload);
  }
  if (isJSON) {
    return (await res.json()) as T;
  }
  return (await res.text()) as T;
}
