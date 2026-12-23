import { assignedSession } from "../../lib/work";
import { useAppStore } from "../../store/app-store";
import type { ListedTask } from "../../store/work";
import { FlowCard } from "../flow/FlowCard";
import { workspaceOfTask } from "../flow/workspace-of";
import { Section } from "./detail-parts";

/** What came of the task in the Workspace it is worked on in, while that is registered. */
export function TaskFlow({ task }: { task: ListedTask }) {
  const workspace = useAppStore((s) => workspaceOfTask(task, s.projects.find((p) => p.id === task.project)?.workspaces ?? [], s.sessionsByKey));
  if (!workspace) return null;
  return (
    <Section title="변경과 PR">
      <FlowCard key={workspace} workspace={workspace} session={assignedSession(task)?.target} task={task.id} />
    </Section>
  );
}
