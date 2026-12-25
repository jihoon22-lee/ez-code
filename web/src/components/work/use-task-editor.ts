// One open task for the panel that shows it: what the lists know of it at
// once, then all of it, read again whenever its row in the lists changes.
import { useEffect, useMemo, useState } from "react";
import { useStore } from "zustand";
import type { Task, TaskRow } from "../../lib/work";
import { useListedTasks, useWork, type ListedTask } from "../../store/work";
import { createTaskEditor, type OpenTask, type TaskEditor } from "./task-editor";

export interface OpenedTask extends OpenTask {
  editor: TaskEditor;
  /** The task as a list has it, from whichever knows it better. */
  head?: ListedTask;
}

const newer = (row: TaskRow, task: Task) => row.revision > task.revision || row.updated > task.updated;

export function useTaskEditor(project: string, id: string): OpenedTask {
  const [editor] = useState(() => createTaskEditor(project, id));
  const { task, error, gone } = useStore(editor.state);
  const row = useListedTasks(project).find((t) => t.id === id);
  // One that is in no list (deleted, or done long ago) is looked at with every change of its Project.
  const others = useWork((s) => (row ? undefined : s.projects[project]));
  const version = row && `${row.revision} ${row.updated} ${JSON.stringify(row.links)}`;

  useEffect(() => editor.attach(), [editor]);
  useEffect(() => {
    editor.look(row);
    // The lists make new rows with every read: what the task is at counts, not the object.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [editor, version, others]);

  const head = useMemo(() => {
    if (!task || (row && newer(row, task))) return row;
    return { ...task, project: row?.project ?? project };
  }, [row, task, project]);
  return { editor, task, head, error, gone };
}
