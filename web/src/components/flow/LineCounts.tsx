import type { FlowNumbers } from "../../lib/flow";
import { cn } from "../../lib/utils";

const number = (n: number) => n.toLocaleString("ko-KR");

/** "+9 −1", without the one of which there is none. */
export function LineCounts({ of: { added = 0, deleted = 0 }, className }: { of: Pick<FlowNumbers, "added" | "deleted">; className?: string }) {
  return (
    <span className={cn("tabular-nums", className)}>
      {added > 0 && <span className="text-success">+{number(added)}</span>}
      {added > 0 && deleted > 0 && " "}
      {deleted > 0 && <span className="text-danger">−{number(deleted)}</span>}
    </span>
  );
}
