// What a task says, as Markdown: read, or written in a field with 저장 and 취소.
import { useState } from "react";
import { Pencil } from "lucide-react";
import type { Task } from "../../lib/work";
import { useAppStore } from "../../store/app-store";
import { keepWorkDraft } from "../../store/work-drafts";
import { ConfirmDialog } from "../../ui/confirm-dialog";
import { Button } from "../../ui/primitives";
import { MarkdownChunk } from "../MessageTurn";
import { ConflictChoice } from "./ConflictChoice";
import { Section, Trouble } from "./detail-parts";
import { GrowingText, sends } from "./GrowingText";
import type { TaskEditor } from "./task-editor";
import { keepText, textDraft, textKey, textSaved, useTextDraft } from "./use-text-draft";

/** Where the files a task names are opened: in the Worktree it was given, else in the Project's first Workspace. */
export function useTaskWorkspace(project: string, links: Task["links"]): string {
  return useAppStore((s) => {
    const own = s.projects.find((p) => p.id === project)?.workspaces ?? [];
    const given = links.flatMap((l) => (l.kind === "workspace" ? own.filter((w) => w.directory === l.target) : []));
    return (given.at(-1) ?? own[0])?.id ?? "";
  });
}

export function TaskBody({ task, editor, project }: { task: Task; editor: TaskEditor; project: string }) {
  const key = textKey(task.id, "body");
  const draft = useTextDraft(key);
  // The text the user began from. One that was left unsaved opens again.
  const [from, setFrom] = useState(() => draft?.was);
  const workspace = useTaskWorkspace(project, task.links);

  if (from !== undefined) return <Writing task={task} editor={editor} draft={key} from={from} onClose={() => setFrom(undefined)} />;
  return (
    <Section
      title="내용"
      extra={
        task.body && (
          <Button size="xs" variant="ghost" className="touch-hit" onClick={() => setFrom(task.body)}>
            <Pencil size={12} aria-hidden /> 편집
          </Button>
        )
      }
    >
      {task.body ? (
        <MarkdownChunk text={task.body} workspaceId={workspace} className="text-[13px] break-words" />
      ) : (
        <Button onClick={() => setFrom("")}>내용 쓰기</Button>
      )}
    </Section>
  );
}

function Writing({ task, editor, draft: key, from, onClose }: { task: Task; editor: TaskEditor; draft: string; from: string; onClose: () => void }) {
  const text = useTextDraft(key)?.text ?? from;
  const [busy, setBusy] = useState(false);
  const [failed, setFailed] = useState<{ problem?: string; theirs?: string }>();
  const [asking, setAsking] = useState(false);
  const changed = text !== from;

  const giveUp = () => {
    keepWorkDraft(key, null);
    onClose();
  };
  async function save(known: string) {
    if (busy) return;
    if (!changed) return onClose();
    setBusy(true);
    setFailed(undefined);
    const outcome = await editor.set("body", text, known);
    setBusy(false);
    if (outcome.ok) {
      textSaved(key, text);
      onClose();
    }
    else setFailed(outcome);
  }

  return (
    <Section title="내용">
      {failed?.theirs !== undefined ? (
        <ConflictChoice mine={text} theirs={failed.theirs} onMine={() => void save(failed.theirs!)} onTheirs={giveUp} />
      ) : (
        <>
          <GrowingText
            aria-label="내용"
            placeholder="할 일을 Markdown으로 적으세요"
            autoFocus={textDraft(key) === undefined}
            readOnly={busy}
            value={text}
            onChange={(e) => {
              keepText(key, task.revision, e.target.value, from);
              setFailed(undefined);
            }}
            onKeyDown={(e) => {
              if (!sends(e)) return;
              e.preventDefault();
              void save(from);
            }}
            className="min-h-36 border-border focus:border-accent bg-bg px-2.5 py-2 text-[13px] leading-relaxed"
          />
          {task.body !== from && !busy && <p className="text-[12.5px] text-warning">쓰는 동안 다른 곳에서 내용이 바뀌었습니다. 저장을 누르면 두 글을 보고 고를 수 있습니다.</p>}
          {failed?.problem && <Trouble text={failed.problem} />}
          <div className="flex flex-wrap items-center gap-2">
            <Button variant="primary" disabled={busy} onClick={() => void save(from)}>
              {busy ? "저장하는 중…" : "저장"}
            </Button>
            <Button variant="ghost" disabled={busy} onClick={() => (changed ? setAsking(true) : giveUp())}>
              취소
            </Button>
            {changed && !busy && <span className="text-[12px] text-faint">저장하지 않은 글은 이 탭에 보관합니다.</span>}
          </div>
        </>
      )}
      <ConfirmDialog
        open={asking}
        onOpenChange={setAsking}
        danger
        title="쓴 글 버리기"
        description="저장하지 않은 글을 버리고 저장된 내용으로 돌아갑니다. 버린 글은 되돌릴 수 없습니다."
        confirmLabel="버리기"
        cancelLabel="계속 쓰기"
        onConfirm={giveUp}
      />
    </Section>
  );
}
