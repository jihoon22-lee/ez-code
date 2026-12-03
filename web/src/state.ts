import { create } from "zustand";

export type Provider = {
  id: string;
  name: string;
  version: string;
  agents: string[];
  models: string[];
  health: { api: boolean; stream: boolean; process: boolean };
};
export type Session = {
  key: string;
  native: string;
  title: string;
  provider: string;
  agent: string;
  status: string;
  updated: number;
};
export type Snapshot = {
  epoch: string;
  revision: number;
  providers: Provider[];
  sessions: Session[];
};
export type Message = { id: string; role: string; text: string };
export function upsert(sessions: Session[], item: Session) {
  return [item, ...sessions.filter((s) => s.key !== item.key)].sort(
    (a, b) => b.updated - a.updated || a.key.localeCompare(b.key),
  );
}
export const useStore = create<{
  providers: Provider[];
  sessions: Session[];
  connected: boolean;
}>(() => ({ providers: [], sessions: [], connected: false }));
export async function api<T>(
  path: string,
  body?: unknown,
  signal?: AbortSignal,
): Promise<T> {
  const r = await fetch(path, {
    method: body === undefined ? "GET" : "POST",
    headers: body === undefined ? {} : { "Content-Type": "application/json" },
    body: body === undefined ? undefined : JSON.stringify(body),
    signal,
  });
  if (!r.ok) {
    const e = new Error((await r.text()).trim() || "요청에 실패했습니다.");
    Object.assign(e, { status: r.status });
    throw e;
  }
  return r.headers.get("content-type")?.includes("application/json")
    ? r.json()
    : (undefined as T);
}
export const statusText = (s: string) =>
  ({
    idle: "대기",
    busy: "실행 중",
    running: "실행 중",
    succeeded: "완료",
    interrupted: "중단",
    failed: "실패",
    retry: "재시도 중",
  })[s] ?? "확인 중";
export const running = (s: string) => ["busy", "running", "retry"].includes(s);
