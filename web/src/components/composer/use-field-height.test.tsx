// @vitest-environment happy-dom
import { act, useRef } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, expect, it, vi, type Mock } from "vitest";
import { useFieldHeight } from "./use-field-height";

/** Ten pixels for each line of ten letters, of the text or of what stands there instead. */
const lines = (field: HTMLTextAreaElement) => Math.ceil(((field.value || field.placeholder).length * 10) / width) * 10;

let width: number;
let sized: (() => void) | undefined;
let asked: Mock;
let root: Root;
let host: HTMLElement;

function Field({ text, placeholder }: { text: string; placeholder: string }) {
  const ref = useRef<HTMLTextAreaElement>(null);
  useFieldHeight(ref, text, placeholder);
  return <textarea ref={ref} value={text} placeholder={placeholder} readOnly />;
}

const height = () => host.querySelector("textarea")!.style.height;
const frame = () => new Promise((done) => requestAnimationFrame(done));
const show = (text: string, placeholder: string) => act(async () => {
  root.render(<Field text={text} placeholder={placeholder} />);
  await frame();
});

beforeEach(() => {
  width = 100;
  vi.stubGlobal("IS_REACT_ACT_ENVIRONMENT", true);
  vi.stubGlobal("ResizeObserver", class {
    constructor(tell: () => void) { sized = tell; }
    observe() {}
    disconnect() { sized = undefined; }
  });
  asked = vi.spyOn(HTMLTextAreaElement.prototype, "scrollHeight", "get").mockImplementation(function (this: HTMLTextAreaElement) { return lines(this); });
  vi.spyOn(HTMLTextAreaElement.prototype, "offsetWidth", "get").mockImplementation(() => width);
  host = document.body.appendChild(document.createElement("div"));
  root = createRoot(host);
});

afterEach(async () => {
  await act(async () => root.unmount());
  host.remove();
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
});

it("is as tall as the text, or as what stands there instead of it", async () => {
  await show("", "짧은 안내");
  expect(height()).toBe("10px");
  await show("", "실행이 시작되면 안내가 길어져 두 줄이 됩니다");
  expect(height()).toBe("30px");
  await show("한 줄", "실행이 시작되면 안내가 길어져 두 줄이 됩니다");
  expect(height()).toBe("10px");
  await show("가".repeat(1000), "짧은 안내");
  expect(height()).toBe("220px");
});

it("follows the width of the pane, and nothing else of its size", async () => {
  await show("가".repeat(20), "");
  expect(height()).toBe("20px");
  width = 50;
  await act(async () => { sized!(); await frame(); });
  expect(height()).toBe("40px");
  // Its own new height is told as well.
  asked.mockClear();
  await act(async () => { sized!(); await frame(); });
  expect(asked).not.toHaveBeenCalled();
});
