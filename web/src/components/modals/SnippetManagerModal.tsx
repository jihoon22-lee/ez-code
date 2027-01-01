import { Pencil, Trash2 } from "lucide-react";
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
import { cn } from "../../lib/utils";
import { reloadSnippets, useSnippets } from "../../store/snippets";
import { toast } from "../../store/toast-store";
import { useUI } from "../../store/ui-store";
import { Modal } from "../../ui/dialog";
import { Field, FormError, TextArea } from "../../ui/form";
import { Button, IconButton, Input } from "../../ui/primitives";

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
    <Modal
      open={open}
      onOpenChange={(next) => {
        if (!next) resetForm();
        setOpen(next);
      }}
      title="프롬프트 스니펫"
      description="입력창에 /단축 이름을 쓰면 본문이 들어갑니다."
      className="max-w-2xl"
    >
      <div className="grid gap-5 md:grid-cols-[1fr_1.1fr]">
        <section aria-label="저장한 스니펫" className="min-w-0 space-y-2">
          <div className="flex min-h-24px items-center justify-between gap-2">
            <h3 className="text-14 font-semibold text-text">저장한 스니펫</h3>
            <span className="text-12 tabular-nums text-dim">{items.length}/{SNIPPET_LIMIT}</span>
          </div>
          {Boolean(query.error) && <FormError>스니펫 목록을 불러오지 못했습니다.</FormError>}
          {items.length === 0 ? (
            <p className="text-13 text-dim">저장한 스니펫이 없습니다. 자주 쓰는 프롬프트를 등록해 보세요.</p>
          ) : (
            <ul className="max-h-[48dvh] divide-y divide-border overflow-y-auto max-md:max-h-[32dvh]">
              {items.map((item) => (
                <li key={item.id} className={cn("flex items-center gap-2 py-2 pl-2", editing?.id === item.id && "rounded-md bg-panel2")}>
                  <div className="min-w-0 flex-1">
                    <div className="flex items-center gap-1.5">
                      <span className="shrink-0 font-mono text-12 text-accent">/{item.shortcut}</span>
                      <span className="truncate text-13 font-medium text-text">{item.title}</span>
                    </div>
                    <p className="mt-0.5 truncate text-12 text-dim">{item.body}</p>
                  </div>
                  <div className="flex shrink-0 items-center gap-1 max-md:gap-4 max-md:pr-2 pointer-coarse:gap-4 pointer-coarse:pr-2">
                    <IconButton onClick={() => startEdit(item)} aria-label={`${item.shortcut} 편집`} title="편집">
                      <Pencil size={13} />
                    </IconButton>
                    <IconButton onClick={() => void remove(item)} disabled={busy} aria-label={`${item.shortcut} 삭제`} title="삭제" className="hover:text-danger">
                      <Trash2 size={13} />
                    </IconButton>
                  </div>
                </li>
              ))}
            </ul>
          )}
        </section>

        <form onSubmit={(e) => void save(e)} aria-label={editing ? "스니펫 수정" : "새 스니펫"} className="min-w-0 space-y-3">
          <h3 className="flex min-h-24px items-center text-14 font-semibold text-text">
            <span className="truncate">{editing ? `/${editing.shortcut} 수정` : "새 스니펫"}</span>
          </h3>
          <Field label="단축 이름">
            <Input
              id="snippet-shortcut"
              size="32"
              value={shortcut}
              onChange={(e) => setShortcut(e.target.value)}
              placeholder="review"
              maxLength={40}
              autoComplete="off"
              className="font-mono"
            />
          </Field>
          <Field label="제목">
            <Input
              id="snippet-title"
              size="32"
              value={title}
              onChange={(e) => setTitle(e.target.value)}
              placeholder="예: PR 회귀 점검 체크리스트"
              maxLength={80}
              autoComplete="off"
            />
          </Field>
          <Field label="본문">
            <TextArea
              id="snippet-body"
              value={body}
              onChange={(e) => setBody(e.target.value)}
              rows={6}
              placeholder="자주 반복해서 입력하는 지침이나 체크리스트를 입력하세요…"
            />
          </Field>
          <FormError>{error}</FormError>
          <div className="flex items-center justify-end gap-2">
            {editing && <Button size="32" variant="ghost" onClick={resetForm}>취소</Button>}
            <Button size="32" type="submit" variant="primary" disabled={busy || (!editing && items.length >= SNIPPET_LIMIT)}>
              {editing ? "수정 저장" : "스니펫 저장"}
            </Button>
          </div>
        </form>
      </div>
    </Modal>
  );
}
