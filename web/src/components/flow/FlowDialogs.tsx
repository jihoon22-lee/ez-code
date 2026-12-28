// The dialogs on the way of a change, over whatever screen opened them.
import { useUI } from "../../store/ui-store";
import { CommandsDialog } from "./CommandsDialog";
import { FailureDialog } from "./FailureDialog";
import { MergeDialog } from "./MergeDialog";
import { OutputDialog } from "./OutputDialog";
import { PullDialog } from "./PullDialog";
import { ReviewDialog } from "./ReviewDialog";
import { ReclaimDialog, WorktreesDialog } from "./WorktreesDialog";

export function FlowDialogs() {
  const dialog = useUI((s) => s.flowDialog);
  const close = () => useUI.getState().setFlowDialog(null);
  switch (dialog?.kind) {
    case "output":
      return <OutputDialog key={dialog.run} run={dialog.run} onClose={close} />;
    case "commands":
      return <CommandsDialog project={dialog.project} onClose={close} />;
    case "review":
      return <ReviewDialog key={dialog.workspace} workspace={dialog.workspace} session={dialog.session} since={dialog.since} onClose={close} />;
    case "pull":
      return <PullDialog workspace={dialog.workspace} task={dialog.task} onClose={close} />;
    case "merge":
      return <MergeDialog workspace={dialog.workspace} onClose={close} />;
    case "failure":
      return <FailureDialog workspace={dialog.workspace} repository={dialog.repository} number={dialog.number} check={dialog.check} session={dialog.session} onClose={close} />;
    case "worktrees":
      return <WorktreesDialog project={dialog.project} onClose={close} />;
    case "reclaim":
      return <ReclaimDialog worktree={dialog.worktree} onClose={close} />;
  }
  return null;
}
