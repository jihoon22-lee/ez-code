// The task that is open: what is to be done, who does it and how far it is.
// What the lists know of it shows at once, the rest when it is read.
import { useState } from "react";
import { FileX2, X } from "lucide-react";
import { draftKey, useWorkDraftKeys } from "../../store/work-drafts";
import { Button, EmptyState, IconButton } from "../../ui/primitives";
import { Trouble } from "./detail-parts";
import { SavedLine } from "./SavedLine";
import { TaskBody } from "./TaskBody";
import { TaskCriteria } from "./TaskCriteria";
import { TaskFields } from "./TaskFields";
import { TaskFlow } from "./TaskFlow";
import { TaskHead } from "./TaskHead";
import { TaskHistory } from "./TaskHistory";
import { TaskLinks } from "./TaskLinks";
import { TaskRetry } from "./TaskRetry";
import { TaskSchedules } from "./TaskSchedules";
import { TaskSessions } from "./TaskSessions";
import { useTaskEditor } from "./use-task-editor";
import { textDraft, textKey } from "./use-text-draft";

export function TaskDetail({ project, id, onClose }: { project: string; id: string; onClose: () => void }) {
  const { editor, task, head, error, gone } = useTaskEditor(project, id);
  const [trouble, setTrouble] = useState("");

  if (gone) return <DeletedTask id={id} onClose={onClose} />;
  if (!head) {
    return (
      <Without onClose={onClose}>
        {error ? <ReadFailure error={error} onRetry={editor.reload} /> : <Reading />}
      </Without>
    );
  }
  return (
    <article className="@container/task" data-task-detail={id}>
      <TaskHead task={head} editor={editor} onTrouble={setTrouble} onClose={onClose} />
      <div className="px-4 @2xl/work:px-5 pt-3 pb-8 space-y-6">
        <div className="space-y-3">
          <h2 className="flex -mx-2">
            <SavedLine
              draft={textKey(id, "title")}
              base={head.revision}
              value={head.title}
              label="제목"
              onSave={(text, known) => editor.set("title", text, known)}
              className="px-2 py-1 text-[17px] leading-snug font-semibold"
            />
          </h2>
          <TaskFields task={head} editor={editor} onTrouble={setTrouble} />
          {trouble && <Trouble text={trouble} action="확인" onAction={() => setTrouble("")} />}
        </div>
        <TaskSessions task={head} />
        <TaskFlow task={head} />
        <TaskRetry task={head} editor={editor} onTrouble={setTrouble} />
        <TaskSchedules task={id} />
        {task ? (
          <>
            {error && <Trouble text={`새로 읽지 못해 이전에 받은 내용을 보여 줍니다. ${error}`} action="다시 시도" onAction={editor.reload} />}
            <TaskCriteria task={task} editor={editor} project={head.project} />
            <TaskBody task={task} editor={editor} project={head.project} />
            <TaskLinks task={task} editor={editor} project={head.project} />
            <TaskHistory task={task} editor={editor} project={head.project} />
          </>
        ) : error ? (
          <ReadFailure error={error} onRetry={editor.reload} />
        ) : (
          <Reading />
        )}
      </div>
    </article>
  );
}

function Reading() {
  return (
    <p role="status" className="py-8 text-center text-[12.5px] text-faint">
      작업을 불러오는 중…
    </p>
  );
}

function ReadFailure({ error, onRetry }: { error: string; onRetry: () => void }) {
  return (
    <div role="alert" className="py-8 text-center space-y-3">
      <p className="text-[12.5px] text-dim break-words">작업을 불러오지 못했습니다. {error}</p>
      <Button onClick={onRetry}>다시 시도</Button>
    </div>
  );
}

function Without({ onClose, children }: { onClose: () => void; children: React.ReactNode }) {
  return (
    <div className="p-2">
      <div className="flex justify-end">
        <IconButton aria-label="작업 닫기" onClick={onClose}>
          <X size={16} />
        </IconButton>
      </div>
      {children}
    </div>
  );
}

/** What the user was writing is still there to be copied. */
function DeletedTask({ id, onClose }: { id: string; onClose: () => void }) {
  const unsaved = [...useWorkDraftKeys(textKey(id, "")), draftKey("comment", id)].flatMap((key) => textDraft(key)?.text.trim() || []);
  return (
    <Without onClose={onClose}>
      <EmptyState icon={<FileX2 size={18} />} title="삭제된 작업입니다" description="다른 곳에서 이 작업을 삭제했습니다." action={<Button onClick={onClose}>닫기</Button>} />
      {unsaved.length > 0 && (
        <div className="px-4 pb-6 space-y-2">
          <p className="text-[12.5px] text-dim">저장하지 않은 글이 있습니다. 필요하면 복사해 두세요.</p>
          {unsaved.map((text) => (
            <pre key={text} className="rounded-md border border-border bg-bg p-2.5 text-[12.5px] whitespace-pre-wrap break-words font-sans select-text">
              {text}
            </pre>
          ))}
        </div>
      )}
    </Without>
  );
}
