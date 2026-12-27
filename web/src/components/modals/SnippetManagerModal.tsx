import * as DialogPrimitive from "@radix-ui/react-dialog";
import { Pencil, Plus, Sparkles, Trash2, X } from "lucide-react";
import { useState } from "react";
import { ApiError } from "../../lib/api";
import {
  createSnippet,
  deleteSnippet,
  SNIPPET_BODY_BYTES,
  SNIPPET_LIMIT,
  updateSnippet,
  type PromptSnippet,
} from "../../lib/snippets";
import { reloadSnippets, useSnippets } from "../../store/snippets";
import { toast } from "../../store/toast-store";
import { useUI } from "../../store/ui-store";
import { keepOpenForToast } from "../../ui/dialog";

export function SnippetManagerModal() {
  const open = useUI((s) => s.snippetsOpen);
  const setOpen = useUI((s) => s.setSnippetsOpen);
  const query = useSnippets();
  const items = query.data ?? [];

  const [editing, setEditing] = useState<PromptSnippet | null>(null);
  const [shortcut, setShortcut] = useState("");
  const [title, setTitle] = useState("");
  const [body, setBody] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");

  function resetForm() {
    setEditing(null);
    setShortcut("");
    setTitle("");
    setBody("");
    setError("");
  }

  function startEdit(item: PromptSnippet) {
    setEditing(item);
    setShortcut(item.shortcut);
    setTitle(item.title);
    setBody(item.body);
    setError("");
  }

  async function save(e: React.FormEvent) {
    e.preventDefault();
    if (busy) return;
    setError("");
    const cleanShortcut = shortcut.trim().replace(/^\/+/, "");
    const cleanTitle = title.trim();
    const cleanBody = body.trim();
    if (!cleanShortcut || /\s|[\\/@]/.test(cleanShortcut)) {
      setError("단축 이름은 공백이나 '/', '@' 없이 입력하세요.");
      return;
    }
    if (!cleanTitle) {
      setError("스니펫 제목을 입력하세요.");
      return;
    }
    if (!cleanBody) {
      setError("스니펫 본문을 입력하세요.");
      return;
    }
    if (new TextEncoder().encode(cleanBody).length > SNIPPET_BODY_BYTES) {
      setError("스니펫 본문은 최대 16KB까지 저장할 수 있습니다.");
      return;
    }
    setBusy(true);
    try {
      if (editing) {
        await updateSnippet(editing.id, editing.revision, { shortcut: cleanShortcut, title: cleanTitle, body: cleanBody });
        toast("스니펫을 수정했습니다", "success", `/${cleanShortcut}`);
      } else {
        await createSnippet({ shortcut: cleanShortcut, title: cleanTitle, body: cleanBody });
        toast("스니펫을 저장했습니다", "success", `/${cleanShortcut}`);
      }
      resetForm();
      void reloadSnippets();
    } catch (err) {
      setError(err instanceof ApiError ? err.message : "스니펫을 저장하지 못했습니다.");
    } finally {
      setBusy(false);
    }
  }

  async function remove(item: PromptSnippet) {
    if (busy) return;
    setBusy(true);
    try {
      await deleteSnippet(item.id);
      if (editing?.id === item.id) resetForm();
      toast("스니펫을 삭제했습니다", "info", `/${item.shortcut}`);
      void reloadSnippets();
    } catch (err) {
      toast("스니펫 삭제 실패", "error", err instanceof ApiError ? err.message : undefined);
    } finally {
      setBusy(false);
    }
  }

  return (
    <DialogPrimitive.Root
      open={open}
      onOpenChange={(next) => {
        if (!next) resetForm();
        setOpen(next);
      }}
    >
      <DialogPrimitive.Portal>
        <DialogPrimitive.Overlay className="ez-modal-overlay fixed inset-0 z-50 bg-scrim" />
        <DialogPrimitive.Content
          aria-describedby={undefined}
          onInteractOutside={keepOpenForToast}
          className="ez-modal-content fixed left-1/2 top-1/2 z-50 -translate-x-1/2 -translate-y-1/2 w-[calc(100vw-24px)] max-w-2xl max-h-[85dvh] flex flex-col rounded-xl bg-panel border border-border2 shadow-2xl overflow-hidden text-text outline-none"
        >
          <div className="flex items-center justify-between gap-2 px-4 py-3 border-b border-border shrink-0">
            <div className="flex items-center gap-2 min-w-0">
              <Sparkles size={15} className="text-accent shrink-0" />
              <DialogPrimitive.Title className="text-[14px] font-semibold truncate">
                프롬프트 스니펫
              </DialogPrimitive.Title>
              <span className="text-[12px] text-faint font-mono">
                {items.length}/{SNIPPET_LIMIT}
              </span>
            </div>
            <button
              type="button"
              onClick={() => setOpen(false)}
              aria-label="닫기"
              className="h-7 w-7 rounded-md flex items-center justify-center text-dim hover:text-text hover:bg-panel2 cursor-pointer"
            >
              <X size={15} />
            </button>
          </div>

          <div className="flex-1 min-h-0 overflow-y-auto p-4 grid gap-4 md:grid-cols-[1fr_1.1fr]">
            <div className="space-y-2 min-w-0">
              <div className="flex items-center justify-between">
                <p className="text-[12px] font-medium text-dim">
                  입력창에서 <code className="px-1 py-0.5 rounded bg-panel2 text-text">/단축이름</code>으로 바로 삽입합니다.
                </p>
                {editing && (
                  <button
                    type="button"
                    onClick={resetForm}
                    className="inline-flex items-center gap-1 text-[12px] text-accent hover:underline cursor-pointer shrink-0"
                  >
                    <Plus size={12} /> 새로 추가
                  </button>
                )}
              </div>

              {Boolean(query.error) && (
                <p className="text-[12px] text-danger bg-danger/10 border border-danger/25 rounded-md px-2.5 py-2">
                  스니펫 목록을 불러오지 못했습니다.
                </p>
              )}

              {items.length === 0 ? (
                <div className="rounded-lg border border-dashed border-border p-4 text-center text-[12.5px] text-faint">
                  저장된 스니펫이 없습니다. 오른쪽에서 자주 쓰는 프롬프트를 등록해 보세요.
                </div>
              ) : (
                <ul className="space-y-1.5 max-h-[48dvh] overflow-y-auto pr-0.5">
                  {items.map((item) => (
                    <li
                      key={item.id}
                      className={`rounded-lg border px-2.5 py-2 transition-colors ${
                        editing?.id === item.id ? "border-accent bg-accent/10" : "border-border bg-panel2/40 hover:bg-panel2/80"
                      }`}
                    >
                      <div className="flex items-center justify-between gap-2">
                        <div className="min-w-0">
                          <div className="flex items-center gap-1.5">
                            <span className="font-mono text-[12px] font-semibold text-accent">/{item.shortcut}</span>
                            <span className="text-[12.5px] font-medium text-text truncate">{item.title}</span>
                          </div>
                          <p className="text-[12px] text-dim truncate mt-0.5">{item.body}</p>
                        </div>
                        <div className="flex items-center gap-1 shrink-0">
                          <button
                            type="button"
                            onClick={() => startEdit(item)}
                            aria-label={`${item.shortcut} 편집`}
                            className="h-7 w-7 rounded flex items-center justify-center text-dim hover:text-text hover:bg-panel cursor-pointer"
                          >
                            <Pencil size={13} />
                          </button>
                          <button
                            type="button"
                            onClick={() => void remove(item)}
                            disabled={busy}
                            aria-label={`${item.shortcut} 삭제`}
                            className="h-7 w-7 rounded flex items-center justify-center text-dim hover:text-danger hover:bg-danger/10 cursor-pointer disabled:opacity-50"
                          >
                            <Trash2 size={13} />
                          </button>
                        </div>
                      </div>
                    </li>
                  ))}
                </ul>
              )}
            </div>

            <form onSubmit={(e) => void save(e)} className="space-y-3 rounded-lg border border-border bg-panel2/30 p-3">
              <div className="text-[12.5px] font-semibold text-text">
                {editing ? `/${editing.shortcut} 수정` : "새 스니펫 추가"}
              </div>
              <div>
                <label htmlFor="snippet-shortcut" className="block text-[12px] text-dim mb-1">
                  단축 이름
                </label>
                <div className="flex items-center rounded-md border border-border bg-panel px-2.5">
                  <span className="text-[12.5px] font-mono text-faint">/</span>
                  <input
                    id="snippet-shortcut"
                    type="text"
                    value={shortcut}
                    onChange={(e) => setShortcut(e.target.value)}
                    placeholder="review"
                    maxLength={40}
                    className="w-full h-8 bg-transparent text-[12.5px] font-mono text-text outline-none pl-1"
                  />
                </div>
              </div>
              <div>
                <label htmlFor="snippet-title" className="block text-[12px] text-dim mb-1">
                  제목
                </label>
                <input
                  id="snippet-title"
                  type="text"
                  value={title}
                  onChange={(e) => setTitle(e.target.value)}
                  placeholder="예: PR 회귀 점검 체크리스트"
                  maxLength={80}
                  className="w-full h-8 rounded-md border border-border bg-panel px-2.5 text-[12.5px] text-text outline-none focus:border-accent"
                />
              </div>
              <div>
                <label htmlFor="snippet-body" className="block text-[12px] text-dim mb-1">
                  삽입될 본문
                </label>
                <textarea
                  id="snippet-body"
                  value={body}
                  onChange={(e) => setBody(e.target.value)}
                  rows={6}
                  placeholder="자주 반복해서 입력하는 지침이나 체크리스트를 입력하세요…"
                  className="w-full rounded-md border border-border bg-panel p-2.5 text-[12.5px] text-text outline-none focus:border-accent resize-y"
                />
              </div>
              {error && <p className="text-[12px] text-danger">{error}</p>}
              <div className="flex items-center justify-end gap-2">
                {editing && (
                  <button
                    type="button"
                    onClick={resetForm}
                    className="h-8 px-3 rounded-md border border-border text-[12px] text-dim hover:text-text cursor-pointer"
                  >
                    취소
                  </button>
                )}
                <button
                  type="submit"
                  disabled={busy || (!editing && items.length >= SNIPPET_LIMIT)}
                  className="h-8 px-3 rounded-md bg-accent text-accent-fg text-[12px] font-medium hover:opacity-90 cursor-pointer disabled:opacity-50"
                >
                  {editing ? "수정 저장" : "스니펫 저장"}
                </button>
              </div>
            </form>
          </div>
        </DialogPrimitive.Content>
      </DialogPrimitive.Portal>
    </DialogPrimitive.Root>
  );
}
