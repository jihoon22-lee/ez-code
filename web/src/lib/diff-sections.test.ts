import { expect, it } from "vitest";
import { diffSections } from "./diff-sections";

it("gives the hunks of each file without the lines that only name it", () => {
  const diff = [
    "diff --git a/src/a.go b/src/a.go",
    "index 1111111..2222222 100644",
    "--- a/src/a.go",
    "+++ b/src/a.go",
    "@@ -1,2 +1,2 @@",
    " package a",
    "-var x = 1",
    "+var x = 2",
    "--- /dev/null",
    "+++ b/new.txt",
    "@@ -0,0 +1 @@",
    "+hello",
    "--- gone.txt\t2026-01-01",
    "+++ /dev/null",
    "@@ -1 +0,0 @@",
    "-bye",
    "",
  ].join("\n");
  expect(diffSections(diff)).toEqual([
    { name: "src/a.go", lines: ["@@ -1,2 +1,2 @@", " package a", "-var x = 1", "+var x = 2"] },
    { name: "new.txt", lines: ["@@ -0,0 +1 @@", "+hello"] },
    { name: "gone.txt", lines: ["@@ -1 +0,0 @@", "-bye"] },
  ]);
});

it("keeps a folder whose name is that of Git's prefix", () => {
  const names = (before: string, after: string) => diffSections(`--- ${before}\n+++ ${after}\n@@ -1 +1 @@\n-x\n+y\n`).map((section) => section.name);
  expect(names("b/x.go", "b/x.go")).toEqual(["b/x.go"]);
  expect(names("a/b/x.go", "b/b/x.go")).toEqual(["b/x.go"]);
  expect(names("old.go", "b/x.go")).toEqual(["b/x.go"]);
});

it("does not take a changed line for a head", () => {
  const [only, ...more] = diffSections("--- x.sql\r\n+++ x.sql\r\n@@ -1,3 +1,2 @@\r\n--- old\r\n+++ new\r\n-----\r\n a\r\n");
  expect(more).toEqual([]);
  expect(only).toEqual({ name: "x.sql", lines: ["@@ -1,3 +1,2 @@", "--- old", "+++ new", "-----", " a"] });
});

it("shows a diff without heads, and one that is cut, as it is", () => {
  expect(diffSections("@@ -1,9 +1,9 @@\n a\n-b\n…")).toEqual([{ name: "", lines: ["@@ -1,9 +1,9 @@", " a", "-b", "…"] }]);
  expect(diffSections("-a\n+b")).toEqual([{ name: "", lines: ["-a", "+b"] }]);
});
