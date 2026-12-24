// What stands in the place of a diff when there is no file: why, or that it is being read.
import { refusalText } from "../../../store/work-actions";
import { Button } from "../../../ui/primitives";
import type { ReviewView, useReviewFiles } from "./use-review-files";

export function NoFiles({ view, review }: { view?: ReviewView; review: ReturnType<typeof useReviewFiles> }) {
  const { loaded, error, flow, git, base, reload } = review;
  if (error !== undefined && !loaded) {
    return (
      <div role="alert" className="flex flex-col items-center gap-3 px-4 py-12 text-center text-[12.5px] text-danger">
        변경 목록을 읽지 못했습니다. {refusalText(error)}
        <Button onClick={reload}>다시 시도</Button>
      </div>
    );
  }
  const said =
    flow?.git === false || git?.available === false
      ? "Git 저장소가 아니어서 비교할 것이 없습니다."
      : !view || !loaded
        ? "변경 목록을 불러오는 중…"
        : view === "base" && !base
          ? "아직 커밋이 없어 비교할 기준이 없습니다."
          : view === "base"
            ? "기준에서 바뀐 파일이 없습니다."
            : "커밋하지 않은 변경이 없습니다.";
  return (
    <p role="status" className="px-4 py-12 text-center text-[12.5px] text-dim">
      {said}
    </p>
  );
}
