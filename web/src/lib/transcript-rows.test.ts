import { describe, expect, it } from "vitest";

// What the transcript renders inside a virtual row, as text (Vite inlines it).
const modules = import.meta.glob<string>(
  [
    "../components/MessageTurn.tsx",
    "../components/RichCard.tsx",
    "../components/AttentionCard.tsx",
    "../components/approval/*.tsx",
    "../components/turn/*.tsx",
    "!**/*.test.tsx",
    "../components/TurnSelection.tsx",
    "../components/ShellToolLive.tsx",
  ],
  { query: "?raw", import: "default", eager: true },
);
const rows = Object.entries(modules).map(([path, text]) => ({ path: path.replace(/^\.\.\//, ""), text }));
const chatPane = Object.values(
  import.meta.glob<string>("../components/ChatPane.tsx", { query: "?raw", import: "default", eager: true }),
)[0];

describe("transcript rows", () => {
  it("render nothing position: fixed", () => {
    // A virtual row is moved with `transform`, which makes it the containing
    // block of fixed descendants: an overlay in a row is sized and clipped to
    // the row, not the viewport. Overlays belong to the pane, through a portal.
    expect(rows.map((r) => r.path).sort()).toEqual([
      "components/AttentionCard.tsx",
      "components/MessageTurn.tsx",
      "components/RichCard.tsx",
      "components/ShellToolLive.tsx",
      "components/TurnSelection.tsx",
      "components/approval/ApprovalCard.tsx",
      "components/approval/CardHead.tsx",
      "components/approval/ConfirmAnswer.tsx",
      "components/approval/OrdinaryApproval.tsx",
      "components/approval/ProjectApproval.tsx",
      "components/approval/RequestText.tsx",
      "components/approval/UnknownPathApproval.tsx",
      "components/turn/ToolLines.tsx",
      "components/turn/TurnHead.tsx",
      "components/turn/TurnPerformance.tsx",
    ]);
    const hits = rows.filter((r) => /["'`\s]fixed[\s"'`]/.test(r.text)).map((r) => r.path);
    expect(hits).toEqual([]);
  });

  it("the image preview is a dialog of the pane: a portal with Esc, a title and a close button", () => {
    const lightbox = chatPane.slice(chatPane.indexOf("function ImageLightbox"));
    expect(lightbox).toContain("DialogPrimitive.Portal");
    expect(lightbox).toContain("DialogPrimitive.Title");
    expect(lightbox).toContain("DialogPrimitive.Close");
    expect(chatPane).toContain("onOpenImage={handleOpenImage}");
  });
});
