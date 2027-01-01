// Commits what is staged, or everything when nothing is. It holds the message
// itself, so typing draws nothing else. With nothing left to commit it says
// what came of it, and has the button for what comes next.
import { useRef, useState, type FormEvent } from "react";
import { CircleCheck, GitCommitHorizontal, Loader2, Sparkles } from "lucide-react";
import { api } from "../../../lib/api";
import { reportFailure } from "../../../lib/refusal";
import { isImeEnter } from "../../../lib/shortcuts";
import { workspaceFlow } from "../../../store/flow";
import { toast } from "../../../store/toast-store";
import { changedPaths, workspaceGit } from "../../../store/workspace-git";
import { Button, Input } from "../../../ui/primitives";
import { committedText } from "../../tools/git-panel-state";
import { takesFocus } from "../form-parts";
import { NextStep } from "../NextStep";
import { useFlowStep } from "../use-flow-step";

export function CommitBar({ workspace, staged, unstaged }: { workspace: string; staged: number; unstaged: number }) {
  const [message, setMessage] = useState("");
  const [busy, setBusy] = useState<"" | "message" | "commit">("");
  /** What came of the commit that left nothing to commit. */
  const [made, setMade] = useState("");
  const bar = useRef<HTMLFormElement>(null);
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
      void workspaceFlow.reload(workspace);
      await workspaceGit.reload(workspace);
      const left = changedPaths(workspaceGit.get(workspace).data).length;
      // The next message is written here then, or the review is closed already.
      if (left || !bar.current) toast(committedText(hash), "success");
      else setMade(committedText(hash));
    } catch (err) {
      reportFailure("커밋 실패", err);
      await workspaceGit.reload(workspace);
    }
    setBusy("");
  }

  if (staged + unstaged === 0 && !busy) return <Committed workspace={workspace} made={made} />;
  return (
    <form ref={bar} onSubmit={(e) => void commit(e)} className="flex shrink-0 items-center gap-2 border-t border-border bg-panel px-3 py-2 md:px-4">
      <Input
        aria-label="커밋 메시지"
        value={message}
        onChange={(e) => setMessage(e.target.value)}
        onKeyDown={(e) => e.key === "Enter" && isImeEnter(e) && e.preventDefault()}
        placeholder={staged > 0 ? `스테이지된 ${staged}개 파일의 커밋 메시지` : "커밋 메시지 (스테이지한 파일이 없으면 전체를 커밋)"}
        className="min-w-0 flex-1"
      />
      <Button aria-label="메시지 생성" title="변경 사항으로 커밋 메시지 만들기" disabled={busy !== ""} onClick={() => void suggest()} className="touch-hit">
        {busy === "message" ? <Loader2 size={13} className="animate-spin" /> : <Sparkles size={13} />}
        <span className="hidden md:inline">메시지 생성</span>
      </Button>
      <Button type="submit" variant="primary" disabled={busy !== "" || !message.trim()} className="touch-hit">
        <GitCommitHorizontal size={14} /> {busy === "commit" ? "커밋 중…" : "커밋"}
      </Button>
    </form>
  );
}

function Committed({ workspace, made }: { workspace: string; made: string }) {
  const step = useFlowStep(workspace);
  if (!made && !step?.act) return null;
  return (
    <div
      // The field for the message had it, if the commit was made here.
      ref={made ? takesFocus : undefined}
      tabIndex={-1}
      role="status"
      className="flex min-h-12 shrink-0 items-center gap-2 border-t border-border bg-panel px-3 py-2 text-13 text-text outline-none md:px-4"
    >
      {made && <CircleCheck size={14} aria-hidden className="shrink-0 text-success" />}
      <span className="min-w-0 flex-1">{made || step?.says}</span>
      <NextStep workspace={workspace} />
    </div>
  );
}
