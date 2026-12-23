// @vitest-environment happy-dom
import { act } from "react";
import { expect, it } from "vitest";
import { componentFixture, pending } from "../../../../tests/component-fixture";
import { useRead, type Read } from "./use-read";

const { render } = componentFixture();
let now: Read<string>;
function Reader({ name, read }: { name: string; read: () => Promise<string> }) {
  now = useRead(name, 0, read);
  return null;
}

it("never shows the answer for another file, however late it comes", async () => {
  const a = pending<string>();
  const b = pending<string>();
  await render(<Reader name="a" read={() => a.promise} />);
  await render(<Reader name="b" read={() => b.promise} />);
  await act(async () => b.resolve("diff of b"));
  await act(async () => a.resolve("diff of a"));
  expect(now).toMatchObject({ data: "diff of b", loading: false });
  await render(<Reader name="c" read={() => new Promise(() => {})} />);
  expect(now).toMatchObject({ loading: true });
  expect(now.data).toBeUndefined();
});

it("keeps the last answer beside the error of a newer read", async () => {
  await render(<Reader name="a" read={async () => "diff of a"} />);
  await render(<Reader name="a" read={() => Promise.reject(new Error("gone"))} />);
  await act(async () => now.again());
  expect(now).toMatchObject({ data: "diff of a", error: new Error("gone"), loading: false });
});
