// @vitest-environment happy-dom
import { beforeEach, expect, it } from "vitest";
import { componentFixture, type Call } from "../../../tests/component-fixture";
import { useAppStore } from "../../store/app-store";
import { useToasts } from "../../store/toast-store";
import { useUI } from "../../store/ui-store";
import { ConnectedBrowsers } from "./ConnectedBrowsers";

const mine = { id: "b1", name: "Chrome · Linux" };
const phone = { id: "b/2", name: "Safari · iPhone" };
let list: { current?: string; browsers?: { id: string; name: string }[] };
let answer: (call: Call) => unknown;
const { render, button, click, calls, writes } = componentFixture((call) => answer(call));
const rows = () => Array.from(document.querySelectorAll("li"), (li) => li.textContent);

beforeEach(() => {
  list = { current: mine.id, browsers: [mine, phone] };
  answer = ({ method }) => (method === "GET" ? list : new Response(null, { status: 204 }));
  useAppStore.setState({ authState: "authenticated" });
  useUI.getState().openSettings("browsers");
});

it("tells this browser from the others, and ends the connection of another", async () => {
  await render(<ConnectedBrowsers />);
  expect(rows()).toEqual(["Chrome · Linux이 브라우저", "Safari · iPhone연결 해제"]);
  list = { ...list, browsers: [mine] };
  await click("Safari · iPhone 연결 해제");
  expect(writes()).toMatchObject([{ method: "DELETE", url: "/auth/browsers/b%2F2" }]);
  expect(calls.filter((c) => c.method === "GET")).toHaveLength(2);
  expect(rows()).toEqual(["Chrome · Linux이 브라우저"]);
  expect(useAppStore.getState().authState).toBe("authenticated");
});

it("ends with this browser at the gate, and stays on this screen behind it", async () => {
  await render(<ConnectedBrowsers />);
  await click("이 브라우저 로그아웃");
  expect(writes()).toMatchObject([{ method: "POST", url: "/auth/logout" }]);
  expect(useAppStore.getState().authState).toBe("unauthenticated");
  expect(useUI.getState()).toMatchObject({ mainView: "settings", settingsPart: "browsers" });
});

it("says why a browser stays connected", async () => {
  answer = ({ method }) => (method === "GET" ? list : new Response("이미 해제된 브라우저입니다.", { status: 404 }));
  await render(<ConnectedBrowsers />);
  await click("Safari · iPhone 연결 해제");
  expect(useToasts.getState().items.at(-1)).toMatchObject({ kind: "error", title: "연결 해제 실패", detail: "이미 해제된 브라우저입니다." });
  await click("이 브라우저 로그아웃");
  expect(useAppStore.getState().authState).toBe("authenticated");
  expect(button("이 브라우저 로그아웃").disabled).toBe(false);
});

it("offers no logout to a browser that came without a code, and says that it is not listed", async () => {
  list = { current: "", browsers: [] };
  await render(<ConnectedBrowsers />);
  expect(document.body.textContent).toContain("코드로 연결한 브라우저가 없습니다.");
  expect(document.body.textContent).toContain("이 브라우저는 코드 없이 접속해 목록에 없습니다.");
  expect(document.body.textContent).not.toContain("로그아웃");
});

it("tells a list that could not be read from an empty one, and asks again", async () => {
  answer = () => new Response("", { status: 503 });
  await render(<ConnectedBrowsers />);
  expect(document.querySelector("[role=alert]")?.textContent).toContain("연결된 브라우저를 읽지 못했습니다.");
  expect(document.body.textContent).not.toContain("없습니다.");
  answer = () => list;
  await click("다시 시도");
  expect(rows()).toHaveLength(2);
});
