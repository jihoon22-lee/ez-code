// Static render (the web suite has no DOM): a schedule whose target is gone,
// as the 응답 필요 list, its quick view and the overview show it.
import { renderToStaticMarkup } from "react-dom/server";
import { describe, expect, it } from "vitest";
import type { ScheduleNoticeItem } from "../../lib/schedule-notices";
import type { Project } from "../../lib/types";
import { noticePlace, ScheduleNoticeCard } from "./ScheduleNoticeCard";

const project: Project = {
  id: "proj",
  name: "ez-code",
  directory: "/w/ez-code",
  order: 0,
  favorite: false,
  workspaces: [
    { id: "ws", host: "h", directory: "/w/ez-code", primary: true },
    { id: "ws2", host: "h", directory: "/w/ez-code-fix", branch: "fix/queue" },
  ],
};

const item = (over: Partial<ScheduleNoticeItem> = {}): ScheduleNoticeItem => ({
  id: "sch_0123456789abcdef",
  name: "아침 빌드 확인",
  project: "proj",
  workspace: "ws2",
  session: "p~s1",
  enabled: true,
  notice: { code: "deleted", message: "대상 세션이 삭제되었습니다." },
  ...over,
});

const render = (over: Partial<ScheduleNoticeItem> = {}) =>
  renderToStaticMarkup(<ScheduleNoticeCard item={item(over)} projects={[project]} onEdit={() => {}} />).replace(/<!-- -->/g, "");

describe("a schedule's notice card", () => {
  it("names the schedule, what is gone, where it runs and what to do, with the way to its edit dialog", () => {
    const html = render();
    for (const text of [
      'data-schedule-notice="sch_0123456789abcdef"',
      'aria-label="예약 아침 빌드 확인"',
      "아침 빌드 확인",
      "대상 세션이 삭제되었습니다.",
      "ez-code · ",
      "대상을 되돌리거나, 예약을 편집해 다른 대상을 고르거나, 예약을 삭제하세요.",
      "예약 편집",
    ]) {
      expect(html).toContain(text);
    }
    expect(html).not.toContain("꺼짐");
  });

  it("says when the schedule is off", () => {
    expect(render({ enabled: false })).toContain("꺼짐");
  });

  it("names the project alone when the workspace is not registered any more, and nothing for an unknown project", () => {
    expect(noticePlace({ project: "proj", workspace: "gone" }, [project])).toBe("ez-code");
    expect(noticePlace({ project: "other", workspace: "ws" }, [project])).toBe("");
    expect(noticePlace({ project: "proj", workspace: "ws" }, [project])).toMatch(/^ez-code · /);
  });
});
