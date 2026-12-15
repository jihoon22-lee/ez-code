import { describe, expect, it } from "vitest";
import { EMPTY_BOOK, noteEdit, noteOfferDeclined, noteUploaded, parseBook, planRows, planSync, type SharedRow, type SyncBook } from "./shared-sync";

const row = (session: string, value: string, revision: number): SharedRow<string> => ({ session, value, revision });
const drafts = (entries: Record<string, string>) => new Map(Object.entries(entries));
const plan = (book: SyncBook, local: Record<string, string>, rows: SharedRow<string>[], withheld?: (k: string) => boolean) =>
  planSync(book, drafts(local), rows, "", withheld);
const adopted = (p: ReturnType<typeof plan>) => Object.fromEntries(p.adopt);

describe("taking over what changed on another device", () => {
  it("takes a draft this browser has never seen when it holds nothing for the session", () => {
    const p = plan(EMPTY_BOOK, {}, [row("pv~a", "다른 기기에서 쓴 글", 5)]);
    expect(adopted(p)).toEqual({ "pv~a": "다른 기기에서 쓴 글" });
    expect(p.book.seen).toEqual({ "pv~a": 5 });
    expect(p.upload).toEqual([]);
    expect(p.offer).toEqual([]);
  });

  it("takes a newer row, and a cleared one empties the draft here (it was sent elsewhere)", () => {
    const book: SyncBook = { seen: { "pv~a": 5, "pv~b": 5 }, dirty: {} };
    const p = plan(book, { "pv~a": "예전 글", "pv~b": "보낸 글" }, [row("pv~a", "고친 글", 6), row("pv~b", "", 7)]);
    expect(adopted(p)).toEqual({ "pv~a": "고친 글", "pv~b": "" });
    expect(p.book.seen).toEqual({ "pv~a": 6, "pv~b": 7 });
  });

  it("leaves alone a row it has already seen, so an answer read before a change cannot undo it", () => {
    // This browser sent the prompt: the Daemon confirmed the clear at revision 9.
    const book: SyncBook = { seen: { "pv~a": 9 }, dirty: {} };
    // An answer read before that lands afterwards, still holding the text.
    const p = plan(book, {}, [row("pv~a", "보낸 글", 8)]);
    expect(adopted(p)).toEqual({});
    expect(p.book.seen).toEqual({ "pv~a": 9 });
    expect(p.offer).toEqual([]);
  });

  it("does nothing for a row that already says what is held here", () => {
    const p = plan({ seen: { "pv~a": 1 }, dirty: {} }, { "pv~a": "같은 글" }, [row("pv~a", "같은 글", 2)]);
    expect(adopted(p)).toEqual({});
    expect(p.book.seen).toEqual({ "pv~a": 2 });
  });
});

describe("what was written here", () => {
  it("stays while its edit is on the way, and is sent: the latest word here wins over a change elsewhere", () => {
    const book = noteEdit({ seen: { "pv~a": 5 }, dirty: {} }, "pv~a");
    const p = plan(book, { "pv~a": "여기서 쓰는 중" }, [row("pv~a", "다른 기기의 글", 6)]);
    expect(adopted(p)).toEqual({});
    expect(p.upload).toEqual(["pv~a"]);
    expect(p.book).toEqual({ seen: { "pv~a": 5 }, dirty: { "pv~a": true } });
  });

  it("is sent as a clear too: a draft sent from here must leave the other devices", () => {
    const book = noteEdit({ seen: { "pv~a": 5 }, dirty: {} }, "pv~a");
    const p = plan(book, {}, [row("pv~a", "보낸 글", 5)]);
    expect(adopted(p)).toEqual({});
    expect(p.upload).toEqual(["pv~a"]);
  });

  it("is still sent when the Daemon lists nothing for it", () => {
    const p = plan(noteEdit(EMPTY_BOOK, "pv~a"), { "pv~a": "새 글" }, []);
    expect(p.upload).toEqual(["pv~a"]);
    expect(p.offer).toEqual([]);
    expect(p.book.dirty).toEqual({ "pv~a": true });
  });

  it("is never replaced or removed by a row met for the first time, and is not sent over it either", () => {
    // Typed here before the two were connected; the other device holds other text, or cleared its own.
    const p = plan(EMPTY_BOOK, { "pv~a": "여기 있던 글", "pv~b": "여기 있던 다른 글" }, [row("pv~a", "저쪽 글", 3), row("pv~b", "", 4)]);
    expect(adopted(p)).toEqual({});
    expect(p.upload).toEqual([]);
    expect(p.offer).toEqual([]);
    expect(p.book.seen).toEqual({ "pv~a": 3, "pv~b": 4 });
    // From then on the next change on either side decides.
    const later = plan(p.book, { "pv~a": "여기 있던 글" }, [row("pv~a", "저쪽에서 고친 글", 5)]);
    expect(adopted(later)).toEqual({ "pv~a": "저쪽에서 고친 글" });
  });

  it("is offered to the Daemon when it holds nothing for the session", () => {
    const p = plan(EMPTY_BOOK, { "pv~a": "여기만 있는 글" }, [row("pv~b", "다른 세션", 2)]);
    expect(p.offer).toEqual(["pv~a"]);
    expect(p.upload).toEqual([]);
    // Also after the Daemon lost it (a store put back from a backup): seen once, listed no more.
    expect(plan({ seen: { "pv~a": 7 }, dirty: {} }, { "pv~a": "여기만 있는 글" }, []).offer).toEqual(["pv~a"]);
  });
});

describe("a draft that must not leave this browser", () => {
  const withheld = (key: string) => key === "pv~held";

  it("is neither sent nor offered while it is the text of a prompt whose delivery is unsettled", () => {
    const book = noteEdit(EMPTY_BOOK, "pv~held");
    expect(plan(book, { "pv~held": "전달됐는지 모르는 요청" }, [], withheld).upload).toEqual([]);
    expect(plan(EMPTY_BOOK, { "pv~held": "전달됐는지 모르는 요청" }, [], withheld).offer).toEqual([]);
    // It stays the user's: a change elsewhere does not replace it meanwhile.
    const p = plan(book, { "pv~held": "전달됐는지 모르는 요청" }, [row("pv~held", "", 4)], withheld);
    expect(adopted(p)).toEqual({});
    expect(p.book.dirty).toEqual({ "pv~held": true });
  });
});

describe("the book", () => {
  it("clears a key once the Daemon confirmed what is still held here", () => {
    const book = noteUploaded(noteEdit({ seen: { "pv~a": 2 }, dirty: {} }, "pv~a"), "pv~a", 8, true);
    expect(book).toEqual({ seen: { "pv~a": 8 }, dirty: {} });
  });

  it("keeps a key the user's when they went on typing while the upload was out", () => {
    const book = noteUploaded(noteEdit(EMPTY_BOOK, "pv~a"), "pv~a", 8, false);
    expect(book).toEqual({ seen: { "pv~a": 8 }, dirty: { "pv~a": true } });
  });

  it("never moves a key's revision backwards", () => {
    expect(noteUploaded({ seen: { "pv~a": 9 }, dirty: { "pv~a": true } }, "pv~a", 4, true).seen).toEqual({ "pv~a": 9 });
    expect(noteOfferDeclined({ seen: { "pv~a": 9 }, dirty: {} }, "pv~a", 4).seen).toEqual({ "pv~a": 9 });
  });

  it("marks the row seen when an offer was declined, so the value here is not offered again and not replaced", () => {
    const book = noteOfferDeclined(EMPTY_BOOK, "pv~a", 6);
    const p = plan(book, { "pv~a": "여기 있던 글" }, [row("pv~a", "저쪽 글", 6)]);
    expect(adopted(p)).toEqual({});
    expect(p.offer).toEqual([]);
  });

  it("forgets keys the Daemon no longer lists, except the ones still on their way", () => {
    const book: SyncBook = { seen: { "pv~old": 3, "pv~a": 4 }, dirty: { "pv~mine": true } };
    expect(plan(book, { "pv~mine": "x" }, [row("pv~a", "", 4)]).book).toEqual({ seen: { "pv~a": 4 }, dirty: { "pv~mine": true } });
  });

  it("is read back from storage, and anything unreadable is an empty one", () => {
    expect(parseBook({ seen: { a: 3, b: "x", c: -1 }, dirty: { a: true, b: 1 } })).toEqual({ seen: { a: 3 }, dirty: { a: true } });
    expect(parseBook(null)).toEqual(EMPTY_BOOK);
    expect(parseBook("x")).toEqual(EMPTY_BOOK);
  });
});

describe("pins", () => {
  const pin = (session: string, value: boolean, revision: number): SharedRow<boolean> => ({ session, value, revision });
  const pins = (...keys: string[]) => new Map(keys.map((k) => [k, true]));

  it("follow the same rules: pinned elsewhere is pinned here, unpinned elsewhere is unpinned here", () => {
    const p = planSync({ seen: { "pv~b": 2 }, dirty: {} }, pins("pv~b"), [pin("pv~a", true, 3), pin("pv~b", false, 4)], false);
    expect(Object.fromEntries(p.adopt)).toEqual({ "pv~a": true, "pv~b": false });
  });

  it("a pin made here before the two were connected stays and is offered", () => {
    const p = planSync(EMPTY_BOOK, pins("pv~mine", "pv~both"), [pin("pv~both", false, 4)], false);
    expect(Object.fromEntries(p.adopt)).toEqual({});
    expect(p.offer).toEqual(["pv~mine"]);
  });
});

describe("planRows", () => {
  it("settles the named rows and leaves every other key's book alone", () => {
    const book = { seen: { a: 5, b: 7 }, dirty: { c: true as const } };
    const local = new Map([
      ["a", "old"],
      ["d", "only here"],
    ]);
    const plan = planRows(book, local, [{ session: "a", value: "", revision: 9 }], "");
    expect(plan.book).toEqual({ seen: { a: 9, b: 7 }, dirty: { c: true } });
    expect([...plan.adopt]).toEqual([["a", ""]]);
    // A value held here that the row does not name is not offered.
    expect(plan.offer).toEqual([]);
    expect(plan.upload).toEqual([]);
  });

  it("follows the rules of the whole list for a named row", () => {
    const book = { seen: { a: 9 }, dirty: { b: true as const } };
    const local = new Map([["b", "typed here"]]);
    const plan = planRows(
      book,
      local,
      [
        { session: "a", value: "older", revision: 8 },
        { session: "b", value: "from elsewhere", revision: 10 },
        { session: "c", value: "met", revision: 3 },
      ],
      "",
    );
    expect(plan.adopt).toEqual(new Map([["c", "met"]]));
    expect(plan.upload).toEqual(["b"]);
    expect(plan.book).toEqual({ seen: { a: 9, c: 3 }, dirty: { b: true } });
  });
});
