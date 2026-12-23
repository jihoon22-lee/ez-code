// A prompt about a failed check, to be looked at and sent (part c).
import type { PullCheck } from "../../lib/flow";

export function FailureDialog(_: { workspace: string; number: number; check: PullCheck; session?: string; onClose: () => void }) {
  return null;
}
