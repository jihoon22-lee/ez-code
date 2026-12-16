// Words of the Native session controls, kept apart from lib/session-controls.ts
// (which reads the app store) so that menus and the live spec
// (tests/native-live.pw.ts) can use them without the store.

// "session-activity-v1" (session rows with `retry` and `compaction`, streamed
// shell output) needs no check: an older Daemon sends none of it.

/** Every name and sentence of the controls, the same wherever they appear. */
export const SESSION_CONTROL_TERMS = {
  compact: "대화 압축",
  compactTitle: "대화를 압축할까요?",
  compactText: "지금까지의 대화를 요약해 다음 요청부터 그 요약을 씁니다. 대화 기록은 그대로 남습니다.",
  compactConfirm: "압축",
  compactCancel: "취소",
  compactUnavailable: "이 Provider에서는 대화 압축을 쓸 수 없습니다.",
  compactRunning: "실행 중에는 압축할 수 없습니다.",
  compactBusy: "압축하는 중입니다.",
  compactFailed: "대화 압축 실패",
  background: "백그라운드로 전환",
  backgroundPending: "전환하는 중…",
  backgroundDone: "명령을 백그라운드로 옮겼습니다. 끝나면 결과가 이 세션에 이어집니다.",
  backgroundFailed: "백그라운드 전환 실패",
} as const;
