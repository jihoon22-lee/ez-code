import { useEffect, useEffectEvent, useRef, useState } from "react";
import { getFocusedSessionKey, useUI, type MessageFocusTarget } from "../store/ui-store";
import { Button } from "../ui/primitives";

const pageLimit = 20;

export function HistoryTarget({
  target, focused, index, waiting, cursor, headError, pageError, load, retryHead, found,
}: {
  target: MessageFocusTarget;
  focused: boolean;
  index: number;
  waiting: boolean;
  cursor: string;
  headError: string;
  pageError: string;
  load: () => void;
  retryHead: () => void;
  found: (index: number) => void;
}) {
  const pages = useRef(new Set<string>());
  const [paused, setPaused] = useState<"limit" | "repeated" | "">("");
  const [attempt, setAttempt] = useState(0);
  const page = useEffectEvent(load);
  const reveal = useEffectEvent(found);
  const cancel = () => useUI.getState().clearMessageTarget(target.seq);
  const back = () => {
    cancel();
    useUI.getState().setCommandPaletteOpen(true, target.search ?? { query: target.query ?? "" });
  };

  // A pending page of this session must never initiate a jump in another
  // pane, or resume automatic reads after the user has moved on.
  useEffect(() => useUI.subscribe((now, prev) => {
    if (now.messageTarget?.seq === target.seq && getFocusedSessionKey(prev) === target.sessionKey &&
        getFocusedSessionKey(now) !== target.sessionKey) now.clearMessageTarget(target.seq);
  }), [target]);

  useEffect(() => {
    if (!focused || useUI.getState().messageTarget?.seq !== target.seq) return;
    if (index >= 0) {
      reveal(index);
      useUI.getState().clearMessageTarget(target.seq);
      return;
    }
    if (waiting || headError || pageError || !cursor || paused) return;
    if (pages.current.size >= pageLimit || pages.current.has(cursor)) {
      setPaused(pages.current.size >= pageLimit ? "limit" : "repeated");
      return;
    }
    pages.current.add(cursor);
    page();
  }, [target, focused, index, waiting, cursor, headError, pageError, paused, attempt]);

  const error = headError || pageError;
  const resume = () => {
    pages.current.clear();
    setPaused("");
    if (headError) retryHead();
    else if (pageError) {
      pages.current.add(cursor);
      load();
    } else setAttempt((v) => v + 1);
  };
  if (!focused || index >= 0) return null;
  const notice = waiting ? "검색한 메시지를 찾고 있습니다…"
    : error ? `기록을 불러오지 못해 이동을 멈췄습니다. ${error}`
    : !cursor ? "기록의 처음까지 확인했지만 이 메시지를 찾을 수 없습니다. 삭제되었거나 대화가 변경됐을 수 있습니다."
    : paused === "limit" ? `이전 기록 ${pageLimit}페이지를 확인했습니다. 더 오래된 기록이 남아 있습니다.`
    : paused ? "이전 기록의 위치가 바뀌지 않아 이동을 멈췄습니다."
    : "검색한 메시지를 찾고 있습니다…";
  return (
    <div data-history-target className="flex shrink-0 flex-wrap items-center gap-2 touch:gap-y-[12px] border-b border-border bg-panel px-3 py-2 text-12">
      <span role="status" className="min-w-0 flex-auto break-words">{notice}</span>
      {!waiting && (error || (paused && cursor)) && (
        <Button size="24" variant="primary" onClick={resume}>{paused === "limit" ? "이전 기록 더 찾기" : "이동 다시 시도"}</Button>
      )}
      <Button size="24" onClick={back}>검색 결과로 돌아가기</Button>
      <Button size="24" variant="ghost" onClick={cancel}>{waiting ? "이동 중단" : "안내 닫기"}</Button>
    </div>
  );
}
