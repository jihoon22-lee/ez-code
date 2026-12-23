import { Button } from "../../ui/primitives";
import type { DoneTasks } from "./use-done-tasks";

/** What leads to the done tasks the store does not keep, and why it did not. */
export function OlderDone({ done }: { done: DoneTasks }) {
  if (!done.more && !done.error) return null;
  return (
    <div className="flex flex-wrap items-center justify-center gap-2 py-1 text-[12px]">
      {done.error && (
        <span role="alert" className="text-danger break-words">
          이전 작업을 불러오지 못했습니다. {done.error}
        </span>
      )}
      <Button size="xs" variant="ghost" className="touch-hit" disabled={done.reading} onClick={done.readMore}>
        {done.reading ? "불러오는 중…" : done.error ? "다시 시도" : "더 보기"}
      </Button>
    </div>
  );
}
