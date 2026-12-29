import type { EditorFile } from "../../store/editor-buffers";

/**
 * Why the open file is read-only in the editor, or undefined when it can be
 * edited and saved. A save sends the ETag the file was opened with and the
 * Daemon refuses a save of an existing file without one, so a file that came
 * without an ETag (its preview was cut, or the Daemon sent none) could only
 * be saved by overwriting whatever is on disk: it is not editable at all.
 */
export function fileEditBlock(file: Pick<EditorFile, "binary" | "truncated" | "etag"> & { content?: string }): string | undefined {
  if (file.binary) return "바이너리 파일은 편집할 수 없습니다.";
  if (file.truncated) {
    return typeof file.content === "string"
      ? "읽기 전용: 파일이 커서 일부만 불러왔습니다. 전체 내용을 받지 못한 파일은 안전하게 저장할 수 없습니다."
      : "읽기 전용: 파일이 너무 커서 내용을 표시할 수 없습니다. 편집 한도는 UTF-8 기준 1 MiB입니다.";
  }
  if (!file.etag) return "읽기 전용: 파일 버전 정보를 받지 못해 안전하게 저장할 수 없습니다. 파일을 다시 열어 보세요.";
  return undefined;
}
