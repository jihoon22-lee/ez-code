import { renderToStaticMarkup } from "react-dom/server";
import { describe, expect, it } from "vitest";
import { GithubIcon } from "./GithubIcon";

describe("GithubIcon", () => {
  it("draws the GitHub mark lucide 0.577.0 shipped, at the size and stroke of the other icons", () => {
    const html = renderToStaticMarkup(<GithubIcon size={13} />);
    expect(html).toContain('width="13"');
    expect(html).toContain('height="13"');
    expect(html).toContain('stroke="currentColor"');
    expect(html).toContain('stroke-width="2"');
    expect(html).toContain('fill="none"');
    expect(html).toContain("lucide");
    expect(html).toContain('d="M9 18c-4.51 2-5-2-7-2"');
    expect(html).toContain('d="M15 22v-4a4.8 4.8 0 0 0-1-3.5c3 0 6-2 6-5.5');
    expect(html.match(/<path /g)).toHaveLength(2);
  });
});
