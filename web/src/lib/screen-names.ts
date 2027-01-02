// What a screen is called: in its heading, in the command palette and in the
// title of the page. Those whose name is translated have it in lib/i18n.
import { GROUP_LABEL } from "./progress";

export const SCREEN_NAME = {
  session: "세션",
  running: GROUP_LABEL.working,
  attention: GROUP_LABEL.reply,
  review: GROUP_LABEL.done,
  work: "작업과 메모",
  schedules: "예약",
  usage: "사용량",
  diagnostics: "진단",
  providers: "Provider 관리",
} as const;
