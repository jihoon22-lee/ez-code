import { isChunkLoadError } from "./chunk-error";

/**
 * What to tell the user when a code chunk the editor needs did not load. A
 * missing file after a deploy is fixed by a reload; a lost connection by
 * trying again, so the two are told apart.
 */
export function importFailureText(err: unknown): { title: string; detail: string; reload: boolean } {
  const chunk = err instanceof Error && isChunkLoadError(err);
  return chunk
    ? { title: "편집기를 불러오지 못했습니다", detail: "앱이 새 버전으로 업데이트되었을 수 있습니다. 페이지를 새로고침하세요.", reload: true }
    : { title: "편집기를 불러오지 못했습니다", detail: "네트워크 상태를 확인한 뒤 다시 시도하세요.", reload: false };
}
