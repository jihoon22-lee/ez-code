// @vitest-environment happy-dom
import { act, useEffect, useState } from "react";
import { flushSync } from "react-dom";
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
  const [second, setSecond] = useState("");
  const [row, setRow] = useState(true);
  useEffect(() => { if (closed && moves) get("#next").focus(); }, [closed, moves]);
  const leadTo = (kind: string) => {
    if (kind === "instead") setOpen(false);
    // One that is loaded first is drawn a moment after this one has gone.
    if (kind === "after") flushSync(() => setOpen(false));
    setSecond(kind);
  };
  return (
    <>
      <div role="main" />
      <div role="complementary">
        {!gone && <button type="button" onClick={() => setOpen(true)}>열기</button>}
        <button type="button" onClick={() => setGone(true)}>없애기</button>
        <ActionMenu trigger={<button type="button">메뉴</button>} items={[{ label: "창 열기", onSelect: () => setOpen(true) }]} />
        <input id="next" />
      </div>
      <Modal open={open} onOpenChange={(next) => { setOpen(next); setClosed(!next); }} title="창">
        {field ? <Input autoFocus aria-label="이름" /> : <p>글</p>}
        {row && <button type="button" onClick={() => leadTo("above")}>지우기</button>}
        <button type="button" onClick={() => leadTo("instead")}>instead</button>
        <button type="button" onClick={() => leadTo("after")}>after</button>
      </Modal>
      <Modal open={second !== ""} onOpenChange={() => { setSecond(""); setRow(false); }} title="둘째 창">글</Modal>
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

it("leaves it where the user is taken", async () => {
  await render(<Screen moves />);
  await open(button("열기"));
  await escape();
  await settled();
  expect(document.activeElement).toBe(get("#next"));
});

it("gives it to the part of the screen whose button is gone, until the user goes on", async () => {
  await render(<Screen />);
  await open(button("열기"));
  await click(button("없애기"));
  await escape();
  await settled();
  const part = get("[role=complementary]");
  expect(document.activeElement).toBe(part);
  expect(part.style.outlineStyle).toBe("none");
  await act(async () => part.blur());
  expect([part.hasAttribute("tabindex"), part.style.outlineStyle]).toEqual([false, ""]);
});

it("gives it to nothing where nothing had it, as after a press in Safari", async () => {
  await render(<Screen />);
  await click(button("열기"));
  await settled();
  await escape();
  await settled();
  expect(document.activeElement).toBe(document.body);
});

it("gives it to the screen when that part has closed as well", async () => {
  await render(<Screen />);
  await open(button("열기"));
  get("[role=complementary]").setAttribute("inert", "");
  await escape();
  await settled();
  expect(document.activeElement).toBe(get("[role=main]"));
});

it.each(["instead", "after"])("gives it back to what opened the first of two dialogs (the second comes %s)", async (kind) => {
  await render(<Screen />);
  await open(button("열기"));
  await open(button(kind));
  expect(document.querySelectorAll("[role=dialog]")).toHaveLength(1);
  await escape();
  await settled();
  expect(document.activeElement).toBe(button("열기"));
});

it("keeps it in the dialog below, also when the row is gone that opened the one above", async () => {
  await render(<Screen />);
  await open(button("열기"));
  const below = get("[role=dialog]");
  button("지우기").focus();
  await click(button("지우기"));
  await settled();
  expect(document.querySelectorAll("[role=dialog]")).toHaveLength(2);
  await escape();
  await settled();
  expect(document.activeElement).toBe(below);
});
