// A session that the account's usage limit has stopped: when that is over, and
// the user's choice to have it go on then, once or every time.
import { useState } from "react";
import { CalendarClock } from "lucide-react";
import { whenText } from "../lib/progress";
import { reportFailure } from "../lib/refusal";
import { cancelResume, resumeAfterLimit, resumeAlways, useSessionResume } from "../store/session-resume";
import type { ProgressSummary } from "../lib/types";
import { Button, Switch } from "../ui/primitives";
import { useTimeText } from "../ui/elapsed";

function useStep(): [busy: boolean, run: (trouble: string, step: () => Promise<unknown>) => void] {
  const [busy, setBusy] = useState(false);
  return [
    busy,
    (trouble, step) => {
      if (busy) return;
      setBusy(true);
      step()
        .catch((err: unknown) => reportFailure(trouble, err))
        .finally(() => setBusy(false));
    },
  ];
}

/** Part of the bar above the composer while the limit stands in the way. */
export function LimitLine({ sessionKey, summary }: { sessionKey: string; summary: ProgressSummary & { limit: number } }) {
  const { data } = useSessionResume(sessionKey);
  const [busy, run] = useStep();
  const planned = summary.wait?.kind === "limit" ? summary.wait.until : undefined;
  const over = useTimeText((now) => (summary.limit <= now ? "over" : "")) !== "";
  return (
    <div data-session-limit className="flex flex-wrap items-center gap-x-3 gap-y-1.5 border-b border-border px-3 py-2 last:border-b-0">
      <span className="flex min-w-0 flex-1 basis-56 items-center gap-2 text-text">
        <CalendarClock size={13} aria-hidden className="shrink-0 text-dim" />
        <span className="min-w-0 break-words">
          {planned ? `${whenText(planned)}에 이어서 하라는 메시지를 보냅니다.` : over ? "사용 한도가 풀렸습니다." : `사용 한도가 ${whenText(summary.limit)}에 풀립니다.`}
        </span>
      </span>
      <span className="flex items-center gap-3">
        <AutoResume sessionKey={sessionKey} />
        {planned ? (
          <Button size="xs" className="touch-hit" disabled={busy || !data?.schedule} onClick={() => run("예약을 취소하지 못했습니다", () => cancelResume(sessionKey, data!.schedule!))}>
            취소
          </Button>
        ) : (
          <Button size="xs" className="touch-hit" disabled={busy} onClick={() => run("이어가기를 예약하지 못했습니다", () => resumeAfterLimit(sessionKey))}>
            {over ? "이어가기" : "풀리면 이어가기"}
          </Button>
        )}
      </span>
    </div>
  );
}

function AutoResume({ sessionKey }: { sessionKey: string }) {
  const { data } = useSessionResume(sessionKey);
  const [busy, run] = useStep();
  if (!data) return null;
  return (
    <label className="flex cursor-pointer items-center gap-1.5 text-dim">
      <input
        type="checkbox"
        checked={data.auto}
        disabled={busy}
        onChange={(e) => run("설정을 저장하지 못했습니다", () => resumeAlways(sessionKey, e.target.checked))}
        className="accent-accent"
      />
      앞으로도 자동으로
    </label>
  );
}

/** The same choice before there is a limit, among the details of the session. */
export function AutoResumeSwitch({ sessionKey }: { sessionKey: string }) {
  const { data } = useSessionResume(sessionKey);
  const [busy, run] = useStep();
  if (!data) return null;
  return (
    <Switch
      checked={data.auto}
      disabled={busy}
      onChange={(auto) => run("설정을 저장하지 못했습니다", () => resumeAlways(sessionKey, auto))}
      label="사용 한도가 풀리면 이어가기"
      description="사용 한도 때문에 멈추면, CLI가 알려 준 해제 시각 1분 뒤에 이어서 하라는 메시지를 보냅니다."
    />
  );
}
