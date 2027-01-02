import light from "shiki/themes/github-light.mjs";
import dark from "shiki/themes/tokyo-night.mjs";
import { describe, expect, it } from "vitest";
import { LEGIBLE } from "./markdown-shiki";

// Text must stand out from its ground by 4.5:1, and by 7:1 in the theme that
// promises more. A tone that is written on a tint of itself is the case that
// fails unseen: the darker the tint, the less is left of the difference.

const CSS = Object.values(import.meta.glob<string>("../theme.css", { query: "?raw", import: "default", eager: true }))[0]!;
const SOURCES = import.meta.glob<string>("../**/*.tsx", { query: "?raw", import: "default", eager: true });
const FILES = Object.entries(SOURCES).filter(([path]) => !path.endsWith(".test.tsx"));

type Colour = [number, number, number];
const hex = (text: string): Colour => [1, 3, 5].map((i) => parseInt(text.slice(i, i + 2), 16)) as Colour;
const over = (top: Colour, share: number, ground: Colour) => top.map((v, i) => Math.round(v * share + ground[i]! * (1 - share))) as Colour;
function light_(colour: Colour) {
  const [r, g, b] = colour.map((v) => (v / 255 <= 0.04045 ? v / 255 / 12.92 : ((v / 255 + 0.055) / 1.055) ** 2.4)) as Colour;
  return 0.2126 * r + 0.7152 * g + 0.0722 * b;
}
function contrast(a: Colour, b: Colour) {
  const [more, less] = [light_(a), light_(b)].sort((x, y) => y - x) as [number, number];
  return (more + 0.05) / (less + 0.05);
}

/** The colours of a theme, by the names theme.css gives them. */
function tokens(selector: string) {
  const at = CSS.indexOf(`${selector} {`);
  return new Map([...CSS.slice(at, CSS.indexOf("\n}", at)).matchAll(/--([\w-]+): (#[0-9a-f]{6});/g)].map((m) => [m[1]!, hex(m[2]!)]));
}
const THEMES = [
  { name: "dark", least: 4.5, of: tokens(":root") },
  { name: "light", least: 4.5, of: tokens(':root[data-theme="light"]') },
  { name: "high-contrast", least: 7, of: tokens(':root[data-theme="high-contrast"]') },
];
const TONES: Record<string, string> = { accent: "accent", success: "green", danger: "red", warning: "yellow", violet: "violet", cyan: "cyan" };

/** Every tint that the same list of classes writes on in the same tone, with the places. */
function tints(files: [string, string][]) {
  const found = new Map<string, string[]>();
  for (const [path, source] of files) {
    for (const [, classes] of source.matchAll(/["'`]([^"'`\n]*)["'`]/g)) {
      for (const [, before, tone, share] of classes!.matchAll(/(?<!\S)(\S*:)?bg-(\w+)\/(\d+)(?!\S)/g)) {
        if (!TONES[tone!] || !classes!.split(" ").includes(`${before ?? ""}text-${tone}`)) continue;
        const key = `${tone}/${share}`;
        found.set(key, [...(found.get(key) ?? []), path.replace("../", "")]);
      }
    }
  }
  return found;
}

describe("text can be told from its ground", () => {
  it("in each tone on its own tint, in every theme", () => {
    const everywhere = tints(FILES);
    expect(everywhere.size).toBeGreaterThan(8);
    // The mark of a finding stands in a part of a card, which has a tint of the same tone already.
    const [path, card] = FILES.find(([file]) => file.endsWith("/RichCard.tsx"))!;
    const marks = tints([[path, card.slice(card.indexOf("function severityMeta"), card.indexOf("export const RichCard"))]]);
    expect(marks.size).toBeGreaterThan(2);
    const low: string[] = [];
    for (const { name, least, of } of THEMES) {
      const look = (key: string, places: string[], ground: string, colour: Colour) => {
        const [tone, share] = key.split("/") as [string, string];
        const own = of.get(TONES[tone]!)!;
        const ratio = contrast(own, over(own, Number(share) / 100, ground === "a part" ? over(own, 0.08, colour) : colour));
        if (ratio < least) low.push(`${name} ${key} on ${ground}: ${ratio.toFixed(2)} (${[...new Set(places)].join(", ")})`);
      };
      for (const [key, places] of everywhere) for (const ground of ["bg", "panel", "panel2", "code-bg"]) look(key, places, ground, of.get(ground)!);
      for (const [key, places] of marks) look(key, places, "a part", of.get("panel")!);
    }
    expect(low).toEqual([]);
  });

  it("in every colour that highlighted code can have", () => {
    const low: string[] = [];
    for (const { name, least, of } of THEMES) {
      const theme = name === "light" ? light : dark;
      const instead: Record<string, string> = name === "light" ? LEGIBLE.light : LEGIBLE.dark;
      const given = [theme.fg ?? theme.colors!["editor.foreground"]!, ...theme.tokenColors!.flatMap((rule) => rule.settings.foreground ?? [])];
      for (const one of new Set(given.map((colour) => colour.toLowerCase().slice(0, 7)))) {
        const own = hex(instead[one] ?? one);
        // What theme.css does to all of them in that theme.
        const shown = name === "high-contrast" ? over([255, 255, 255], 0.3, own) : own;
        const ratio = contrast(shown, of.get("code-bg")!);
        if (ratio < least) low.push(`${name} ${one}: ${ratio.toFixed(2)}`);
      }
    }
    expect(low).toEqual([]);
    expect(CSS).toContain("color-mix(in srgb, var(--shiki-dark) 70%, white)");
  });

  it("in every colour of the file editor, on the line of the cursor too", () => {
    const low: string[] = [];
    for (const { name, least, of } of THEMES) {
      // The high-contrast theme has the colours of the dark one, except those it replaces.
      const own = [...CSS.matchAll(/^((?::root\[data-theme="[\w-]+"\] )?)\.tok-[^{}]*\{ color: (#[0-9a-f]{6});/gm)]
        .map((m) => ({ theme: /"([\w-]+)"/.exec(m[1]!)?.[1] ?? "dark", kinds: m[0].match(/tok-\w+/g)!.join(), colour: hex(m[2]!) }));
      const mine = own.filter((rule) => rule.theme === name);
      const rules = name === "high-contrast" ? [...own.filter((rule) => rule.theme === "dark" && !mine.some((m) => rule.kinds.includes(m.kinds))), ...mine] : mine;
      expect(rules.length).toBeGreaterThan(7);
      const line = name === "light" ? over([44, 91, 208], 0.06, of.get("code-bg")!) : over([122, 162, 247], 0.08, of.get("code-bg")!);
      for (const rule of rules) if (contrast(rule.colour, line) < least) low.push(`${name} ${rule.kinds}: ${contrast(rule.colour, line).toFixed(2)}`);
    }
    expect(low).toEqual([]);
  });
});
