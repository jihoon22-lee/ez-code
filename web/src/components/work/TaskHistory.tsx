// What happened to an open task, oldest first, and the box for a comment at
// its end. Comments stand out; the rest is a line each.
import { memo, useMemo, useState } from "react";
import { shortcutLabel } from "../../lib/shortcuts";
import type { Task, TaskEntry } from "../../lib/work";
import { useAppStore } from "../../store/app-store";
import { useUI } from "../../store/ui-store";
import { draftKey } from "../../store/work-drafts";
import { Ago } from "../../ui/elapsed";
import { Button } from "../../ui/primitives";
import { MarkdownChunk } from "../MessageTurn";
import { Section, Trouble } from "./detail-parts";
import { GrowingText, sends } from "./GrowingText";
import { useTaskWorkspace } from "./TaskBody";
import type { TaskEditor } from "./task-editor";
import { entryWords, foldEdits } from "./task-history";
import { keepText, textSaved, useTextDraft } from "./use-text-draft";

const FIRST = 20;
const MORE = 50;

export function TaskHistory({ task, editor, project }: { task: Task; editor: TaskEditor; project: string }) {
  const [count, setCount] = useState(FIRST);
  const workspace = useTaskWorkspace(project, task.links);
  const history = useMemo(() => foldEdits(task.history), [task.history]);
  const older = history.length - count;
  return (
    <Section title="기록">
      {older > 0 && (
        <Button size="xs" variant="ghost" className="touch-hit" onClick={() => setCount(count + MORE)}>
          이전 기록 보기 ({older})
        </Button>
      )}
      <ol className="space-y-2.5">
        {history.slice(-count).map(({ entry, times }) => (
          <li key={entry.id}>{entry.kind === "comment" ? <Comment entry={entry} workspace={workspace} /> : <Line entry={entry} times={times} />}</li>
        ))}
      </ol>
      <CommentBox task={task} editor={editor} />
    </Section>
  );
}

/** Leads to the session while the page knows it. */
function SessionName({ entry, children }: { entry: TaskEntry; children: string }) {
  const { session } = entry;
  const known = useAppStore((s) => Boolean(session && s.sessionsByKey[session]));
  if (!session || !known) return <span title={entry.label}>{children}</span>;
  return (
    <Lead title={`세션 열기: ${entry.label ?? ""}`} onClick={() => useUI.getState().openSession(session)}>
      {children}
    </Lead>
  );
}

function Lead({ title, onClick, children }: { title: string; onClick: () => void; children: string }) {
  return (
    <button type="button" title={title} onClick={onClick} className="touch-hit text-text underline decoration-border2 underline-offset-2 hover:decoration-current cursor-pointer">
      {children}
    </button>
  );
}

const Line = memo(function Line({ entry, times }: { entry: TaskEntry; times: number }) {
  const { lead, rest } = entryWords(entry);
  const run = entry.kind === "check" ? entry.from : undefined;
  return (
    <p className="text-[12.5px] text-dim break-words">
      {run ? (
        <Lead title="출력 보기" onClick={() => useUI.getState().setFlowDialog({ kind: "output", run })}>
          {lead}
        </Lead>
      ) : (
        <SessionName entry={entry}>{lead}</SessionName>
      )}
      {rest}
      {times > 1 && ` (${times}번)`} <Ago at={entry.at} className="text-[12px] text-faint whitespace-nowrap" />
    </p>
  );
});

const Comment = memo(function Comment({ entry, workspace }: { entry: TaskEntry; workspace: string }) {
  return (
    <div className="rounded-lg border border-border bg-bg px-3 py-2">
      <p className="mb-1 text-[12px] text-dim">
        <span className="font-medium text-text">{entry.actor === "user" ? "나" : <SessionName entry={entry}>에이전트</SessionName>}</span>
        <Ago at={entry.at} className="ml-2 text-faint" />
      </p>
      <MarkdownChunk text={entry.text ?? ""} workspaceId={workspace} className="text-[13px] break-words" />
    </div>
  );
});

function CommentBox({ task, editor }: { task: Task; editor: TaskEditor }) {
  const key = draftKey("comment", task.id);
  const text = useTextDraft(key)?.text ?? "";
  const [busy, setBusy] = useState(false);
  const [problem, setProblem] = useState("");
  async function send() {
    if (busy || !text.trim()) return;
    setBusy(true);
    const outcome = await editor.comment(text);
    setBusy(false);
    setProblem("problem" in outcome ? outcome.problem : "");
    if (outcome.ok) textSaved(key, text);
  }
  return (
    <div className="space-y-2">
      <GrowingText
        aria-label="댓글"
        placeholder="댓글 쓰기"
        readOnly={busy}
        value={text}
        onChange={(e) => {
          keepText(key, task.revision, e.target.value, "");
          setProblem("");
        }}
        onKeyDown={(e) => {
          if (!sends(e)) return;
          e.preventDefault();
          void send();
        }}
        className="min-h-[60px] border-border focus:border-accent bg-bg px-2.5 py-2 text-[13px] leading-relaxed"
      />
      {problem && <Trouble text={problem} />}
      <div className="flex justify-end">
        <Button disabled={busy || !text.trim()} onClick={() => void send()} title={shortcutLabel("Enter")}>
          {busy ? "남기는 중…" : "댓글 남기기"}
        </Button>
      </div>
    </div>
  );
}
