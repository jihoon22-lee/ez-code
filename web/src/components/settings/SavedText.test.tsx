// @vitest-environment happy-dom
import { act } from "react";
import { beforeEach, expect, it, vi } from "vitest";
import { componentFixture, input, key } from "../../../tests/component-fixture";
import { SavedText } from "./SavedText";

const { render, get } = componentFixture();
const save = vi.fn(async (_text: string) => true);
const field = () => get<HTMLInputElement>("input");
const leave = () => act(async () => { field().focus(); field().blur(); });
const show = (value = "처음", busy = false) => render(<SavedText aria-label="연락처" value={value} save={save} busy={busy} />);
beforeEach(() => { save.mockReset().mockResolvedValue(true); });

it("keeps a text when its field is left or Enter is pressed, once, and only if it changed", async () => {
  await show();
  await leave();
  expect(save).not.toHaveBeenCalled();
  await input(field(), "  바꾼 글 ");
  expect(save).not.toHaveBeenCalled();
  await leave();
  expect(save.mock.calls).toEqual([["바꾼 글"]]);

  await show("바꾼 글");
  expect(field().value).toBe("바꾼 글");
  await input(field(), "다시 바꾼 글");
  // Enter while a syllable is being composed ends the syllable.
  await key(field(), "Enter", { isComposing: true });
  expect(save).toHaveBeenCalledTimes(1);
  await key(field(), "Enter");
  expect(save).toHaveBeenLastCalledWith("다시 바꾼 글");
  await show("다시 바꾼 글");
  await leave();
  expect(save).toHaveBeenCalledTimes(2);

  await input(field(), "다시 바꾼 글 ");
  await leave();
  expect(save).toHaveBeenCalledTimes(2);
  expect(field().value).toBe("다시 바꾼 글");
});

it("leaves what was refused in the field, and takes the kept text back with Escape", async () => {
  save.mockResolvedValue(false);
  await show();
  await input(field(), "안 되는 글");
  await leave();
  expect(field().value).toBe("안 되는 글");
  await key(field(), "Escape");
  expect(field().value).toBe("처음");
  await leave();
  expect(save).toHaveBeenCalledTimes(1);
});

it("holds the focus and takes no more letters while something is being saved", async () => {
  await show("처음", true);
  expect(field().readOnly).toBe(true);
  expect(field().disabled).toBe(false);
});
