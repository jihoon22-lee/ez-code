// The question to GitHub about the branch of a Workspace. The Daemon watches a
// pull request by itself: the page asks when the card opens or comes to
// another branch, and when the user wants to know now.
import { useCallback, useEffect, useState } from "react";
import type { WorkspaceFlow } from "../../lib/flow";
import { askPull, workspaceFlow } from "../../store/flow";
import { refusalText } from "../../store/work-actions";
import { onDefault } from "./flow-words";

export interface AskedPull {
  busy: boolean;
  /** Why ez-code gave no answer. What GitHub refused is in PullRepository.problem. */
  trouble: string;
  /** The Workspace and GitHub, both read again now. */
  refresh: () => void;
}

/** The Daemon refuses the question where there is nothing to ask. */
const asks = (flow: WorkspaceFlow | undefined) => Boolean(flow?.login && flow.repository && flow.branch && !onDefault(flow));

export function useAskedPull(workspace: string, flow: WorkspaceFlow | undefined): AskedPull {
  const [state, setState] = useState({ busy: false, trouble: "" });
  const ask = useCallback(
    async (fresh: boolean) => {
      setState({ busy: true, trouble: "" });
      let trouble = "";
      try {
        await askPull(workspace, fresh, flow?.repository);
      } catch (err) {
        trouble = refusalText(err);
      }
      setState({ busy: false, trouble });
    },
    [workspace, flow?.repository],
  );
  const about = asks(flow) ? `${flow!.repository}\n${flow!.branch}` : "";
  useEffect(() => {
    if (about) void ask(false);
  }, [about, ask]);
  return {
    ...state,
    refresh: () => {
      void workspaceFlow.reload(workspace);
      void ask(true);
    },
  };
}
