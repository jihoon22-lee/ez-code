// The dialogs on the way of a change, over whatever screen opened them.
import { useState } from "react";
import type { FlowDialog } from "../../store/ui/flow";
import { useUI } from "../../store/ui-store";
import { BeforeDialogs, focused } from "../../ui/dialog";
import { CommandsDialog } from "./CommandsDialog";
import { FailureDialog } from "./FailureDialog";
import { MergeDialog } from "./MergeDialog";
import { OutputDialog } from "./OutputDialog";
import { PullDialog } from "./PullDialog";
import { RemovalDialog } from "./RemovalDialog";
import { ReviewDialog } from "./ReviewDialog";
import { ReclaimDialog, WorktreesDialog } from "./WorktreesDialog";

export function FlowDialogs() {
  // One leads to the next, such as from the review to the pull request.
  const [before] = useState(focused);
  return (
    <BeforeDialogs value={before}>
      <Dialog />
    </BeforeDialogs>
  );
}

function Dialog() {
  const dialog = useUI((s) => s.flowDialog);
  const close = (then?: FlowDialog) => useUI.getState().setFlowDialog(then ?? null);
  switch (dialog?.kind) {
    case "output":
      return <OutputDialog key={dialog.run} run={dialog.run} session={dialog.session} onClose={() => close()} />;
    case "commands":
      return <CommandsDialog project={dialog.project} onClose={() => close()} />;
    case "review":
      return <ReviewDialog key={dialog.workspace} workspace={dialog.workspace} session={dialog.session} since={dialog.since} card={dialog.card} onClose={() => close()} />;
    case "pull":
      return <PullDialog workspace={dialog.workspace} task={dialog.task} card={dialog.card} onClose={() => close()} />;
    case "merge":
      return <MergeDialog workspace={dialog.workspace} task={dialog.task} onClose={() => close()} />;
    case "failure":
      return <FailureDialog workspace={dialog.workspace} failed={dialog.failed} session={dialog.session} onClose={() => close()} />;
    case "worktrees":
      return <WorktreesDialog project={dialog.project} then={dialog.then} onClose={() => close(dialog.then)} />;
    case "reclaim":
      return <ReclaimDialog worktree={dialog.worktree} then={dialog.then} onClose={() => close(dialog.then)} />;
    case "removal":
      return <RemovalDialog key={`${dialog.project} ${dialog.workspace}`} project={dialog.project} workspace={dialog.workspace} look={dialog.look} onClose={() => close()} />;
  }
  return null;
}
