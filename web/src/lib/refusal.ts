import { toast, useToasts } from "../store/toast-store";
import { ApiError } from "./api";

/**
 * A 409 from a Git operation is the Daemon declining on purpose and saying
 * why (a path goes through a Git filter, a run is active). The user has to
 * read the reason and act on it, so it cannot disappear after a few seconds.
 */
export function isRefusal(err: unknown): err is ApiError {
  return err instanceof ApiError && err.status === 409;
}

/** Reports a failed action: a refusal stays until closed, anything else is a normal toast. */
export function reportFailure(title: string, err: unknown): void {
  const detail = err instanceof ApiError ? err.message : undefined;
  if (isRefusal(err)) {
    useToasts.getState().push({ kind: "error", title, detail }, true);
    return;
  }
  toast(title, "error", detail);
}
