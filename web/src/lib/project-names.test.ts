import { describe, expect, it } from "vitest";
import { sameNameHints } from "./project-names";

const p = (id: string, name: string, directory: string) => ({ id, name, directory });

describe("sameNameHints", () => {
  it("gives nothing to Projects whose names are unique", () => {
    expect(sameNameHints([p("1", "api", "/home/u/work/api"), p("2", "web", "/home/u/work/web")]).size).toBe(0);
  });

  it("names the parent directory of each Project that shares its name", () => {
    const hints = sameNameHints([
      p("1", "api", "/home/u/work/api"),
      p("2", "api", "/home/u/forks/api"),
      p("3", "web", "/home/u/work/web"),
    ]);
    expect(hints).toEqual(new Map([["1", "…/work"], ["2", "…/forks"]]));
  });

  it("goes up until the parents differ, and no further", () => {
    const hints = sameNameHints([
      p("1", "api", "/srv/a/clone/api"),
      p("2", "api", "/srv/b/clone/api"),
      p("3", "api", "/srv/b/other/api"),
    ]);
    expect(hints.get("1")).toBe("…/a/clone");
    expect(hints.get("2")).toBe("…/b/clone");
    expect(hints.get("3")).toBe("…/other");
  });

  it("shows the whole parent when nothing shorter tells them apart", () => {
    const hints = sameNameHints([p("1", "api", "/x/api"), p("2", "api", "/y/x/api")]);
    expect(hints.get("1")).toBe("/x");
    expect(hints.get("2")).toBe("/y/x");
  });

  it("ignores a trailing slash", () => {
    expect(sameNameHints([p("1", "api", "/s/a/api/"), p("2", "api", "/s/b/api")]).get("1")).toBe("…/a");
  });

  it("tells apart Projects renamed to the same name in one folder by their own folder", () => {
    const hints = sameNameHints([p("1", "앱", "/srv/work/first"), p("2", "앱", "/srv/work/second")]);
    expect(hints).toEqual(new Map([["1", "…/first"], ["2", "…/second"]]));
  });

  it("keeps the folder named like the Project when that folder is what differs", () => {
    const hints = sameNameHints([p("1", "api", "/srv/work/api"), p("2", "api", "/srv/work/backend")]);
    expect(hints).toEqual(new Map([["1", "…/api"], ["2", "…/backend"]]));
  });
});
