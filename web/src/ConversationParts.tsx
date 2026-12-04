import { Fragment, type ReactNode } from "react";
import type { ConversationPart, Message } from "./state";
import { LocalMarkdown } from "./LocalMarkdown";

const labels: Record<string, string> = {
  run: "실행",
  job: "백그라운드 작업",
  subagent: "하위 Agent",
  reasoning: "관측된 추론",
  tool: "도구 실행",
  retry: "재시도",
  error: "오류",
  compaction: "대화 압축",
  idle: "실행 결과",
  shell: "셸 실행",
  subtask: "하위 작업",
  patch: "파일 변경",
  file: "파일",
};
const statuses: Record<string, string> = {
  completed: "완료",
  running: "실행 중",
  streaming: "입력 중",
  pending: "대기",
  error: "오류",
  failed: "실패",
  succeeded: "완료",
  interrupted: "중단",
};
const inspection = new Set(["read", "grep", "glob", "search", "list"]);
export function ConversationParts({
  message,
  attached,
  openFile,
}: {
  message: Message;
  attached: (call?: string) => ReactNode;
  openFile?: (path: string) => void;
}) {
  let offset = 0;
  const parts = message.parts ?? [];
  const nodes: ReactNode[] = [];
  function detail(part: ConversationPart) {
    return (
      <Fragment key={part.kind + ":" + part.id}>
        <details className="turn-operation">
          <summary>
            {part.name || labels[part.kind] || part.kind}
            {part.status && (
              <small>{statuses[part.status] ?? part.status}</small>
            )}
          </summary>
          {part.path &&
            (openFile ? (
              <button type="button" onClick={() => openFile(part.path!)}>
                {part.path}
              </button>
            ) : (
              <code>{part.path}</code>
            ))}
          {part.detail && <pre>{part.detail}</pre>}
        </details>
        {part.call && attached(part.call)}
      </Fragment>
    );
  }
  for (let i = 0; i < parts.length; i++) {
    const part = parts[i];
    if (part.kind === "text") {
      const end = Math.min(
        message.text.length,
        Math.max(offset, part.end ?? offset),
      );
      if (end > offset)
        nodes.push(
          <LocalMarkdown
            key={"text:" + part.id}
            text={message.text.slice(offset, end)}
            mode="conversation"
          />,
        );
      offset = end;
    } else if (part.kind === "tool" && inspection.has(part.name ?? "")) {
      const group = [part];
      while (
        i + 1 < parts.length &&
        parts[i + 1].kind === "tool" &&
        inspection.has(parts[i + 1].name ?? "")
      )
        group.push(parts[++i]);
      nodes.push(
        group.length === 1 ? (
          detail(part)
        ) : (
          <details className="turn-operation" key={"group:" + part.id}>
            <summary>파일 읽기·검색 {group.length}건</summary>
            {group.map(detail)}
          </details>
        ),
      );
    } else nodes.push(detail(part));
  }
  return (
    <>
      {nodes}
      {offset < message.text.length && (
        <LocalMarkdown text={message.text.slice(offset)} mode="conversation" />
      )}
      {attached()}
    </>
  );
}
