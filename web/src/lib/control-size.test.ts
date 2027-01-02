import { describe, expect, it } from "vitest";

// What can be pressed or filled in has one of three heights on every screen
// (docs/roadmap/v0.15.0-design.md), and 44px where a whole row takes a touch.
// A fourth height makes a line of controls look uneven.

const FILES = Object.entries(import.meta.glob<string>("../**/*.{ts,tsx}", { query: "?raw", import: "default", eager: true })).filter(
  ([path]) => !/\.test\.tsx?$/.test(path),
);

const SHARED = ["Button", "IconButton", "Input", "Select"];
const HEIGHTS = ["24px", "32px", "36px", "[44px]", "full", "auto"];
/** Parts of a control rather than one: a box to tick, a switch, the × in a tab. */
const PARTS = ["[14px]", "[18px]"];

/** Where the tag ends that begins before `at`: behind what stands in quotes, braces and comments. */
function endOfTag(source: string, at: number): number {
  let depth = 0;
  let quote = "";
  for (let i = at; i < source.length; i++) {
    const ch = source[i]!;
    if (quote) {
      if (ch === quote) quote = "";
    } else if (depth === 0 && source.startsWith("//", i)) i = source.indexOf("\n", i);
    else if (depth === 0 && (ch === '"' || ch === "'")) quote = ch;
    else if (ch === "{") depth++;
    else if (ch === "}") depth--;
    else if (ch === ">" && depth === 0) return i;
  }
  return source.length;
}

interface Control {
  where: string;
  tag: string;
  /** A box to tick and the like, which the browser draws. */
  drawn: boolean;
  /** All its classes, whatever they depend on. */
  classes: string[];
}

const CONTROL = /^(?:button|input|select|a|DialogPrimitive\.Close|Button|IconButton|Input|Select|SwitchButton)$/;

/** The names in a piece of source that could be classes. */
const words = (source: string) => source.split(/[\s"'`{}(),]+/);

/** The call of cn that the text at `at` stands in, if it does. */
function joined(source: string, at: number): string | undefined {
  for (let start = source.lastIndexOf("cn(", at); start >= 0 && at - start < 2000; start = source.lastIndexOf("cn(", start - 1)) {
    let depth = 0;
    for (let i = start + 2; i < source.length; i++) {
      if (source[i] === "(") depth++;
      else if (source[i] === ")" && --depth === 0) {
        if (i > at) return source.slice(start + 3, i);
        break;
      }
    }
  }
}

function controls(): Control[] {
  const found: Control[] = [];
  const line = (source: string, at: number) => source.slice(0, at).split("\n").length;
  for (const [path, source] of FILES) {
    const file = path.replace("../", "");
    const inTag: [number, number][] = [];
    for (const tag of source.matchAll(/<([A-Za-z][\w.]*)(?=[\s>/])/g)) {
      const at = tag.index + tag[0].length;
      const end = endOfTag(source, at);
      const attributes = source.slice(at, end);
      const from = attributes.search(/(?<![\w-])className=/);
      if (from < 0) continue;
      inTag.push([at, end]);
      if (CONTROL.test(tag[1]!)) found.push({ where: `${file}:${line(source, tag.index)}`, tag: tag[1]!, drawn: /type="(?:checkbox|radio|range|file|hidden)"/.test(attributes), classes: words(attributes.slice(from)) });
    }
    // Classes that several controls share stand in a constant or come from a function.
    for (const text of source.matchAll(/(["'`])(?:(?!\1)[^\n])*\bcursor-pointer\b(?:(?!\1)[^\n])*\1/g)) {
      if (inTag.some(([start, end]) => start < text.index && text.index < end)) continue;
      found.push({ where: `${file}:${line(source, text.index)}`, tag: "constant", drawn: false, classes: words(joined(source, text.index) ?? text[0]) });
    }
  }
  return found;
}

/** The value of a height class, without what it depends on ("max-md:"); undefined for any other class. */
const heightOf = (name: string) => /(?:^|:)(?:h|size)-(\S+)$/.exec(name)?.[1];

describe("the height of a control", () => {
  const all = controls();

  it("is read from all of them (the scan is not empty)", () => {
    expect(all.length).toBeGreaterThan(300);
    expect(all.flatMap((c) => c.classes.map(heightOf)).filter(Boolean).length).toBeGreaterThan(100);
  });

  it("is one of the three, or the 44px a touch takes", () => {
    const own = all.flatMap(({ where, tag, classes }) =>
      classes.filter((name) => ![undefined, ...HEIGHTS, ...PARTS].includes(heightOf(name))).map((name) => `${where} <${tag}> ${name}`),
    );
    expect(own).toEqual([]);
  });

  it("has a name the theme knows", () => {
    // Any other number would be a class without a rule: nothing happens, and nobody is told. It goes in brackets.
    const unknown = FILES.flatMap(([path, source]) => Array.from(source.matchAll(/(?<=[\s"'`:])-?(?:[a-z]+-)+(\d+)px(?=[\s"'`])/g))
      .filter((m) => !["24", "32", "36"].includes(m[1]!))
      .map((m) => `${path.replace("../", "")} ${m[0]}`));
    expect(unknown).toEqual([]);
  });

  it("does not come from the padding around its text", () => {
    // Then it follows the font. A row that takes the whole width, a card (several lines, from the left)
    // and an entry of a menu (Radix and cmdk mark it, "data-[…]:") may grow with what they say.
    const grows = (name: string) => /(?:^|:)(?:min-h-|w-full$|flex-1$|text-left$)|^data-\[/.test(name);
    const grown = all
      .filter(({ tag, drawn, classes }) => !["other", ...SHARED].includes(tag) && !drawn && !classes.some((name) => heightOf(name) !== undefined || grows(name)))
      .flatMap(({ where, tag, classes }) => {
        const by = classes.find((name) => /^(?:p|py)-[1-9[]/.test(name));
        // BARE_SELECT and its like say it themselves.
        const unsaid = (tag === "input" || tag === "select") && !classes.some((name) => /^[A-Z_]{4,}$/.test(name));
        return by || unsaid ? [`${where} <${tag}> ${by ?? "no height"}`] : [];
      });
    expect(grown).toEqual([]);
  });

  it("leaves room for a finger", () => {
    // The shared controls take a touch in 44px by themselves. One drawn by hand says so ("touch-hit" in
    // theme.css), is that large on a touch screen, or is not there. A field cannot: it has no ::after.
    const finger = /^touch-hit$|(?:^|:)(?:min-)?(?:h|size)-\[44px\]$|(?:touch|pointer-coarse|max-md):hidden$/;
    const field = (tag: string, classes: string[]) => tag === "input" || tag === "select" || classes.includes("field-sizing-content");
    const small = all
      .filter(({ tag, drawn, classes }) => !["SwitchButton", ...SHARED].includes(tag) && !drawn && !field(tag, classes) && classes.some((name) => /^(?:min-)?(?:h|size)-(?:24|32|36)px$/.test(name)) && !classes.some((name) => finger.test(name)))
      .map(({ where, classes }) => `${where.replace(/:\d+$/, "")} ${classes.filter((name) => /(?:^|:)(?:min-)?(?:h|size)-/.test(name)).join(" ")}`);
    expect(small).toEqual([
      // A part of a tab, in a strip that is no higher.
      "components/PaneTabs.tsx h-32px",
      // For a finger the same button is as high as its row (h-full of 44px).
      "components/SidebarHead.tsx h-full h-24px",
      "components/ToolTabs.tsx h-24px touch:h-36px",
      // Drawn for a mouse only: a finger has one button for the menu of a file, and one for that of a turn.
      "components/tools/GitPanel.tsx h-24px",
      "components/turn/TurnHead.tsx h-24px",
    ]);
  });

  it("is not given twice to a shared control, nor its size of text", () => {
    // cn only joins: of two classes for the same thing the later one in the stylesheet wins, not the later one in the list.
    // What it does for a finger it knows too: then a card that says it again keeps the old size when the shared one changes.
    const own = /^(?:(?:touch:|max-md:|pointer-coarse:)?(?:h|size)-\S+|text-\d+|touch-hit)$/;
    const constants = new Map(FILES.flatMap(([, source]) => Array.from(source.matchAll(/\bconst ([A-Z][A-Z_]{3,}) = (["'`])(.*?)\2/g), (m) => [m[1]!, words(m[3]!)] as const)));
    const twice = all
      .filter(({ tag }) => SHARED.includes(tag))
      .flatMap(({ where, tag, classes }) => classes.flatMap((name) => constants.get(name) ?? [name]).filter((name) => own.test(name)).map((name) => `${where} <${tag}> ${name}`));
    expect(twice).toEqual([]);
  });
});
