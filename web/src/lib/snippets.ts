import { api } from "./api";

export interface PromptSnippet {
  id: string;
  shortcut: string;
  title: string;
  body: string;
  revision: number;
  updated: number;
}

export type SnippetDraft = Pick<PromptSnippet, "shortcut" | "title" | "body">;

export const SNIPPET_LIMIT = 100;
export const SNIPPET_BODY_BYTES = 16 << 10;

export const fetchSnippets = (signal?: AbortSignal) => api<PromptSnippet[]>("/api/snippets", { signal });
export const createSnippet = (draft: SnippetDraft) => api<PromptSnippet>("/api/snippets", { method: "POST", body: draft });
export const updateSnippet = (id: string, revision: number, draft: SnippetDraft) =>
  api<PromptSnippet>(`/api/snippets/${encodeURIComponent(id)}`, { method: "PUT", body: { ...draft, revision } });
export const deleteSnippet = (id: string) => api<void>(`/api/snippets/${encodeURIComponent(id)}`, { method: "DELETE" });
