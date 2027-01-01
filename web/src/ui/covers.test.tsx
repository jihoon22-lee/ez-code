// @vitest-environment happy-dom
import { act, useState } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { openCovers, useCover, watchCovers } from "./covers";
import { Modal } from "./dialog";

const SOURCES = import.meta.glob<string>("../**/*.tsx", { query: "?raw", import: "default", eager: true });

let root: Root;
beforeEach(() => {
  vi.stubGlobal("IS_REACT_ACT_ENVIRONMENT", true);
  root = createRoot(document.body.appendChild(document.createElement("div")));
});
afterEach(async () => {
  await act(async () => root.unmount());
  expect(openCovers()).toHaveLength(0);
});

function Box({ name, closed }: { name: string; closed: (name: string) => void }) {
  const [open, setOpen] = useState(false);
  useCover(open, () => {
    closed(name);
    setOpen(false);
  });
  return <button onClick={() => setOpen(!open)}>{name}</button>;
}

const press = (name: string) => act(async () => [...document.querySelectorAll("button")].find((b) => b.textContent === name)!.click());

describe("what lies over the screen", () => {
  it("is listed in the order it was opened, from open to close", async () => {
    const closed = vi.fn();
    const changed = vi.fn();
    const stop = watchCovers(changed);
    await act(async () => root.render(["a", "b"].map((name) => <Box key={name} name={name} closed={closed} />)));
    expect(openCovers()).toHaveLength(0);
    await press("b");
    await press("a");
    expect(openCovers()).toHaveLength(2);
    expect(changed).toHaveBeenCalledTimes(2);
    await act(async () => openCovers()[0].close());
    expect(closed.mock.calls).toEqual([["b"]]);
    expect(openCovers()).toHaveLength(1);
    await press("a");
    expect(openCovers()).toHaveLength(0);
    expect(changed).toHaveBeenCalledTimes(4);
    stop();
    await press("a");
    expect(changed).toHaveBeenCalledTimes(4);
  });

  it("closes as it would now, not as when it was opened", async () => {
    const calls: number[] = [];
    function Counter({ n }: { n: number }) {
      useCover(true, () => calls.push(n));
      return null;
    }
    await act(async () => root.render(<Counter n={1} />));
    const [cover] = openCovers();
    await act(async () => root.render(<Counter n={2} />));
    expect(openCovers()).toEqual([cover]);
    cover.close();
    expect(calls).toEqual([2]);
  });

  it("a dialog counts, and closes as with its ✕", async () => {
    const onOpenChange = vi.fn();
    const dialog = (open: boolean) => (
      <Modal open={open} onOpenChange={onOpenChange} title="예약">
        글
      </Modal>
    );
    await act(async () => root.render(dialog(true)));
    expect(openCovers()).toHaveLength(1);
    openCovers()[0].close();
    expect(onOpenChange.mock.calls).toEqual([[false]]);
    // It may stay, to ask first. Then it still lies there.
    expect(openCovers()).toHaveLength(1);
    await act(async () => root.render(dialog(false)));
    expect(openCovers()).toHaveLength(0);
  });

  it("every dialog counts: none has a root of its own", () => {
    const own = Object.entries(SOURCES).filter(([name, text]) => !/\.test\.|\/dialog\.tsx$/.test(name) && /<Dialog(Primitive)?\.Root|AlertDialog/.test(text));
    expect(own.map(([name]) => name)).toEqual([]);
    // One that is drawn by hand says so itself.
    const drawn = Object.entries(SOURCES).filter(([name, text]) => !/\.test\./.test(name) && /[^[]role="dialog"/.test(text) && !/\buseCover\(/.test(text));
    expect(drawn.map(([name]) => name)).toEqual([]);
  });
});
