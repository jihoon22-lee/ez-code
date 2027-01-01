// The notifications of an open tab that is hidden: a request, a form an agent
// drew in a conversation, the end of a run. A push for the same event has the
// same tag, so the browser shows one of the two (lib/tab-notification.ts).
import { useEffect } from "react";
import { askText, failureText, resultText, unprepared } from "../lib/progress";
import type { ProgressSummary } from "../lib/types";
import { getSessionForest } from "../lib/session-forest";
import { showTabNotification } from "../lib/tab-notification";
import { useAppStore } from "../store/app-store";
import { useProgressStore } from "../store/progress";
import { useUI } from "../store/ui-store";
import { UNTITLED } from "./SessionRow";

const allowed = () => document.hidden && typeof Notification !== "undefined" && Notification.permission === "granted";

function show(title: string, body: string, tag: string, session: string) {
  showTabNotification(title, { body, tag, data: { url: `/?session=${encodeURIComponent(session)}`, session } });
}

/**
 * What became of a session between two looks that is worth a notification. A
 * session met for the first time is none, and neither is work that a Provider
 * took down with it: all of its sessions end then at once.
 */
export function newsOf(was: ProgressSummary | undefined, now: ProgressSummary): "form" | "done" | "failed" | "unprepared" | "" {
  if (!was) return "";
  if (now.state === "reply") return now.ask?.kind === "form" && was.ask?.kind !== "form" ? "form" : "";
  if (now.state !== "done" && now.state !== "failed") return "";
  if (unprepared(now)) return unprepared(was) && was.state === "failed" && was.since === now.since ? "" : "unprepared";
  if (now.outcome === "cut" || now.outcome === "unknown") return "";
  if (now.state === was.state && now.ended === was.ended && was.outcome !== "unknown") return "";
  return now.state;
}

export function TabNotifications() {
  const enabled = useUI((s) => s.desktopNotifications);
  useEffect(() => {
    if (!enabled) return;
    const requests = useAppStore.subscribe((s, before) => {
      if (s.attention === before.attention || !allowed()) return;
      const known = new Set(before.attention.map((a) => a.id));
      for (const item of s.attention) {
        if (known.has(item.id)) continue;
        show("ez-code 응답 필요", item.title || (item.kind === "permission" ? "권한 승인 요청이 도착했습니다." : "에이전트 질문이 도착했습니다."), `ez-att-${item.id}`, item.session);
      }
    });
    const progress = useProgressStore.subscribe((s, before) => {
      if (s.places === before.places || !allowed()) return;
      const { sessionsByKey, listed } = useAppStore.getState();
      const { parentOf } = getSessionForest(listed);
      for (const key of Object.keys(s.places)) {
        if (s.places[key] === before.places[key] || parentOf.has(key)) continue;
        const now = s.summaries[key];
        const news = newsOf(before.summaries[key], now);
        if (!news) continue;
        const title = `"${sessionsByKey[key]?.title || UNTITLED}"`;
        if (news === "form") show("ez-code 응답 필요", `${title} ${askText(now.ask!)}`, `ez-form-${key}`, key);
        else if (news === "unprepared") show("ez-code 준비 명령 실패", `${title} ${failureText(now)}`, `ez-done-${key}`, key);
        else if (news === "failed") show("ez-code 실행 실패", `${title} ${failureText(now)}`, `ez-done-${key}`, key);
        else show("ez-code 실행 완료", `${title} ${resultText(now)}`, `ez-done-${key}`, key);
      }
    });
    return () => {
      requests();
      progress();
    };
  }, [enabled]);
  return null;
}
