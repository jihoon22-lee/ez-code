// @vitest-environment happy-dom
import { act, useEffect, useState } from "react";
import { expect, it } from "vitest";
import { componentFixture } from "../../tests/component-fixture";
import { ActionMenu } from "./action-menu";
import { Modal } from "./dialog";
import { Input } from "./primitives";

const { get, button, render, click } = componentFixture(() => ({}));
/** Radix gives the focus back a moment after the dialog is gone. */
const settled = () => act(async () => { await new Promise((done) => setTimeout(done, 5)); });
const escape = () => act(async () => {
  document.activeElement!.dispatchEvent(new KeyboardEvent("keydown", { key: "Escape", bubbles: true }));
});

function Screen({ field, moves }: { field?: boolean; moves?: boolean }) {
  const [open, setOpen] = useState(false);
  const [gone, setGone] = useState(false);
  const [closed, setClosed] = useState(false);
  useEffect(() => { if (closed && moves) get("#next").focus(); }, [closed, moves]);
  return (
    <>
      {!gone && <button type="button" onClick={() => setOpen(true)}>열기</button>}
      <button type="button" onClick={() => setGone(true)}>없애기</button>
      <ActionMenu trigger={<button type="button">메뉴</button>} items={[{ label: "창 열기", onSelect: () => setOpen(true) }]} />
      <input id="next" />
      <Modal open={open} onOpenChange={(next) => { setOpen(next); setClosed(!next); }} title="창">
        {field ? <Input autoFocus aria-label="이름" /> : <p>글</p>}
      </Modal>
    </>
  );
}

const open = async (from: HTMLElement) => {
  from.focus();
  await click(from);
  await settled();
  expect(get("[role=dialog]").contains(document.activeElement)).toBe(true);
};

it.each([false, true])("gives the focus back to the button that opened it (a field takes it first: %s)", async (field) => {
  await render(<Screen field={field} />);
  await open(button("열기"));
  await escape();
  await settled();
  expect(document.querySelector("[role=dialog]")).toBeNull();
  expect(document.activeElement).toBe(button("열기"));
});

it("gives it back to the button of the menu it was opened from", async () => {
  await render(<Screen field />);
  await act(async () => {
    button("메뉴").dispatchEvent(new PointerEvent("pointerdown", { bubbles: true, cancelable: true, button: 0 }));
  });
  await open(get("[role=menuitem]"));
  await escape();
  await settled();
  expect(document.activeElement).toBe(button("메뉴"));
});

it("leaves it where the user is taken, and does not look for a button that is gone", async () => {
  await render(<Screen moves />);
  await open(button("열기"));
  await escape();
  await settled();
  expect(document.activeElement).toBe(get("#next"));

  await render(<Screen key="again" />);
  await open(button("열기"));
  await click(button("없애기"));
  await escape();
  await settled();
  expect(document.activeElement).toBe(document.body);
});
