import { createElement, type ComponentType } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { describe, expect, it } from "vitest";
import { Badge, Button, IconButton, Input, Select, SwitchButton } from "../ui/primitives";

// cn() only joins. Of two classes for the same property the one later in the
// stylesheet wins, not the one later in the list, and Tailwind sorts them by
// name: "text-danger" loses against "text-dim", so a colour that is added for a
// state may never be seen. Each property is therefore said once: a state
// chooses between two classes, or a shared control has a word for it (the
// `tone` of a Badge). A class with a variant ("hover:", "aria-pressed:") is
// another one, and wins against the one without.

const SOURCES = import.meta.glob<string>("../**/*.{ts,tsx}", { query: "?raw", import: "default", eager: true });
const FILES = Object.entries(SOURCES).filter(([path]) => !/\.test\.tsx?$/.test(path));
const THEME = Object.values(import.meta.glob<string>("../theme.css", { query: "?raw", import: "default", eager: true }))[0]!;

const COLOURS = [...new Set([...THEME.matchAll(/--color-([a-z0-9-]+):/g)].map((m) => m[1]!)), "white", "black", "transparent", "current", "inherit"];
const COLOUR = `(?:${COLOURS.join("|")})(?:/\\S+)?`;

/** What a class says something about. A class with no entry here is not looked at. */
const PROPERTIES: [string | string[], RegExp][] = [
  ["text colour", new RegExp(`^text-${COLOUR}$`)],
  ["text size", /^text-(?:\d+|\[)/],
  ["text align", /^text-(?:left|center|right)$/],
  ["background", new RegExp(`^bg-${COLOUR}$`)],
  ["border colour", new RegExp(`^border-${COLOUR}$`)],
  ["border width", /^border(?:-\d+)?$/],
  ["border style", /^border-(?:solid|dashed|dotted|none)$/],
  ["ring colour", new RegExp(`^ring-${COLOUR}$`)],
  ["weight", /^font-(?:normal|medium|semibold|bold)$/],
  ["family", /^font-(?:mono|sans)$/],
  ["line height", /^leading-/],
  ["display", /^(?:hidden|block|inline|inline-block|flex|inline-flex|grid|inline-grid|contents)$/],
  ["position", /^(?:static|relative|absolute|fixed|sticky)$/],
  ["width", /^w-/],
  ["height", /^h-/],
  [["width", "height"], /^size-/],
  ["least width", /^min-w-/],
  ["most width", /^max-w-/],
  ["least height", /^min-h-/],
  ["most height", /^max-h-/],
  ["shrink", /^shrink(?:-0)?$/],
  ["grow", /^grow(?:-0)?$/],
  ["direction", /^flex-(?:row|col)/],
  ["wrap", /^flex-(?:wrap|nowrap)$/],
  ["items", /^items-/],
  ["justify", /^justify-(?!items|self)/],
  ["gap", /^gap-(?![xy]-)/],
  ["padding", /^p-/],
  ...["px", "py", "pt", "pr", "pb", "pl", "m", "mx", "my", "mt", "mr", "mb", "ml", "gap-x", "gap-y", "space-x", "space-y", "top", "right", "bottom", "left", "inset", "z"].map(
    (name): [string, RegExp] => [name, new RegExp(`^${name}-`)],
  ),
  ["radius", /^rounded(?:-(?:none|sm|md|lg|xl|2xl|full|\[.+))?$/],
  ["opacity", /^opacity-/],
  ["cursor", /^cursor-/],
  ["white space", /^whitespace-/],
  ["numbers", /^(?:tabular|proportional)-nums$/],
];

/** The properties a class sets, each with the variants it holds for. */
function saysOf(name: string): string[] {
  // The last colon outside of brackets ends the variants.
  let depth = 0;
  let end = 0;
  for (let i = 0; i < name.length; i++) {
    if ("[(".includes(name[i]!)) depth++;
    else if ("])".includes(name[i]!)) depth--;
    else if (name[i] === ":" && depth === 0) end = i + 1;
  }
  const variants = name.slice(0, end).split(":").sort().join(":");
  const own = name.slice(end).replace(/^-/, "");
  return PROPERTIES.filter(([, pattern]) => pattern.test(own)).flatMap(([says]) => (Array.isArray(says) ? says : [says]).map((one) => `${variants}${one}`));
}

const words = (text: string) => text.split(/\s+/).filter(Boolean);

/** Where the string that begins at `at` ends (behind its quote). A template's `${…}` may hold strings of its own. */
function endOfString(source: string, at: number): number {
  const quote = source[at]!;
  for (let i = at + 1; i < source.length; i++) {
    if (source[i] === "\\") i++;
    else if (source[i] === quote) return i + 1;
    else if (quote === "`" && source.startsWith("${", i)) i = endOfGroup(source, i + 1) - 1;
  }
  return source.length;
}

/** Where the bracket that opens at `at` is closed (behind it). */
function endOfGroup(source: string, at: number): number {
  for (let i = at + 1; i < source.length; i++) {
    const ch = source[i]!;
    if (source.startsWith("//", i)) i = source.indexOf("\n", i);
    else if (source.startsWith("/*", i)) i = source.indexOf("*/", i) + 1;
    else if ("\"'`".includes(ch)) i = endOfString(source, i) - 1;
    else if ("([{".includes(ch)) i = endOfGroup(source, i) - 1;
    else if (")]}".includes(ch)) return i + 1;
  }
  return source.length;
}

interface Said {
  /** Classes that are there whatever the state. */
  always: string[];
  /** Classes some state adds. */
  added: string[];
}

/** The classes an expression gives: a string, a template, or what a condition chooses. */
function classesOf(expression: string, sometimes = false): Said {
  const said: Said = { always: [], added: [] };
  const take = (text: string, when: boolean) => (when ? said.added : said.always).push(...words(text));
  const text = expression.trim();
  const whole = /^["'`]/.test(text) && endOfString(text, 0) === text.length;
  for (let i = 0; i < text.length; i++) {
    if (!"\"'`".includes(text[i]!)) continue;
    const end = endOfString(text, i);
    const inside = text.slice(i + 1, end - 1);
    const compared = /[=!]==?\s*$/.test(text.slice(0, i)) || /^\s*[=!]==?/.test(text.slice(end));
    if (text[i] !== "`") {
      if (!compared) take(inside, sometimes || !whole);
    } else {
      let rest = "";
      for (let j = 0; j < inside.length; j++) {
        if (!inside.startsWith("${", j)) rest += inside[j];
        else {
          const close = endOfGroup(inside, j + 1);
          const inner = classesOf(inside.slice(j + 2, close - 1), true);
          said.added.push(...inner.always, ...inner.added);
          j = close - 1;
        }
      }
      take(rest, sometimes || !whole);
    }
    i = end - 1;
  }
  return said;
}

/** The arguments of a call whose bracket opens at `at`. */
function argumentsAt(source: string, at: number): string[] {
  const end = endOfGroup(source, at) - 1;
  const found: string[] = [];
  let from = at + 1;
  for (let i = from; i < end; i++) {
    const ch = source[i]!;
    if (source.startsWith("//", i)) i = source.indexOf("\n", i);
    else if ("\"'`".includes(ch)) i = endOfString(source, i) - 1;
    else if ("([{".includes(ch)) i = endOfGroup(source, i) - 1;
    else if (ch === ",") {
      found.push(source.slice(from, i));
      from = i + 1;
    }
  }
  found.push(source.slice(from, end));
  return found.map((one) => one.replace(/^\s*\/\/.*$/gm, "").trim()).filter(Boolean);
}

/** The attributes of the tag that begins at `at`, each with the expression it is given. */
function attributesAt(source: string, at: number): Map<string, string> {
  const found = new Map<string, string>();
  for (let i = at; i < source.length; i++) {
    if (source[i] === ">") break;
    if (source[i] === "{") i = endOfGroup(source, i) - 1;
    const name = /^[\w-]+/.exec(source.slice(i, i + 40))?.[0];
    if (!name) continue;
    i += name.length;
    if (source[i] !== "=") {
      i--;
      continue;
    }
    const end = source[i + 1] === "{" ? endOfGroup(source, i + 1) : endOfString(source, i + 1);
    found.set(name, source[i + 1] === "{" ? source.slice(i + 2, end - 1) : source.slice(i + 1, end));
    i = end - 1;
  }
  return found;
}

const SHARED: Record<string, ComponentType<never>> = { Badge, Button, IconButton, Input, Select, SwitchButton };
/** What a shared control has a word for, so its own classes depend on it. */
const WORDS = ["variant", "size", "tone"];

/** The classes a shared control has by itself, for every look the tag may ask for. */
function looksOf(name: string, attributes: Map<string, string>): string[][] {
  let asked: Record<string, string | boolean>[] = [{}];
  for (const word of WORDS) {
    const choices = [...(attributes.get(word) ?? "").matchAll(/["']([\w-]+)["']/g)].map((m) => m[1]!);
    if (choices.length > 0) asked = asked.flatMap((look) => choices.map((choice) => ({ ...look, [word]: choice })));
  }
  if (attributes.has("active")) asked = asked.flatMap((look) => [look, { ...look, active: true }]);
  return asked.map((look) => {
    const html = renderToStaticMarkup(createElement(SHARED[name] as ComponentType<object>, look));
    return words(/ class="([^"]*)"/.exec(html)![1]!);
  });
}

function twice(): string[] {
  const found = new Set<string>();
  const check = (where: string, always: string[], added: string[]) => {
    const said = new Map<string, string>();
    for (const name of always) {
      for (const says of saysOf(name)) {
        if (said.has(says) && said.get(says) !== name) found.add(`${where} ${says}: ${said.get(says)} and ${name}`);
        said.set(says, name);
      }
    }
    for (const name of added) {
      for (const says of saysOf(name)) if (said.has(says) && said.get(says) !== name) found.add(`${where} ${says}: ${said.get(says)} always, ${name} at times`);
    }
  };
  for (const [path, source] of FILES) {
    const where = (at: number) => `${path.replace("../", "")}:${source.slice(0, at).split("\n").length}`;
    for (const call of source.matchAll(/(?<![\w.])cn\(/g)) {
      const said = argumentsAt(source, call.index + 2).map((one) => classesOf(one));
      check(where(call.index), said.flatMap((one) => one.always), said.flatMap((one) => one.added));
    }
    for (const given of source.matchAll(/(?<![\w-])className=(?:["']|\{`)/g)) {
      const at = given.index + given[0].length - 1;
      const said = classesOf(source.slice(at, endOfString(source, at)));
      check(where(given.index), said.always, said.added);
    }
    for (const tag of source.matchAll(/<(Badge|Button|IconButton|Input|Select|SwitchButton)(?=[\s>/])/g)) {
      const attributes = attributesAt(source, tag.index + tag[0].length);
      const own = attributes.get("className");
      if (!own) continue;
      const said = classesOf(own);
      // Button and IconButton leave their own display out when they are told to hide.
      const given = [...said.always, ...said.added].filter((name) => name !== "hidden");
      for (const look of looksOf(tag[1]!, attributes)) check(`${where(tag.index)} <${tag[1]}>`, look, given);
    }
  }
  return [...found].sort();
}

describe("the classes of an element", () => {
  it("are read as what they say (the scan is not empty)", () => {
    expect(saysOf("text-danger")).toEqual(["text colour"]);
    expect(saysOf("max-md:hover:text-dim")).toEqual(saysOf("hover:max-md:text-dim"));
    expect(saysOf("size-24px")).toEqual(["width", "height"]);
    expect(saysOf("text-12")).toEqual(["text size"]);
    expect(classesOf('open && "text-danger p-2"')).toEqual({ always: [], added: ["text-danger", "p-2"] });
    expect(classesOf('`flex ${kind === "hidden" ? "text-dim" : ""}`')).toEqual({ always: ["flex"], added: ["text-dim"] });
    expect(argumentsAt('cn("a, b", c ? "d" : f("e", "g"))', 2)).toEqual(['"a, b"', 'c ? "d" : f("e", "g")']);
    expect(FILES.reduce((sum, [, source]) => sum + [...source.matchAll(/(?<![\w.])cn\(/g)].length, 0)).toBeGreaterThan(300);
    expect(looksOf("Button", new Map([["variant", '"ghost"']]))[0]).toContain("text-dim");
  });

  it("say each thing once", () => {
    expect(twice()).toEqual([]);
  });

  it("do not take the outline away that is to show the focus", () => {
    // `outline-none` holds for every state, and a width alone does not bring the line back.
    const lost = FILES.flatMap(([path, source]) => [...source.matchAll(/["'`]([^"'`\n]*)["'`]/g)]
      .map((m) => m[1]!)
      .filter((classes) => /(?<!\S)outline-none(?!\S)/.test(classes) && /focus-visible:outline-\d/.test(classes) && !classes.includes("focus-visible:outline-solid"))
      .map((classes) => `${path.replace("../", "")}: ${classes}`));
    expect(lost).toEqual([]);
  });
});
