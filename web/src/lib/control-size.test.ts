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
  /** All its classes, whatever they depend on. */
  classes: string[];
}

function controls(): Control[] {
  const found: Control[] = [];
  const line = (source: string, at: number) => source.slice(0, at).split("\n").length;
  for (const [path, source] of FILES) {
    const file = path.replace("../", "");
    for (const tag of source.matchAll(/<(button|input|select|a|DialogPrimitive\.Close|Button|IconButton|Input|Select|SwitchButton)(?=[\s>/])/g)) {
      const at = tag.index + tag[0].length;
      const attributes = source.slice(at, endOfTag(source, at));
      const classes = attributes.slice(attributes.search(/(?<![\w-])className=/)).split(/[\s"'`{}(),]+/);
      if (/(?<![\w-])className=/.test(attributes)) found.push({ where: `${file}:${line(source, tag.index)}`, tag: tag[1]!, classes });
    }
    // Classes that several controls share stand in a constant.
    for (const text of source.matchAll(/(?:=|:)\s*\n?\s*["'`]([^"'`\n]*\bcursor-pointer\b[^"'`\n]*)["'`]/g)) {
      found.push({ where: `${file}:${line(source, text.index)}`, tag: "button", classes: text[1]!.split(/\s+/) });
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

  it("is not given twice to a shared control, nor its size of text", () => {
    // cn only joins: of two classes for the same thing the later one in the stylesheet wins, not the later one in the list.
    const twice = all
      .filter(({ tag }) => SHARED.includes(tag))
      .flatMap(({ where, tag, classes }) => classes.filter((name) => /^(?:(?:h|size)-\S+|text-\d+)$/.test(name)).map((name) => `${where} <${tag}> ${name}`));
    expect(twice).toEqual([]);
  });
});
