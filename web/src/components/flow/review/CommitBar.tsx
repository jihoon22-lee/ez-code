// Commits what is staged, or everything when nothing is. It holds the message
// itself, so typing draws nothing else.
import { useState, type FormEvent } from "react";
import { GitCommitHorizontal, Loader2, Sparkles } from "lucide-react";
import { api } from "../../../lib/api";
import { reportFailure } from "../../../lib/refusal";
import { isImeEnter } from "../../../lib/shortcuts";
import { toast } from "../../../store/toast-store";
import { workspaceGit } from "../../../store/workspace-git";
import { Button, Input } from "../../../ui/primitives";

export function CommitBar({ workspace, staged, unstaged }: { workspace: string; staged: number; unstaged: number }) {
  const [message, setMessage] = useState("");
  const [busy, setBusy] = useState<"" | "message" | "commit">("");
  const git = <T,>(path: string, body: unknown) => api<T>(`/api/workspaces/${encodeURIComponent(workspace)}/git/${path}`, { method: "POST", body });

  async function suggest() {
    setBusy("message");
    try {
      const { message: words } = await git<{ message?: string }>("commit-message", {});
      if (words) setMessage(words);
    } catch (err) {
      reportFailure("커밋 메시지 생성 실패", err);
    } finally {
      setBusy("");
    }
  }

  async function commit(e: FormEvent) {
    e.preventDefault();
    if (!message.trim() || busy) return;
    setBusy("commit");
    try {
      if (staged === 0) await git("stage-all", { action: "stage" });
      const { commit: hash } = await git<{ commit?: string }>("commit", { message: message.trim() });
      setMessage("");
      toast(`커밋했습니다${hash ? ` (${hash})` : ""}`, "success");
    } catch (err) {
      reportFailure("커밋 실패", err);
    } finally {
      await workspaceGit.reload(workspace);
      setBusy("");
    }
  }

  const nothing = staged + unstaged === 0;
  return (
    <form onSubmit={(e) => void commit(e)} className="flex shrink-0 items-center gap-2 border-t border-border bg-panel px-3 py-2 md:px-4">
      <Input
        aria-label="커밋 메시지"
        value={message}
        onChange={(e) => setMessage(e.target.value)}
        onKeyDown={(e) => e.key === "Enter" && isImeEnter(e) && e.preventDefault()}
        placeholder={staged > 0 ? `스테이지된 ${staged}개 파일의 커밋 메시지` : "커밋 메시지 (스테이지한 파일이 없으면 전체를 커밋)"}
        className="min-w-0 flex-1"
      />
      <Button aria-label="메시지 생성" title="변경 사항으로 커밋 메시지 만들기" disabled={busy !== "" || nothing} onClick={() => void suggest()} className="touch-hit">
        {busy === "message" ? <Loader2 size={13} className="animate-spin" /> : <Sparkles size={13} />}
        <span className="hidden md:inline">메시지 생성</span>
      </Button>
      <Button type="submit" variant="primary" disabled={busy !== "" || nothing || !message.trim()} className="touch-hit">
        <GitCommitHorizontal size={14} /> {busy === "commit" ? "커밋 중…" : "커밋"}
      </Button>
    </form>
  );
}
