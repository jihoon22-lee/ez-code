// The tools beside the conversation, by the name and in the order every place
// shows them: their own row, its 더보기 menu and the command palette.

interface ToolText {
  label: string;
  /** What it holds, in a few words. */
  about: string;
  /** Other words people look for it by. */
  words?: string;
  /** Stands in 더보기 until it is opened. */
  more?: boolean;
}

export const TOOLS = [
  { id: "git", label: "변경", about: "바뀐 파일, Diff, 커밋", words: "Git 변경 / Diff" },
  { id: "files", label: "파일", about: "파일 탐색기와 편집기" },
  { id: "terminal", label: "터미널", about: "명령 실행" },
  { id: "github", label: "GitHub", about: "이슈와 PR", words: "GitHub 이슈 / PR" },
  { id: "usage", label: "사용량", about: "토큰과 서버 부하", words: "토큰 사용량 / 부하", more: true },
  { id: "extensions", label: "확장", about: "MCP, 스킬, 플러그인", words: "MCP Skill Plugin", more: true },
  { id: "surfaces", label: "Surface", about: "에이전트가 만든 화면", more: true },
  { id: "media", label: "미디어", about: "이미지, 영상, 소리, 문서", more: true },
] as const satisfies readonly (ToolText & { id: string })[];

/** A tool by the name it is stored under, which stays what it was. */
export type ToolId = (typeof TOOLS)[number]["id"];

export type Tool = ToolText & { id: ToolId };

export function isToolId(v: unknown): v is ToolId {
  return TOOLS.some((t) => t.id === v);
}
