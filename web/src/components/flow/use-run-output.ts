import { useCallback, useEffect, useRef, useState } from "react";
import { ApiError } from "../../lib/api";
import { createCoalescedTask, type CoalescedTask } from "../../lib/coalesce";
import { fetchOutput, isActive, type CommandOutput } from "../../lib/flow";
import { streamBus } from "../../store/app-store";

/** Between two looks at a run that goes on; its output is not sent by itself. */
const AGAIN_MS = 1500;

export interface RunOutput {
  /** The last answer, kept while a newer one fails. */
  answer?: CommandOutput;
  /** Why what is shown may be old, or why nothing is. */
  error?: unknown;
  read: () => void;
}

/** Only the last runs of a Project are kept. */
export const isGone = (error: unknown) => error instanceof ApiError && error.status === 404;

/** What a run printed: read again while it goes on, and once more when it is said to have changed. */
export function useRunOutput(id: string): RunOutput {
  const [state, setState] = useState<Pick<RunOutput, "answer" | "error">>({});
  const task = useRef<CoalescedTask | null>(null);
  const read = useCallback(() => task.current?.request(), []);
  useEffect(() => {
    const reading = createCoalescedTask(async (signal) => {
      try {
        const answer = await fetchOutput(id, signal);
        if (!signal.aborted) setState({ answer });
      } catch (error) {
        if (!signal.aborted) setState((was) => ({ ...was, error }));
      }
    });
    task.current = reading;
    read();
    const stops = [streamBus.onCommandRun((run) => run.id === id && read()), streamBus.onResync(read)];
    return () => {
      for (const stop of stops) stop();
      reading.dispose();
    };
  }, [id, read]);

  const { answer, error } = state;
  const goesOn = answer !== undefined && isActive(answer.run) && !isGone(error);
  useEffect(() => {
    if (!goesOn) return;
    // Each answer (`state`) plans the next look, so that a slow one is never overtaken.
    const timer = setTimeout(read, AGAIN_MS);
    return () => clearTimeout(timer);
  }, [state, goesOn, read]);
  // What a run printed until its end is all there is.
  return { answer, error: answer && !isActive(answer.run) ? undefined : error, read };
}
