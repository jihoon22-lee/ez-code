import { expect, it } from "vitest";
import { readRepoItem, repoItemAddress } from "./link-target";

it("reads an address with its kind, and the short form without one", () => {
  expect(readRepoItem(" https://github.com/acme/shop.web/pull/12/files?w=1#diff ")).toEqual({ kind: "pr", target: "acme/shop.web#12" });
  expect(readRepoItem("github.com/acme/shop/issues/7#issuecomment-1")).toEqual({ kind: "issue", target: "acme/shop#7" });
  expect(readRepoItem("acme/shop#7")).toEqual({ target: "acme/shop#7" });
  for (const text of ["", "#7", "acme/shop", "acme/shop#0", "https://github.com/acme/shop", "https://evil.example/github.com/a/b/pull/1", "javascript:alert(1)//a/b#1"]) {
    expect(readRepoItem(text), text).toBeUndefined();
  }
});

it("leads back to the address", () => {
  expect(repoItemAddress("pr", "acme/shop#12")).toBe("https://github.com/acme/shop/pull/12");
  expect(repoItemAddress("issue", "acme/shop#12")).toBe("https://github.com/acme/shop/issues/12");
  expect(repoItemAddress("issue", "https://tracker.example/12")).toBeUndefined();
});

it("keeps identical item numbers on different registered servers separate", () => {
  const hosts = ["github.com", "git.corp.example"];
  const target = "git.corp.example/Team/Shop#7";
  expect(readRepoItem("https://GIT.corp.example/Team/Shop/issues/7?x=1", hosts)).toEqual({ kind: "issue", target });
  expect(readRepoItem(target, hosts)).toEqual({ target });
  expect(repoItemAddress("pr", target, hosts)).toBe("https://git.corp.example/Team/Shop/pull/7");
  expect(repoItemAddress("pr", target)).toBeUndefined();
  expect(readRepoItem(target, [])).toBeUndefined();
  for (const text of ["https://example.org/a/b/issues/1", "https://u@git.corp.example/a/b/issues/1", "git.corp.example/../b#7", "git.corp.example/a/..#7", "git.corp.example:443/a/b#7"]) {
    expect(readRepoItem(text, hosts), text).toBeUndefined();
  }
});
