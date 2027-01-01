// @vitest-environment happy-dom
import { afterEach, describe, expect, it, vi } from "vitest";
import { askedCards, createCardSights } from "./card-sights";
import type { AttentionItem, GeneratedSurfaceEntry } from "./types";

/** Tells of what the test says is in sight. */
class Watching {
  static now: Watching[] = [];
  watched = new Set<Element>();
  constructor(private told: (entries: { target: Element; isIntersecting: boolean }[]) => void, readonly init: { root: Element; rootMargin: string }) {
    Watching.now.push(this);
  }
  observe(el: Element) { this.watched.add(el); }
  unobserve(el: Element) { this.watched.delete(el); }
  disconnect() { this.watched.clear(); }
  tell(...seen: [Element, boolean][]) { this.told(seen.map(([target, isIntersecting]) => ({ target, isIntersecting }))); }
}
vi.stubGlobal("IntersectionObserver", Watching);

const card = () => document.createElement("div");

afterEach(() => { Watching.now = []; });

describe("the cards that are in sight", () => {
  it("are known once the browser has told, and not in sight when they are not drawn", () => {
    const sights = createCardSights();
    const [a, b] = [card(), card()];
    // The rows are drawn before the scroller they stand in is known.
    sights.place("a", a);
    const stop = sights.watch(card());
    const [watching] = Watching.now;
    const removeB = sights.place("b", b);
    expect([...watching.watched]).toEqual([a, b]);
    expect(watching.init.rootMargin).toBe("-48px 0px");

    expect(sights.inSight(["a"])).toBeUndefined();
    expect(sights.inSight(["x"])).toBe(false);
    expect(sights.inSight([])).toBe(false);
    watching.tell([a, false]);
    expect(sights.inSight(["a"])).toBe(false);
    expect(sights.inSight(["a", "b"])).toBeUndefined();
    watching.tell([b, true]);
    expect(sights.inSight(["a", "b"])).toBe(true);

    removeB();
    expect(sights.inSight(["a", "b"])).toBe(false);
    expect([...watching.watched]).toEqual([a]);
    // A word of one that is gone comes late.
    watching.tell([b, true]);
    expect(sights.inSight(["b"])).toBe(false);
    stop();
    expect(watching.watched.size).toBe(0);
  });

  it("are followed to another place", () => {
    const sights = createCardSights();
    sights.watch(card());
    const told = vi.fn();
    const quiet = sights.subscribe(told);
    const [below, inTurn] = [card(), card()];
    const leave = sights.place("a", below);
    Watching.now[0].tell([below, true]);
    // The new place is drawn before the old one is taken away.
    sights.place("a", inTurn);
    leave();
    expect(sights.inSight(["a"])).toBeUndefined();
    Watching.now[0].tell([inTurn, true]);
    expect(sights.inSight(["a"])).toBe(true);
    expect(told).toHaveBeenCalledTimes(5);
    quiet();
    Watching.now[0].tell([inTurn, false]);
    expect(told).toHaveBeenCalledTimes(5);
  });

  it("are brought into the middle, a large one by its beginning, and have the focus", () => {
    const sights = createCardSights();
    const box = (top: number, height: number) => ({ top, height }) as DOMRect;
    const scroller = document.body.appendChild(card());
    scroller.scrollTop = 1000;
    scroller.getBoundingClientRect = () => box(100, 600);
    const place = scroller.appendChild(card());
    place.innerHTML = '<div tabindex="-1"><button>이번만 허용</button></div>';
    sights.place("a", place);

    place.getBoundingClientRect = () => box(-400, 200);
    expect(sights.show("a", scroller)).toBe(true);
    expect(scroller.scrollTop).toBe(1000 - 400 - 100 - 200);
    expect(document.activeElement).toBe(place.firstElementChild);

    scroller.scrollTop = 1000;
    place.getBoundingClientRect = () => box(900, 900);
    sights.show("a", scroller);
    expect(scroller.scrollTop).toBe(1000 + 800 - 12);
    expect(sights.show("b", scroller)).toBe(false);
    scroller.remove();
  });
});

it("what waits for an answer: requests and drawn forms, the longest wait first", () => {
  const ask = (id: string, kind: AttentionItem["kind"], since: number, message?: string) => ({ id, kind, since, message }) as AttentionItem;
  const form = (id: string, state: GeneratedSurfaceEntry["state"], created: number, message: string) => ({ id, state, created, message }) as GeneratedSurfaceEntry;
  const cards = askedCards(
    [ask("p", "permission", 30, "m2"), ask("q", "form", 10, "gone"), ask("r", "question", 50)],
    [form("s", "pending", 20, "m1"), form("t", "ready", 5, "m1"), form("u", "pending", 1, "gone")],
    (id) => id.startsWith("m"),
  );
  expect(cards).toEqual([
    { id: "attention:q", kind: "question", message: undefined },
    { id: "surface:s", kind: "form", message: "m1" },
    { id: "attention:p", kind: "permission", message: "m2" },
    { id: "attention:r", kind: "question", message: undefined },
  ]);
});
