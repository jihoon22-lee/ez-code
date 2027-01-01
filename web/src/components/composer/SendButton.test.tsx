// @vitest-environment happy-dom
import { act, useState } from "react";
import { beforeEach, expect, it, vi } from "vitest";
import { choose, componentFixture, key, openMenu } from "../../../tests/component-fixture";
import { SendButton, type RunningSendMode } from "./SendButton";

const { get, render, click } = componentFixture();
const sent = vi.fn();
const chosen = vi.fn();
beforeEach(() => { sent.mockClear(); chosen.mockClear(); });

function Row(props: Partial<Parameters<typeof SendButton>[0]>) {
  const [mode, setMode] = useState<RunningSendMode>(props.mode ?? "queue");
  return <SendButton busy={false} disabled={false} onSend={sent} {...props} mode={mode} onMode={(next) => { chosen(next); setMode(next); }} />;
}
const main = () => get('button[aria-label^="메시지 보내기"]');
const arrow = () => document.querySelector<HTMLElement>('button[aria-label^="보내는 방식"]');
const wait = (ms: number) => act(async () => { await vi.advanceTimersByTimeAsync(ms); });

it("says at rest that it sends, and during the work when the message arrives", async () => {
  await render(<Row />);
  expect(main().textContent).toBe("보내기");
  expect(arrow()).toBeNull();
  await render(<Row busy />);
  expect(main().textContent).toBe("대기");
  expect(main().getAttribute("aria-label")).toBe("메시지 보내기, 대기");
  const entries = await openMenu(arrow()!);
  expect(entries.map((el) => el.textContent)).toEqual(["대기지금 하는 일이 끝나면 전달합니다.", "지금 전달지금 하는 일에 바로 전달합니다."]);
  expect(entries.map((el) => el.getAttribute("aria-current"))).toEqual(["true", null]);
});

it("changes with the keyboard alone how a message is sent, and the focus comes back", async () => {
  await render(<Row busy />);
  arrow()!.focus();
  // Each key reaches what has the focus once the one before has done its work.
  for (const name of ["ArrowDown", "ArrowDown", "Enter"]) {
    await key(document.activeElement!, name);
    await act(async () => { await new Promise((done) => setTimeout(done, 30)); });
  }
  expect(chosen).toHaveBeenCalledExactlyOnceWith("steer");
  expect(main().textContent).toBe("지금 전달");
  expect(document.activeElement).toBe(arrow());
  expect(sent).not.toHaveBeenCalled();
});

it("keeps the arrow for a moment after a run: a press that was meant for it does not send", async () => {
  vi.useFakeTimers();
  await render(<Row busy mode="steer" />);
  const before = arrow()!;
  await render(<Row mode="steer" />);
  expect(arrow()).toBe(before);
  // The message still goes out, and the one who presses this meant that.
  await click(main());
  expect(sent).toHaveBeenCalledOnce();
  await wait(700);
  expect(arrow()).toBe(before);
  await wait(200);
  expect(arrow()).toBeNull();
  expect(main().textContent).toBe("보내기");
});

it("leaves its menu open when the run ends below it", async () => {
  vi.useFakeTimers();
  await render(<Row busy />);
  await openMenu(arrow()!);
  await render(<Row />);
  await wait(5_000);
  const steer = Array.from(document.querySelectorAll<HTMLElement>("[role=menuitem]")).find((el) => el.textContent?.startsWith("지금 전달"))!;
  await act(async () => { steer.click(); });
  expect(chosen).toHaveBeenCalledExactlyOnceWith("steer");
  await wait(1_000);
  expect(arrow()).toBeNull();
  expect(sent).not.toHaveBeenCalled();
});

it("says why the agent hears nothing while it works", async () => {
  await render(<Row busy noSteering="이 CLI는 실행 중에 지시를 더 받지 않습니다." />);
  await choose(arrow()!, "지금 전달이 CLI는 실행 중에 지시를 더 받지 않습니다.");
  expect(chosen).not.toHaveBeenCalled();
});
