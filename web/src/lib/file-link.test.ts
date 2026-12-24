// @vitest-environment happy-dom
import { describe, expect, it } from "vitest";
import { fileLink } from "./file-link";
import { renderMarkdownHtml } from "./markdown";

const folder = "/home/u/app";

describe("fileLink", () => {
  it.each([
    ["file:///home/u/app/src/a.ts", { path: "src/a.ts", inside: true }],
    ["file://localhost/home/u/app/src/a.ts#L12-L20", { path: "src/a.ts", line: 12, inside: true }],
    ["/home/u/app/src/a.ts:7", { path: "src/a.ts", line: 7, inside: true }],
    ["/home/u/app/src/a.ts:7:3", { path: "src/a.ts", line: 7, inside: true }],
    ["file:///home/u/app/%EB%AC%B8%EC%84%9C/a%20b.md", { path: "문서/a b.md", inside: true }],
    ["src/a.ts#L3", { path: "src/a.ts", line: 3, inside: true }],
    ["./README.md", { path: "README.md", inside: true }],
    ["/home/u/app2/a.ts", { path: "/home/u/app2/a.ts", inside: false }],
    ["/home/u/app", { path: "/home/u/app", inside: false }],
    ["file:///etc/hosts", { path: "/etc/hosts", inside: false }],
  ])("reads %s", (href, want) => expect(fileLink(href, folder)).toEqual({ line: undefined, ...want }));

  it.each(["javascript:alert(1)", "data:text/html,x", "event.type", "x", "#top", "//evil.example/a.ts", "file://evil.example/a.ts", "file:///home/u/app/../b.ts", "../b.ts", "vbscript:a.ts", "a%00b.ts"])("leaves %s alone", (href) =>
    expect(fileLink(href, folder)).toBeNull());
});

describe("links to files in an answer", () => {
  const render = (text: string, at = folder) => {
    const box = document.createElement("div");
    box.innerHTML = renderMarkdownHtml(text, { folder: at });
    return box;
  };

  it("opens a file of the workspace here", () => {
    const box = render("Read [`a.ts`](file:///home/u/app/src/a.ts#L4) and [b](src/b.go).");
    const buttons = [...box.querySelectorAll("button")];
    expect(buttons.map((b) => [b.textContent, b.dataset.filePath, b.dataset.fileLine])).toEqual([["a.ts", "src/a.ts", "4"], ["b", "src/b.go", undefined]]);
    expect(box.querySelector("a")).toBeNull();
    expect(box.textContent).toBe("Read a.ts and b.\n");
  });

  it("names a file elsewhere, which cannot be opened", () => {
    const box = render("See [hosts](/etc/hosts:3).");
    expect(box.querySelector("button, a")).toBeNull();
    expect(box.textContent).toBe("See hosts /etc/hosts:3.\n");
  });

  it("does not take one workspace's rendering for another's", () => {
    const text = "[a](/home/u/app/a.ts)";
    expect(render(text).querySelector("button")).not.toBeNull();
    expect(render(text, "/home/u/other").querySelector("button")).toBeNull();
  });

  it("keeps code that only looks like a link", () => {
    expect(render("Call handlers[i](event.type) here").textContent).toBe("Call handlers[i](event.type) here\n");
  });

  it("escapes what stands in a path", () => {
    const box = render('[x](</home/u/app/"><img src=x onerror=1>.ts>)');
    expect(box.querySelector("img")).toBeNull();
  });
});
