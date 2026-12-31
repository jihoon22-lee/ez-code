import { describe, expect, it } from "vitest";

// Text under 12px is hard to read on a phone. The sizes the design scale
// offers start at 12px, so a size written below it, in a class, a style or a
// stylesheet, is a defect in the source, and this fails on the first one.
// rem is read against the root size theme.css sets (14px).

// Every source of the app as text (Vite reads them at build time), the tests themselves left out.
const FILES = Object.entries(import.meta.glob("../**/*.{ts,tsx,css}", { query: "?raw", import: "default", eager: true }) as Record<string, string>).filter(
  ([path]) => !/\.test\.tsx?$/.test(path),
);
const ROOT_PX = 14;
const MIN_PX = 12;

const toPx = (value: number, unit: string) => (unit === "rem" || unit === "em" ? value * ROOT_PX : value);

/** Every place a source writes a font size, as [file:line, size in px, the text]. */
function sizes(): [string, number, string][] {
  const found: [string, number, string][] = [];
  const patterns = [
    /\btext-\[(\d+(?:\.\d+)?)(px|rem)\]/g, // Tailwind arbitrary size, with or without a variant
    /\bfont-size:\s*(\d+(?:\.\d+)?)(px|rem)\b/g, // a stylesheet
    /--text-[a-z0-9-]+:\s*(\d+(?:\.\d+)?)(px|rem)\b/g, // a size of the design scale
    /\bfont:\s*(\d+(?:\.\d+)?)(px|rem)\b/g, // the font shorthand of an inline style
    /\bfontSize:\s*["'`](\d+(?:\.\d+)?)(px|rem)["'`]/g, // an inline style
  ];
  for (const [file, source] of FILES) {
    source.split("\n").forEach((line, index) => {
      for (const pattern of patterns) {
        for (const match of line.matchAll(pattern)) {
          found.push([`${file.replace("../", "")}:${index + 1}`, toPx(Number(match[1]), match[2]), match[0]]);
        }
      }
    });
  }
  return found;
}

describe("text size", () => {
  it("finds the sizes the sources write (the scan is not empty)", () => {
    const all = sizes();
    expect(all.length).toBeGreaterThan(300);
    expect(all.some(([, px]) => px === 12)).toBe(true);
  });

  it("is never below 12px in a class, a style or a stylesheet", () => {
    const small = sizes().filter(([, px]) => px < MIN_PX);
    expect(small.map(([where, px, text]) => `${where} ${text} (${px}px)`)).toEqual([]);
  });
});

// v0.15.0 brings every screen to five text sizes and three control heights
// (docs/roadmap/v0.15.0-design.md). Until the last screen is done, the number
// of sizes in use only goes down.
const TEXT_PX = [12, 13, 14, 16, 20];
const CONTROL_PX = [24, 32, 36];
/** Lower it with every screen that gives a size up; 5 when all of them have. */
const KINDS = 14;

describe("the design scale", () => {
  const theme = FILES.find(([path]) => path.endsWith("/theme.css"))![1];

  it("names five text sizes and three control heights in px, whatever the root size is", () => {
    for (const px of TEXT_PX) expect(theme).toContain(`--text-${px}: ${px}px;`);
    for (const px of CONTROL_PX) expect(theme).toContain(`--spacing-${px}px: ${px}px;`);
  });

  it("does not gain a text size in a component", () => {
    const used = new Set<number>();
    for (const [file, source] of FILES) {
      if (!file.endsWith(".tsx")) continue;
      for (const [, px] of source.matchAll(/\btext-\[(\d+(?:\.\d+)?)px\]/g)) used.add(Number(px));
      for (const [, px] of source.matchAll(/\btext-(12|13|14|16|20)\b/g)) used.add(Number(px));
    }
    expect([...used].sort((a, b) => a - b)).toHaveLength(KINDS);
  });

  it("is not mixed with the sizes Tailwind brings", () => {
    const named = FILES.flatMap(([file, source]) => [...source.matchAll(/(?<![\w-])text-(?:2xs|xs|sm|base|lg|[2-9]?xl)(?![\w-])/g)].map(([text]) => `${file}: ${text}`));
    expect(named).toEqual([]);
  });
});
