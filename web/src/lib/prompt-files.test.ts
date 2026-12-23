import { describe, expect, it } from "vitest";
import { attachmentMime, attachmentOptions } from "./prompt-files";

describe("provider attachment selection", () => {
  const features = ["agent-dispatch-v1"];
  const choices = {
    "mock/image": { image: true, audio: false },
    "mock/text": { image: false, audio: false },
    "mock/audio": { image: false, audio: true },
  };

  it.each(["pi-rpc", "omp-acp"])("honors %s capabilities across model switches", (protocol) => {
    const p = { protocol, defaultModel: "mock/image", agentFiles: choices };
    const disabled = attachmentOptions(p, undefined, []);
    expect(disabled.accept).toBe("");
    expect(disabled.hint).toContain("Daemon");
    const initial = attachmentOptions(p, undefined, features);
    expect(initial.types).toContain("image/png");
    expect(initial.types).not.toContain("application/pdf");
    expect(initial.types).not.toContain("audio/wav");
    expect(attachmentOptions(p, "mock/text", features).types).toEqual(["text/plain", "text/markdown", "application/json"]);
    expect(attachmentOptions(p, "missing", features).types).not.toContain("image/png");
    expect(attachmentOptions(p, "mock/audio", features).types).toContain("audio/mpeg");
  });

  it("retains OpenCode image and PDF input", () => {
    const opts = attachmentOptions({ protocol: "v2", defaultModel: "" }, undefined, []);
    expect(opts.types).toContain("image/jpeg");
    expect(opts.accept).toContain("application/pdf");
    expect(opts.accept).toContain(".md");
  });

  it.each([
    ["input.txt", "", "text/plain"],
    ["input.MD", "", "text/markdown"],
    ["input.md", "text/x-markdown", "text/markdown"],
    ["input.json", "application/octet-stream", "application/json"],
    ["document.pdf", "", "application/pdf"],
    ["image.png", "image/png", "image/png"],
    ["raw.bin", "", "application/octet-stream"],
    ["raw.txt", "application/zip", "application/zip"],
  ])("recognizes %s with browser type %s", (name, type, mime) => {
    expect(attachmentMime({ name, type })).toBe(mime);
  });
});
