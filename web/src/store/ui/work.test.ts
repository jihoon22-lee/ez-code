import { beforeEach, expect, it } from "vitest";
import { useUI } from "../ui-store";

const start = useUI.getState();
beforeEach(() => useUI.setState(start, true));
const at = () => {
  const { mainView, workTab, workProject, workItem } = useUI.getState();
  return { mainView, workTab, workProject, item: workItem?.id };
};

it("opens an item in a part of the screen that lists its kind", () => {
  const { openWork } = useUI.getState();
  openWork(undefined, { kind: "note", project: "p", id: "n" });
  expect(at()).toEqual({ mainView: "work", workTab: "notes", workProject: "", item: "n" });
  openWork(undefined, { kind: "task", project: "p", id: "t" });
  expect(at()).toMatchObject({ workTab: "list", item: "t" });
  openWork("board");
  expect(at()).toMatchObject({ workTab: "board", item: undefined });
  openWork(undefined, { kind: "task", project: "p", id: "t" });
  expect(at()).toMatchObject({ workTab: "board", item: "t" });
});

it("keeps the user's Project filter unless it would hide what is opened", () => {
  const { openWork, setWorkProject } = useUI.getState();
  setWorkProject("p");
  openWork();
  openWork(undefined, { kind: "task", project: "p", id: "t" });
  expect(at().workProject).toBe("p");
  openWork(undefined, { kind: "task", project: "q", id: "t" });
  expect(at().workProject).toBe("");
});
