import { describe, expect, it } from "vitest";
import { renderMarkdownHtml } from "./markdown";
import { formatTokens, workspaceLabel } from "./utils";

describe("markdown rendering", () => {
  it("renders Korean bold immediately followed by Hangul particles", () => {
    const html = renderMarkdownHtml("**방법 3 (반복문)**이 가장 효율적입니다.");
    expect(html).toContain("<strong>방법 3 (반복문)</strong>이 가장 효율적입니다.");
  });

  it("does not turn bold syntax inside fenced code blocks into strong tags", () => {
    const html = renderMarkdownHtml("```md\n**방법 3 (반복문)**이\n```");
    expect(html).not.toContain("<strong>");
  });

  it("renders safe http/https links with noopener noreferrer and blocks javascript URLs", () => {
    const safe = renderMarkdownHtml("[Docs](https://example.com/docs)");
    expect(safe).toContain('href="https://example.com/docs"');
    expect(safe).toContain('rel="noopener noreferrer"');

    const unsafe = renderMarkdownHtml("[Click](javascript:alert(1))");
    expect(unsafe).not.toContain("<a ");
  });

  it("renders fenced code blocks with language badge and copy button", () => {
    const html = renderMarkdownHtml("```python\nprint(1)\n```");
    expect(html).toContain('data-lang="python"');
    expect(html).toContain('data-copy-code="1"');
  });

  it("renders GFM tables", () => {
    const html = renderMarkdownHtml("| 방법 | 시간 |\n|---|---|\n| 반복문 | O(n) |");
    expect(html).toContain("<table>");
    expect(html).toContain("<th>방법</th>");
    expect(html).toContain("<td>O(n)</td>");
  });
});

describe("utils", () => {
  it("formats workspace labels with branch and basename instead of truncating full paths", () => {
    expect(workspaceLabel({ id: "w1", host: "h", directory: "/tmp/ez-code/sample-app-cache", branch: "feat/cache" })).toBe(
      "feat/cache · sample-app-cache",
    );
    expect(workspaceLabel({ id: "w2", host: "h", directory: "/tmp/ez-code/sample-app" })).toBe("sample-app");
    const made = "/data/managed-worktrees/665820d8199b4cc893cf0a5b1c2d3e4f";
    expect(workspaceLabel({ id: "w3", host: "h", directory: made, branch: "task-2" })).toBe("task-2");
    expect(workspaceLabel({ id: "w3", host: "h", directory: made })).toBe("Worktree 665820d8");
  });

  it("formats token counts cleanly", () => {
    expect(formatTokens(14301)).toBe("14.3k");
    expect(formatTokens(1_250_000)).toBe("1.25M");
  });
});

describe("native menu areas in rendered Markdown", () => {
  it("links and a code block's own buttons keep the browser's menu", () => {
    const html = renderMarkdownHtml("[문서](https://example.com)\n\n```bash\nls\n```");
    expect(html).toMatch(/<a [^>]*data-native-menu=""/);
    expect(html).toContain('<span class="ez-code-actions" data-native-menu>');
  });
});
