// @vitest-environment happy-dom
import { beforeEach, expect, it } from "vitest";
import { componentFixture, project, session } from "../../tests/component-fixture";
import { newSessionDraftKey } from "../lib/new-session-draft";
import { useAppStore } from "./app-store";
import { startFrom, startHere } from "./start-from";
import { useUI } from "./ui-store";

const other = { ...project, id: "q", name: "메모" };
componentFixture(() => undefined);
const ui = () => useUI.getState();
const draft = (of: string) => ui().drafts[newSessionDraftKey(of)];
/** The Project and folder the screen stands for, and whether it is a new one since `round`. */
const screen = (round: number) => [ui().mainView, ui().draftProjectId, ui().draftWorkspaceId, ui().draftRound > round];

beforeEach(() => {
  useAppStore.setState({ projects: [project, other], sessionsByKey: { [session.key]: { ...session, project: "q" } } });
  useUI.setState({ draftProjectId: "", draftWorkspaceId: "" });
});

it("starts in the Project of the session on screen", () => {
  startHere();
  expect(screen(0).slice(0, 2)).toEqual(["draft", "p"]);
  ui().openSession(session.key);
  startHere();
  expect(ui().draftProjectId).toBe("q");
  // And where that was, once no session is on screen.
  ui().openOverview();
  startHere();
  expect(ui().draftProjectId).toBe("q");
});

it("comes back to a text that was not sent yet", () => {
  ui().openDraftSession("p", "w");
  ui().setDraft(newSessionDraftKey("p"), "고쳐 줘");
  ui().openSession(session.key);
  startHere();
  expect(screen(0).slice(0, 2)).toEqual(["draft", "p"]);
  // Asked for where it is open already, it stays as it is.
  ui().openDraftSession("p", "w");
  const { draftRound, draftAsked } = ui();
  startHere();
  expect(screen(draftRound)).toEqual(["draft", "p", "w", false]);
  expect(ui().draftAsked).not.toBe(draftAsked);
});

it("puts a text after what was typed, and the caret before it", () => {
  ui().setDraft(newSessionDraftKey("p"), "먼저 읽어 줘");
  startFrom("p", "w2", "이슈 #12\n\n> 지워 주세요.");
  expect(draft("p")).toBe("먼저 읽어 줘\n\n이슈 #12\n\n> 지워 주세요.");
  expect(screen(0)).toEqual(["draft", "p", "w2", true]);
  expect(ui().draftAsked.caret).toBe("먼저 읽어 줘\n\n".length);

  // Once more, and another one: the screen that is open for the Project takes them as it is.
  const { draftRound } = ui();
  startFrom("p", "w", "이슈 #12\n\n> 지워 주세요.");
  expect(draft("p")).toBe("먼저 읽어 줘\n\n이슈 #12\n\n> 지워 주세요.");
  startFrom("p", "w", "메모");
  expect([ui().draftRound === draftRound, ui().draftAsked.caret]).toEqual([true, draft("p").lastIndexOf("메모")]);
  startFrom("q", "", "메모");
  expect([draft("q"), ...screen(draftRound)]).toEqual(["메모", "draft", "q", "", true]);
});
